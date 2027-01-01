// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package bridgeui

import (
	"context"
	"crypto/subtle"
	"embed"
	"errors"
	"fmt"
	"hash/fnv"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/SukramJ/go-bridgeui/diagreport"
)

// staticFS holds the single-page app: hand-written vanilla HTML/CSS/JS
// without a build step, embedded as committed.
//
// Home-Assistant ingress: HA serves the add-on UI behind a path prefix
// (…/api/hassio_ingress/<token>/). All asset and API URLs in the SPA are
// kept relative (no leading slash) so the page works both when reached
// directly and behind that prefix — no server-side rewriting needed.
//
//go:embed static
var staticFS embed.FS

// Options parameterise the server.
type Options struct {
	// Bind is the listen address "host:port". [Server.Run] refuses an empty
	// one.
	Bind string
	// User / Password enable HTTP Basic auth when either is non-empty. A
	// user without a password lets in whoever knows the name;
	// [Server.Run] warns of it.
	User     string
	Password string
	// AllowedHosts are the names the page is opened by, without a port:
	// a container's or a computer's name, or that of a reverse proxy. A
	// server without credentials answers requests for an IP address,
	// localhost, the name in Bind and these names; every other Host
	// header gets a 403. With credentials the Host header is not looked at.
	AllowedHosts []string
	// TrustedProxies are the addresses of proxies that sign their users in
	// and pass the browser's Host header on, such as Home Assistant's
	// Ingress (172.30.32.2/32). A connection from one of them may name any
	// host. Forwarding headers are not looked at.
	TrustedProxies []netip.Prefix
	// AllowedPeers limits which addresses may connect: a request from
	// another one gets a 403, with and without credentials. It includes
	// loopback only when that is listed, which a health check in the same
	// container needs, and a proxy in TrustedProxies is listed here too.
	// Empty means every address.
	AllowedPeers []netip.Prefix
	// AuthorizeWrite decides by the request whether it may write through the
	// dashboard (POST /api/write), for a bridge whose writes need more than
	// the page does: a password, or a visitor on the same computer. It is
	// asked after the server's own checks (peer, host, credentials, JSON and
	// same origin), so it can refuse but not allow what they refuse, and
	// before the body is read, which it must leave alone. An error is a 403;
	// its text goes to the page, which shows it, and to the log. Calls may
	// run at the same time. The page shows its controls either way, and the
	// other routes do not ask it. Nil means whoever passes the checks may
	// write.
	AuthorizeWrite func(*http.Request) error
	// Realm names the Basic-auth realm, the bridge's name; empty means
	// "bridge".
	Realm string
	// Logger is optional; nil → slog.Default().
	Logger *slog.Logger
	// Language is the UI language, "en" or "de"; anything else is English.
	Language string
	// Layout arranges the page.
	Layout Layout
	// Routes, when set, registers a bridge's own routes on the server's
	// mux, behind the same auth, headers and write deadline. A pattern the
	// server registers itself panics at New, like any duplicate on an
	// http.ServeMux; a mutating route belongs in [SameOrigin]. Only
	// /api/events is exempt from the response write deadline, so a
	// bridge's own route cannot stream.
	Routes func(mux *http.ServeMux)
	// HealthProbe makes GET /api/health answer 503 unless the status is
	// "ok", so it works as a readiness probe.
	HealthProbe bool
	// Reports enables the diagnostics page and its routes: the reports
	// the bridge keeps, their downloads and issue links (the issue
	// repository is the store's [diagreport.Bridge.Repository]).
	Reports *diagreport.Store
	// Onboarding adds the device actions of the diagnostics page: a
	// device profile and a learn recording. It needs Reports.
	Onboarding Onboarding
	// RetryBind makes Run go on when Bind cannot be listened on, because
	// another program holds the port for example: it logs the error and
	// tries again after 1 s, 2 s, … at most 30 s, until its context ends. The
	// page is then missing, and the bridge works. Without it Run returns
	// the error.
	RetryBind bool
	// Translations extend and override the built-in bundles, per language
	// ("en", "de"): the bridge's section, group, tile and status labels.
	// [LoadTranslations] reads them from embedded JSON files.
	Translations map[string]map[string]string
}

// Server is the embedded dashboard HTTP server.
type Server struct {
	cfg     Options
	backend Backend
	log     *slog.Logger
	handler http.Handler
	bundles map[string][]byte // lang -> merged i18n bundle, built once
	streams atomic.Int32      // open event streams, see maxStreams
	logins  refusalLog
	writes  refusalLog // of AuthorizeWrite
	frames  refusalLog // state that JSON cannot hold
	page    string     // see liveView.Page

	reportBusy atomic.Bool // a device report requested over HTTP is being cut
}

// New builds a Server. It does not bind a socket — call [Server.Run].
func New(cfg Options, backend Backend) *Server {
	log := cfg.Logger
	if log == nil {
		log = slog.Default()
	}
	if cfg.Realm == "" {
		cfg.Realm = "bridge"
	}
	s := &Server{cfg: cfg, backend: backend, log: log, bundles: buildBundles(cfg.Translations)}
	s.page = fingerprint(assetsETag, cfg.Layout, language(cfg.Language), s.bundles)
	s.handler = withBodyDeadline(s.withSecurityHeaders(s.withPeerCheck(s.withHostCheck(s.withAuth(s.withWriteDeadline(s.routes()))))))
	return s
}

// Handler returns the fully wired handler (middleware + routes).
func (s *Server) Handler() http.Handler { return s.handler }

// routes wires the REST API and the embedded SPA onto a ServeMux.
func (s *Server) routes() *http.ServeMux {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("GET /api/status", s.handleStatus)
	// /api/snapshot predates /api/status and stays for scripts reading it.
	mux.HandleFunc("GET /api/snapshot", s.handleSnapshot)
	mux.HandleFunc("GET /api/items", s.handleItems)
	mux.HandleFunc("GET /api/config", s.handleConfig)
	mux.HandleFunc("GET /api/ui", s.handleUI)
	// The i18n bundles are the built-in ones merged with the bridge's
	// translations, so they are served from memory, not from the tree.
	mux.HandleFunc("GET /i18n/{file}", s.handleI18n)
	// A route that changes something gets the same-origin/Content-Type
	// guard, as the POST routes of [Server.reportRoutes] do; the GET
	// endpoints are read-only and pose no CSRF risk.
	mux.Handle("POST /api/write", s.requireSameOriginJSON(s.withAuthorizeWrite(http.HandlerFunc(s.handleWrite))))
	mux.HandleFunc("GET /api/events", s.handleEvents)
	if s.cfg.Reports != nil {
		s.reportRoutes(mux)
	}
	if s.cfg.Routes != nil {
		s.cfg.Routes(mux)
	}

	// The SPA: index.html + app.css + app.js + theme.js. http.FileServerFS serves
	// "/" as index.html and 404s unknown paths — there is no client-side
	// routing to fall back for, so the default behaviour is exactly right.
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		// Embedded path is a compile-time constant; this cannot fail in a
		// correctly built binary.
		panic("web: embed sub fs: " + err.Error())
	}
	mux.Handle("GET /", revalidating(http.FileServerFS(sub)))

	return mux
}

// assetsETag fingerprints the embedded asset tree, computed once at start-up.
//
// The build version would be the obvious validator — the assets are baked into
// the binary — but it is wrong for anyone running a build between releases (a
// main build, the :latest image, a local `make build`): the version string
// stays the same while the files change, so the browser would keep a stale
// copy on the strength of a matching ETag. Hashing the content cannot get that
// wrong. fs.WalkDir visits entries in lexical order, so the result is stable
// across processes.
var assetsETag = func() string {
	h := fnv.New64a()
	err := fs.WalkDir(staticFS, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := staticFS.ReadFile(path)
		if err != nil {
			return err
		}
		_, _ = h.Write([]byte(path))
		_, _ = h.Write(b)
		return nil
	})
	if err != nil {
		// The tree is embedded at compile time; a read failure here would mean
		// a corrupt binary. Fall back to the module version rather than
		// panicking.
		return `"` + Version + `"`
	}
	return `"` + strconv.FormatUint(h.Sum64(), 36) + `"`
}()

// revalidating makes the browser check back before reusing an embedded asset.
//
// Files in an embed.FS carry no modification time, so net/http sends neither
// Last-Modified nor ETag — and a response with no validator and no
// Cache-Control is cached heuristically, which in practice means a browser
// keeps serving the previous app.css and app.js after the daemon is
// upgraded. With an ETag set before the file server runs, it answers a
// conditional request with 304 itself, so revalidation costs a round trip
// and no body.
func revalidating(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("ETag", assetsETag)
		next.ServeHTTP(w, r)
	})
}

// withPeerCheck serves only the addresses in AllowedPeers, when it is set.
func (s *Server) withPeerCheck(next http.Handler) http.Handler {
	if len(s.cfg.AllowedPeers) == 0 {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !peerIn(s.cfg.AllowedPeers, r.RemoteAddr) {
			writePlainError(w, http.StatusForbidden, "this page does not serve your address (AllowedPeers)")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// hostChecked marks a request whose Host header a server has dealt with, so
// that a server mounted on its mux does not look at it again.
type hostChecked struct{}

// withHostCheck answers, without credentials, only requests for an IP
// address, localhost, the name in Bind and the names in AllowedHosts, and
// those that come from a trusted proxy.
func (s *Server) withHostCheck(next http.Handler) http.Handler {
	names := map[string]bool{"localhost": true}
	for _, h := range append([]string{s.cfg.Bind}, s.cfg.AllowedHosts...) {
		if name := hostName(h); name != "" {
			names[name] = true
		}
	}
	allowed := func(host string) bool {
		name := hostName(host)
		_, err := netip.ParseAddr(name)
		return err == nil || names[name]
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.authOn() && r.Context().Value(hostChecked{}) == nil &&
			!peerIn(s.cfg.TrustedProxies, r.RemoteAddr) && !allowed(r.Host) {
			writePlainError(w, http.StatusForbidden, "this page answers requests for its IP address, localhost and the names in AllowedHosts: "+
				"open it by its IP address, add the name to the bridge's allowed hosts, or set a user and a password")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), hostChecked{}, true)))
	})
}

// hostName is the name or address in a Host header, a listen address or an
// entry of AllowedHosts: without port, brackets and final dot, in lower case.
func hostName(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	} else {
		host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	}
	return strings.ToLower(strings.TrimSuffix(host, "."))
}

// peerIn reports whether the peer address of a connection is in one of the
// prefixes. An IPv4 peer of an IPv6 socket counts as IPv4.
func peerIn(prefixes []netip.Prefix, remoteAddr string) bool {
	peer, err := netip.ParseAddrPort(remoteAddr)
	if err != nil {
		return false
	}
	addr := peer.Addr().Unmap().WithZone("")
	return slices.ContainsFunc(prefixes, func(p netip.Prefix) bool { return p.Contains(addr) })
}

// authOn reports whether credentials are configured; either one is enough.
func (s *Server) authOn() bool { return s.cfg.User != "" || s.cfg.Password != "" }

// withAuth wraps next with HTTP Basic auth when credentials are
// configured. With no credentials it returns next unchanged so there is
// zero per-request overhead on an unauthenticated deployment.
func (s *Server) withAuth(next http.Handler) http.Handler {
	if !s.authOn() {
		return next
	}
	wantUser := []byte(s.cfg.User)
	wantPass := []byte(s.cfg.Password)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		// Constant-time compares so a timing side-channel can't probe the
		// credentials. Both fields must match.
		userOK := subtle.ConstantTimeCompare([]byte(user), wantUser) == 1
		passOK := subtle.ConstantTimeCompare([]byte(pass), wantPass) == 1
		if !ok || !userOK || !passOK {
			// A browser asks without credentials first; that is no attempt.
			if r.Header.Get("Authorization") != "" {
				s.logins.add(s.log, "web.login_failed", r.RemoteAddr, time.Now())
			}
			w.Header().Set("WWW-Authenticate", `Basic realm="`+s.cfg.Realm+`", charset="UTF-8"`)
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// refusalLogInterval is the least time between two log lines of refused
// requests of one kind, so that neither a script nor a page left open floods
// the log.
const refusalLogInterval = time.Minute

// refusalLog logs refused requests of one kind, at most one line per
// refusalLogInterval.
type refusalLog struct {
	mu       sync.Mutex
	last     time.Time // the last line
	unlogged int       // refusals since then
}

// add logs a refusal of a request from remoteAddr as event, or counts it for
// the next line. What was typed stays out: people type a password into the
// wrong field.
func (l *refusalLog) add(log *slog.Logger, event, remoteAddr string, now time.Time, attrs ...any) {
	l.mu.Lock()
	if !l.last.IsZero() && now.Sub(l.last) < refusalLogInterval {
		l.unlogged++
		l.mu.Unlock()
		return
	}
	unlogged := l.unlogged
	l.last, l.unlogged = now, 0
	l.mu.Unlock()

	peer := remoteAddr
	if host, _, err := net.SplitHostPort(remoteAddr); err == nil {
		peer = host
	}
	log.Warn(event, append([]any{slog.String("peer", peer), slog.Int("unlogged", unlogged)}, attrs...)...)
}

// withAuthorizeWrite asks [Options.AuthorizeWrite], when it is set, whether a
// request may write. It stands behind every other check and in front of the
// handler that reads the body.
func (s *Server) withAuthorizeWrite(next http.Handler) http.Handler {
	if s.cfg.AuthorizeWrite == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := s.cfg.AuthorizeWrite(r); err != nil {
			s.writes.add(s.log, "web.write_refused", r.RemoteAddr, time.Now(), slog.String("err", err.Error()))
			s.writeError(w, http.StatusForbidden, err.Error())
			return
		}
		next.ServeHTTP(w, r)
	})
}

// SameOrigin guards a state-changing route against cross-site
// submissions: the request must be application/json and same-origin. The
// server applies it to its own POST routes; a bridge wraps its own mutating
// routes ([Options.Routes]) in it.
func SameOrigin(next http.Handler) http.Handler {
	return sameOriginJSON(next)
}

// requireSameOriginJSON guards state-changing requests (the POST routes)
// against cross-site submissions. A cross-site
// <form>/fetch POST that skips CORS preflight can only ever carry a
// "simple" Content-Type (e.g. text/plain) — never application/json —
// and the browser attaches Basic-Auth credentials automatically, so
// without this guard a foreign page could trigger a write to a device.
// Two independent checks close that gap; the
// read-only GET endpoints do without them.
func (s *Server) requireSameOriginJSON(next http.Handler) http.Handler {
	return sameOriginJSON(next)
}

// sameOriginJSON is the guard behind [SameOrigin].
func sameOriginJSON(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || mediaType != "application/json" {
			writePlainError(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
			return
		}

		// Sec-Fetch-Site is sent by modern browsers and is not
		// spoofable from script; when present it is the most reliable
		// signal. "same-origin" and "none" (browser-initiated, e.g. a
		// bookmarklet or address-bar navigation) are fine.
		site := r.Header.Get("Sec-Fetch-Site")
		if site != "" && site != "same-origin" && site != "none" {
			writePlainError(w, http.StatusForbidden, "cross-site request rejected")
			return
		}

		// Origin is absent for many legitimate same-origin requests
		// (older browsers, curl, some proxies) — only reject when it is
		// present AND disagrees with the request's own Host. This also
		// covers the Home Assistant Ingress case: the SPA only ever
		// issues relative fetches, so under Ingress the browser's
		// Origin (if sent at all) is the same host the request arrives
		// on; X-Forwarded-Host is accepted as an alternative match for
		// setups where a reverse proxy rewrites the Host header but
		// preserves the original in X-Forwarded-Host. That header can't
		// be forged by the very cross-site requests this guard defends
		// against — setting a custom header forces a CORS preflight,
		// which the browser blocks here since no
		// Access-Control-Allow-Origin is ever returned.
		//
		// Sec-Fetch-Site: same-origin is a stronger, browser-guaranteed
		// signal than the Origin/Host comparison below, so when it is
		// present this comparison is skipped entirely. Home Assistant's
		// Ingress passes the Host header on and adds X-Forwarded-Host
		// when it is missing, but a reverse proxy in front of Home
		// Assistant may have rewritten both, so that neither matches the
		// browser's Origin — without this bypass a legitimate same-origin
		// request would 403 in that setup.
		if site != "same-origin" {
			if origin := r.Header.Get("Origin"); origin != "" {
				originURL, err := url.Parse(origin)
				// "null" and other origins without a host match nothing.
				if err != nil || originURL.Host == "" ||
					(originURL.Host != r.Host && originURL.Host != r.Header.Get("X-Forwarded-Host")) {
					writePlainError(w, http.StatusForbidden, "cross-origin request rejected")
					return
				}
			}
		}

		next.ServeHTTP(w, r)
	})
}

// withSecurityHeaders sets a small set of hardening headers on every
// response. Home Assistant serves this UI embedded in an iframe via
// Ingress, so — unlike a typical hardened CSP — this deliberately does
// NOT set X-Frame-Options or a frame-ancestors directive; either would
// break that embedding.
func (s *Server) withSecurityHeaders(next http.Handler) http.Handler {
	const csp = "default-src 'self'; img-src 'self' data:; base-uri 'none'; form-action 'self'"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", csp)
		next.ServeHTTP(w, r)
	})
}

// bodyTimeout bounds how long a client may take to deliver the body it
// announced. The server's ReadHeaderTimeout only covers the header phase and
// MaxBytesReader only caps the byte count. A var, not a const, so tests can
// shorten it.
var bodyTimeout = 10 * time.Second

// withBodyDeadline sets a read deadline on a request that announces a body.
// It is the outermost middleware, because net/http reads the rest of a body
// before it sends an answer, also one of a middleware or of the mux.
//
// The deadline ends with the body: net/http lifts it when the body is read to
// its end, and sets it anew for the next request, so a handler may work
// longer than that. A request without a body gets none; it would end the
// event stream.
func withBodyDeadline(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength != 0 {
			// Best-effort: not every ResponseWriter supports read deadlines.
			_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(bodyTimeout))
		}
		next.ServeHTTP(w, r)
	})
}

// writeDeadline bounds how long the response write for a normal
// (non-streaming) request may take, measured from the moment the request
// enters withWriteDeadline. Without it, a client that stops reading mid
// -response (a "slow-read" client) blocks the handler's write call
// indefinitely — the server has no WriteTimeout (that would kill the SSE
// stream, see [Server.Run]) — pinning the handler goroutine and its file
// descriptor forever. A var, not a const, so tests can shorten it.
var writeDeadline = 30 * time.Second

// withWriteDeadline sets a per-request response write deadline via
// [http.ResponseController] on every route except the SSE stream
// (/api/events), which manages its own per-frame deadlines instead (see
// handleEvents / sseWriteTimeout) — a single request-scoped deadline
// would be far too short for a stream that is meant to stay open.
func (s *Server) withWriteDeadline(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/events" {
			next.ServeHTTP(w, r)
			return
		}
		// Best-effort: not every ResponseWriter supports write deadlines,
		// and a failure to set one just means the pre-existing behaviour.
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(writeDeadline))
		next.ServeHTTP(w, r)
	})
}

// shutdownGrace is how long requests in work may take when the server stops.
const shutdownGrace = 5 * time.Second

// runDone is the context key of the Done channel of [Server.Run]'s context.
type runDone struct{}

// forBridge prepares a request for a call into the bridge that may take long.
// Its context ends with the request, but when the server stops only after
// shutdownGrace: a command on its way to the device is not broken off. The
// response write deadline is lifted until writeJSON sets it anew, so that the
// answer to a slow call still arrives.
func (s *Server) forBridge(w http.ResponseWriter, r *http.Request) (context.Context, context.CancelFunc) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	stopping, _ := r.Context().Value(runDone{}).(<-chan struct{})
	ctx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
	context.AfterFunc(r.Context(), func() {
		select {
		case <-stopping:
			grace := time.NewTimer(shutdownGrace)
			defer grace.Stop()
			select {
			case <-grace.C:
			case <-ctx.Done():
			}
		default: // the client left
		}
		cancel()
	})
	return ctx, cancel
}

// bindPause is the first pause of a repeated bind, bindPauseMax the longest.
var (
	bindPause    = time.Second
	bindPauseMax = 30 * time.Second
)

// listen binds the socket, again and again with Options.RetryBind. The first
// failure and every other kind of it are errors in the log, the repeats in
// between are not.
func (s *Server) listen(ctx context.Context) (net.Listener, error) {
	var lc net.ListenConfig
	last := ""
	for pause := bindPause; ; pause = min(2*pause, bindPauseMax) {
		ln, err := lc.Listen(ctx, "tcp", s.cfg.Bind)
		if err == nil || !s.cfg.RetryBind || ctx.Err() != nil {
			return ln, err
		}
		level := slog.LevelDebug
		if text := err.Error(); text != last {
			level, last = slog.LevelError, text
		}
		s.log.Log(ctx, level, "web.listen_failed", slog.String("bind", s.cfg.Bind), slog.String("err", err.Error()),
			slog.String("effect", "no web page; the bridge goes on and tries again"))
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(pause):
		}
	}
}

// Run binds the socket and serves until ctx is cancelled, then shuts
// down gracefully: requests in work have five seconds, and running learn
// recordings are ended and kept ([diagreport.Store.StopAll]). Returns nil on a clean shutdown; a bind failure
// surfaces as a non-nil error so the daemon's errgroup tears everything
// down (a misconfigured port should be loud, not silently ignored), unless
// [Options.RetryBind] is set.
//
// It logs a warning when the page is open to the network without
// credentials, and when a user has no password.
func (s *Server) Run(ctx context.Context) error {
	if s.cfg.Bind == "" {
		// net.Listen would take a random port on every interface.
		return errors.New("web: Options.Bind is empty, want host:port")
	}
	srv := &http.Server{
		Addr:              s.cfg.Bind,
		Handler:           s.handler,
		ReadHeaderTimeout: 10 * time.Second,
		// Reap idle keep-alive connections so abandoned clients cannot pin
		// goroutines and file descriptors forever. This applies only
		// between requests, so the long-lived SSE stream at /api/events is
		// unaffected — which is also why ReadTimeout/WriteTimeout must stay
		// unset (either would kill that stream). A request body
		// is bounded per request in withBodyDeadline instead.
		IdleTimeout: 120 * time.Second,
		// Tie every request context to the run context so long-lived
		// handlers (the SSE stream) observe shutdown. Without this,
		// Shutdown below would always burn its full deadline while a
		// dashboard tab is connected, since Shutdown waits for active
		// handlers but never cancels their request contexts. A call into the
		// bridge gets the grace period all the same, see forBridge.
		BaseContext: func(net.Listener) context.Context { return context.WithValue(ctx, runDone{}, ctx.Done()) },
	}

	// Bind synchronously so a failure (port in use, permission denied, …)
	// surfaces as a returned error before anything is logged as
	// listening — logging "web.listening" ahead of a successful bind
	// would claim readiness that was never achieved. A ListenConfig (vs.
	// the package-level net.Listen) ties the bind syscall to ctx too.
	ln, err := s.listen(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("web: listen on %s: %w", s.cfg.Bind, err)
	}

	s.log.Info("web.listening",
		slog.String("bind", s.cfg.Bind),
		slog.Bool("auth", s.authOn()))
	s.warnOpen(ln.Addr())
	if s.cfg.User != "" && s.cfg.Password == "" {
		s.log.Warn("web.no_password",
			slog.String("hint", "a user is set without a password: whoever knows the name gets in with an empty one"))
	}

	if s.cfg.Reports != nil {
		// What somebody did at the device for a recording is not to be had
		// again, and the page has confirmed the notes.
		defer s.cfg.Reports.StopAll("shutdown")
	}

	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()

	select {
	case <-ctx.Done():
		// ctx is cancelled here; derive a non-cancelled child so the graceful
		// shutdown still gets its full deadline without breaking the chain.
		shutCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownGrace)
		defer cancel()
		if err := srv.Shutdown(shutCtx); err != nil {
			// Deadline expired with connections still active — close them
			// hard rather than abandoning them to process exit.
			_ = srv.Close()
		}
		s.log.Info("web.stopped")
		return nil
	case err := <-errc:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

// warnOpen logs a warning when a server that listens on addr is open to the
// network. Who may write is not said where [Options.AuthorizeWrite] decides it.
func (s *Server) warnOpen(addr net.Addr) {
	if !s.openToNetwork(addr) {
		return
	}
	can := "read the page and write through it"
	if s.cfg.AuthorizeWrite != nil {
		can = "read the page"
	}
	s.log.Warn("web.open",
		slog.String("bind", s.cfg.Bind),
		slog.String("hint", "whoever reaches this address can "+can+": set a user and a password, or bind to 127.0.0.1"))
}

// openToNetwork reports whether a server that listens on addr serves other
// machines without credentials and without a list of peers.
func (s *Server) openToNetwork(addr net.Addr) bool {
	tcp, ok := addr.(*net.TCPAddr)
	return ok && !tcp.IP.IsLoopback() && !s.authOn() && len(s.cfg.AllowedPeers) == 0
}
