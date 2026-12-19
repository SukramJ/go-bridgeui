# Konzept v1 — Diagnoseberichte für die go-*2mqtt-Bridges

Stand 2026-12-18. Basis: go-bridgeui `1c23780`, die sechs Bridges auf `main`
(homeconnect `1990527`, daikin `00823e9`, zendure `a13f60c`, unifi `78d8aed`,
keba `62a7f7f`, mtec `4278a69`), go-mqtt v1.9.1, go-hamqtt v0.44.0,
go-modbus v0.3.1. Vorbild: go-fabric Konzept v14 (`docs/history/concept-v14-pairing-report.md`)
und `docs/guides/diagnostic-reports.md` an v0.43.0.

Owner-Auftrag (2026-12-18): go-fabric hat mit den Diagnoseberichten die
Fehleranalyse und das Anlegen von Issues auf eine neue Stufe gehoben. Den
go-*2mqtt-Bridges fehlt das; aufgefallen zuletzt bei go-homeconnect2mqtt
(#93). Es gelten dieselben Voraussetzungen und Anforderungen wie bei go-fabric.

Schwerpunkt (Owner, 2026-12-18, Nachtrag): Es geht vor allem darum, **neue
Geräte besser zu integrieren**. Die Diagnosedaten sollen **direkt im Issue**
landen, nicht als Download, den der Nutzer erst wieder hochladen muss.
Daraus folgen die Arten `device` und `recording` (§D.3), der eigene
Issue-Weg für Geräteunterstützung (§E.2) und die Einbettung des Berichts in
den Issue-Text (§E.1).

## A. Ausgangslage

### A.1 Was heute ein Fehlschlag hinterlässt

| Baustein | Stand in allen sechs Bridges | Was fehlt |
| --- | --- | --- |
| Logging | ein `slog.TextHandler` auf stderr, Level über `DEBUG` und `<name>/maintenance/set/loglevel` (go-hamqtt `LevelVarSetter`) | Debug nur, wenn der Nutzer es *vorher* einschaltet; kein Ring; keine Zuordnung zu einem Vorgang |
| Zustand | online/offline, Zähler aufeinanderfolgender Fehler (daikin `cloudFails`, zendure je Gerät) | der **letzte Fehler** wird nirgends gehalten (Ausnahme: unifi je Loop, zendure 20 `Problem`-Einträge nur für `set`) |
| Befehle | Ablehnung nur als WARN-Logzeile (homeconnect `bridge/command.go:238`, unifi `command.go:404`) | Ergebnis, Geräteantwort, Rücklesewert |
| UI (go-bridgeui v0.4.1) | Health-Kacheln, `Problems`-Karte, Config-Kacheln | Diagnoseseite, Download, Issue-Text |
| Werkzeuge | `hc-util dump/connection-test`, `daikin2mqtt-util`, `zendure2mqtt-util report`, `unifi2mqtt --once`, `keba-util read`, `mtec-util` | stehen außerhalb des Daemons, der Nutzer muss sie finden, ausführen, die Ausgabe von Hand bereinigen |
| Bibliotheks-Hooks | go-mqtt `OnConnectError`, `OnDisconnect`, Breaker `OnStateChange`; go-hamqtt `OnResync`, `OnContained`, `OnUnroutable`, `discovery.Inspect` | **von keiner Bridge genutzt** (außer Breaker-Log); go-modbus hat gar keinen Beobachter |
| Persistenz | homeconnect `/data`, daikin Token-/Zeitplan-Store; zendure, unifi, keba, mtec: keine | ein Ort für Berichte, der einen Neustart überlebt |

### A.2 Geheimnisse und Kennungen heute

| Bridge | Redaktion heute | Lücken |
| --- | --- | --- |
| homeconnect | `profile.RedactAttr` per Schlüsselname (psk, key, iv, serialnumber, mac, …) | haId (enthält die Seriennummer, steht in jedem Topic), Host/IP, Gerätename; Fehlalarm bei jedem Attribut `key` (`main.go:96`, sichtbar in #59); ZIP-Dateiname enthält die MAC |
| daikin | keine im Log; nur die bereinigte Config-Ansicht | Client-Secret, Tokens, Gateway-Seriennummer/MAC/IP in HA-Gerät |
| zendure | keine (nur `mask()` im Util) | App-Token, Cloud-MQTT-Zugang, SN in Topics und Log |
| unifi | Typ `config.Secret` (gut) | Host, Site-Name, MACs in Topics, Client-Namen/IPs in `--once`, Broker-URL |
| keba, mtec | Passwörter sind `string` | Seriennummer in jedem Topic, Modbus-IP im Log |

Die neuen Issue-Formulare (unifi #72, keba #26, mtec #105, heute) verlangen
das **unveränderte Debug-Log**, eine **Rohwert-Datei** und die Konfiguration
**von Hand bereinigt**. Das ist genau der Schritt, an dem Kennungen lecken
(#59: haId, MAC im Dateinamen) oder der Nutzer aufgibt.

### A.3 Was die Issues zeigen

| Issue | Fehlte | Rundreisen |
| --- | --- | --- |
| homeconnect #93 | Merkmalsliste (`hc-util dump`), Debug-Log je Schritt, Geräteantwort auf den Schreibbefehl, Vergleich vorher/nachher | 3 |
| homeconnect #64 | nichts — der Melder lieferte alles von Hand; Angebot eines Proxy-Mitschnitts | 1 |
| homeconnect #59 | Build-Variante (cgo/tlspsk) stand nirgends; Melder leakte haId und MAC | 0, aber Datenleck |
| mtec #68 | welche Modbus-Unit-ID antwortet — kein Werkzeug, keine Logzeile | 1 + Handarbeit |

## B. Ziel

Wie go-fabric v14 §B, übertragen:

1. **Ein Vorgang, ein Bericht.** Start, Verbindung zum Gerät oder zur Cloud,
   Befehl, Discovery-Veröffentlichung: jeder Vorgang hinterlässt einen
   Bericht mit Zeitlinie, Schritten samt Dauer und typisierten Fehlerdaten,
   Nachrichten auf Kopfebene, Debug-Log genau dieses Vorgangs (unabhängig
   vom eingestellten Level), Umgebung, Ergebnis.
2. **Eine Diagnose mit Handlungsanweisung.** Ein Klassifikator je Bridge
   ordnet das Ergebnis einem stabilen Code zu (`code`, `responsibility`,
   `steps[]`, `evidence`): Nutzer, Umgebung, Gerät, Hersteller-Cloud oder
   diese Bridge.
3. **Download und Issue.** Versioniertes JSON (für die KI-Analyse des
   Betreibers) plus Markdown (issue-fertig), in zwei Fassungen. Geheimnisse
   in keiner, Kennungen in der öffentlichen gehasht. Der öffentliche Bericht
   **ersetzt** Debug-Log, Rohwert-Datei und Hand-bereinigte Config im
   Issue-Formular und steht **im Issue selbst**, nicht als Anhang.
4. **Neue Geräte ohne Rückfragen integrieren.** Ein Nutzer mit einem neuen
   oder nur teilweise unterstützten Gerät liefert mit einem Klick, was der
   Maintainer zum Abbilden braucht: was das Gerät anbietet, was die Bridge
   davon schon abbildet (und warum der Rest nicht), und wie sich das Gerät
   verhält, wenn der Nutzer es in der Hersteller-App oder am Gerät bedient.
   Ziel: das erste Issue reicht für einen Entwurf des Mappings.

## C. Der Schnitt

| Schicht | Was | Warum dort |
| --- | --- | --- |
| **go-bridgeui** Paket `diagreport` (neu, öffentlich) | Rahmen: Schema, Kopf, Umgebung, Schritte, Nachrichten, Log-Mitschnitt, Diagnose, Befunde, Abschnitte; Recorder; slog-Mitschnitt-Handler; Bereinigung; zwei Fassungen; JSON + Markdown; Aufbewahrung im Dateisystem; `Classifier`-Schnittstelle; gemeinsame Codes (MQTT, Config, Discovery) | alle sechs Bridges binden go-bridgeui schon ein; Rahmen und Anzeige in einem Modul, ein Release. Das Paket hängt nicht vom HTTP-Server ab, damit es später ausgelagert werden kann (§H Frage 1) |
| go-bridgeui Server/App | Diagnoseseite, Routen `GET /api/reports`, `/api/reports/{id}`, `/api/reports/{id}/{variant}.{json,md}` (dazu die Issue-Fassung), `POST /api/reports` (Bericht auf Abruf, `SameOrigin`), `POST /api/recordings` + Markierungen + Stopp (`SameOrigin`), Aktionen „Bericht herunterladen“, „Issue-Text kopieren“, „Issue öffnen“, „Gerät anlernen“; Übersetzung der Codes über die vorhandenen i18n-Bündel | Darstellung und Sprache bei der Oberfläche, wie go-fabric-ui |
| go-modbus | `Config.Observer`: je Anfrage Funktion, Unit, TID, Adresse, Anzahl, Dauer, Ergebnis (Exception-Code, Timeout, TID/Unit-Mismatch) — nie Nutzdaten von Schreibanfragen | Kopfebene wie go-fabrics `messages`; heute loggt go-modbus nur connected/disconnected |
| go-mqtt, go-hamqtt | keine Änderung; die Bridges hängen sich an die vorhandenen Hooks (`OnConnectError` mit `ReasonError`, `OnDisconnect`, `OnResync`, `OnContained`, `OnUnroutable`, `discovery.Inspect`) | die Hooks gibt es, sie werden nur nicht genutzt |
| je Bridge | Recorder an ihren Pfaden, Körper je Art, Klassifikator mit Katalog, Abschnitte (Profil/Merkmale, Register, Capabilities), Proben, Issue-URL auf das eigene Formular | das Geräte- und Protokollwissen liegt dort |
| Issue-Formulare | Feld „Diagnosebericht“ in `bug_report.yml`; neues `device_support.yml` (§E.2) | Einfügen statt drei Handarbeiten |

## D. Inhalt

### D.1 Rahmen (Schema `go-bridgeui.diagreport/v1`)

Gleich für alle Arten und alle Bridges:

- **Kopf:** ID, Art, Bridge (`homeconnect2mqtt`, …), Bridge-Version und
  Commit, Build-Variante (z. B. `tlspsk`/cgo), Installationsart (Add-on,
  Container, Binär), Go-Version, OS/Arch, Start, Ende, Ergebnis, Subjekt
  (Gerät/Upstream), Auslöser.
- **Umgebung:** Config als bereinigte Ansicht (Schlüssel und Form, keine
  Werte bei Geheimnissen), MQTT-Broker-Klasse (TLS ja/nein, Protokoll),
  Uhrzeit, Laufzeit, Speicher (aus `maintenance/stats`).
- **Schritte:** Name, Start, Dauer, Ergebnis, typisierter Fehler (Fehlerklasse,
  HTTP-Status, Hersteller-Code, Modbus-Exception, MQTT-Reason-Code), Daten
  des Schritts.
- **Nachrichten:** der Verkehr des Vorgangs auf Kopfebene: Zeit, Richtung,
  Ressource/Pfad/Funktion, Status, Dauer, Größe. Nutzlasten nie bei
  Schreibanfragen und Login; Antworten nur, wo sie keine Geheimnisse
  tragen (Allow-List je Bridge).
- **Log:** alle Sätze des Vorgangs auf Debug-Ebene, unabhängig vom
  Host-Level (§D.2).
- **Befunde:** Ergebnisse aktiver Proben (§D.6).
- **Abschnitte:** was die Bridge beisteuert (Merkmalsliste, Registerauszug,
  Capabilities), strukturiert und vorbereinigt.
- **Diagnose:** Code, Verantwortung, Schritte, Belege.

Größe gedeckelt auf 2 MiB je Bericht; zuerst fällt die Mitte von Log und
Nachrichten, `truncated` nennt den Schnitt.

### D.2 Log-Mitschnitt

go-bridgeui liefert einen `slog.Handler`, der den Handler der Bridge
umschließt (wie go-fabric `logring`):

- Debug-Sätze werden **immer** angenommen und in einen begrenzten Ring je
  Scope geschrieben; an den Konsolen-Handler gehen sie nur, wenn dessen
  Level es erlaubt. Die Konsole bleibt auf Info, der Bericht hat Debug.
- Scope = offener Vorgang (über den `context`) oder, für Bridges, die ohne
  Kontext loggen, das Subjekt-Attribut (`device`, `ha_id`, `sn`, `serial`,
  `site`). Die Bridges vereinheitlichen dafür den Attributnamen
  (Vorbereitung in jeder Bridge-Welle).
- Der Ring je Subjekt ist die Vorgeschichte für einen
  `connection`-Bericht, der erst beim Übergang auf „offline“ geschnitten wird.
- Speicherdeckel des Rings global (Vorschlag 4 MiB), damit ein Gerät mit
  vielen Meldungen die anderen nicht verdrängt: Deckel je Subjekt.

Der vorhandene `maintenance/set/loglevel` bleibt für die Konsole; der Nutzer
muss Debug nicht mehr vorher einschalten.

### D.3 Arten

| Art | Auslöser | Körper über den Rahmen hinaus |
| --- | --- | --- |
| `startup` | jeder Start | Config-Prüfung (`ValidationError`, Warnungen), Katalog/Profil/Register laden, MQTT-Verbindung, erste Upstream-Probe, Discovery-Erstveröffentlichung, Proben |
| `connection` | Übergang online → offline, fehlgeschlagener Erstkontakt, auf Abruf | je Subjekt: Zustandsfolge (homeconnect connecting/connected/reconnecting/offline), Versuche mit Backoff, Transport (TLS/PSK/AES, OAuth, Modbus-TCP, HTTP), Handshake-Schritte, letzter Fehler, Ratenlimit-Zähler |
| `command` | jeder abgelehnte oder fehlgeschlagene `set`; auf Abruf der Ring je Gerät (letzte 50, kompakt) | MQTT-Topic und Payload (bereinigt), Dispatch-Entscheidung, Anfrage an das Gerät (Kopf), Antwort mit Code, Rücklesewert und die Ereignisse der folgenden Sekunden |
| `discovery` | jede Containment-, Validierungs- oder Größen-Meldung von go-hamqtt; auf Abruf | `Inspect`-Befunde, `Containment`, verworfene Bündel, `OnResync`-Fehler, unroutbare Befehle |
| `device` | auf Abruf (UI-Knopf je Gerät, `maintenance/set/report`); automatisch beim ersten Kontakt mit einem Gerät, dessen Modell die Bridge nicht kennt | **Gerätesteckbrief:** Identität (Marke, Modell, Typ, Firmware/Profilversion), vollständige Fähigkeiten, wie sie das Gerät meldet (homeconnect: Merkmale mit Zugriff, Wertebereich, Enum-Werte, Programme und Optionen — heute `hc-util dump`; daikin: Management-Points und Characteristics; zendure: `properties/report`-Schlüssel; unifi: Gerätetyp/Modell und Capabilities; keba, mtec: Registerauszug), aktuelle Werte und **Abdeckung** (§D.3.1) |
| `recording` | vom Nutzer gestartet und beendet (UI, höchstens 15 min) | **Anlern-Mitschnitt** (§D.3.2): jede Wertänderung und jedes Ereignis des Geräts mit Zeitstempel, dazu Markierungen, die der Nutzer währenddessen setzt („Stufe 3 am Gerät gewählt“) |

`command` beantwortet die erste Rundreise von #93 ohne Rückfrage: was
gesendet wurde, was das Gerät geantwortet hat, welcher Wert danach kam,
welche Programme und Optionen das Profil anbot. Was die Bridge nicht sehen
kann — dass der Motor seine Drehzahl nicht ändert —, bleibt Sache des
Melders; der Bericht sagt ausdrücklich, dass „angenommen und
zurückgemeldet“ nicht „physisch ausgeführt“ heißt.

#### D.3.1 Abdeckung im Gerätesteckbrief

Für jede Fähigkeit, die das Gerät meldet, nennt der Bericht, was die Bridge
daraus macht: **kuratiert** (Katalog/Mapping-Eintrag, mit Name), **generisch**
(Rückfall-Abbildung, mit Plattform), **ausgelassen** (mit Grund: unbekannter
Typ, nicht lesbar, bewusst gefiltert) oder **unbekannt** (Wert ohne
Katalog-Eintrag, z. B. `value-unmapped` bei keba/mtec, ein Enum-Wert ohne
Übersetzung). Dazu die Entitäten, die daraus in HA entstehen (Plattform,
`unique_id`-Form, Kategorie) und die go-hamqtt-`Inspect`-Befunde dazu. Die
Kurzfassung oben im Issue ist eine Zeile je Kategorie mit Anzahl; die Liste
der nicht kuratierten Fähigkeiten folgt vollständig. Das ist die Arbeitsliste
für das Mapping.

#### D.3.2 Anlern-Mitschnitt

Der Nutzer startet in der UI „Gerät anlernen“, bedient das Gerät am Gerät
oder in der Hersteller-App und setzt dabei Markierungen mit kurzem Text;
die Bridge zeichnet alles auf, was vom Gerät kommt. Das ersetzt die
Messtabellen, die #93 von Hand erhoben hat (welche Werte sich bei „Boost“
ändern, ob `IntensiveLevel` sich rührt).

| Bridge | Was ankommt | Auflösung |
| --- | --- | --- |
| homeconnect | NOTIFY-Ereignisse des Geräts (`/ro/values`, Programme, Events) | ereignisgenau |
| daikin | Cloud-Polling; Änderungen zwischen zwei Abfragen | Poll-Intervall, für die Dauer verkürzt bis an das Ratenlimit (Zähler im Bericht) |
| zendure | lokales `properties/report` bzw. Cloud-MQTT | Poll-Intervall bzw. ereignisgenau |
| unifi | Ereignisse und Polling der Konsole | Poll-Intervall |
| keba, mtec | Modbus-Polling aller bekannten Register | Poll-Intervall, für die Dauer verkürzt (Pacing der Bridge bleibt) |

Regeln: der Mitschnitt **liest nur**, er schreibt nie und tastet keine
unbekannten Register oder Ressourcen ab; Werte erscheinen als Differenzen
zur Ausgangslage; Markierungen sind Nutzertext und gehen in der öffentlichen
Fassung durch die Text-Bereinigung. Was die Bridge nicht sieht (Motordrehzahl,
Leistungsaufnahme), kann der Nutzer als Markierung notieren — der Bericht hat
dafür ein freies Feld je Markierung.

### D.4 Diagnose-Katalog (Entwurf)

Verantwortung: `user`, `environment`, `device`, `vendor` (Hersteller-Cloud
oder Firmware), `bridge` (diese Software, Issue anlegen). Jede Bridge-Welle
beginnt mit einer Fakten-Notiz zu ihren Signalen (wie v14); die Tabelle
unten ist der Startpunkt, kein Ergebnis.

**Gemeinsam (go-bridgeui)**

| Code | Verantw. | Signal |
| --- | --- | --- |
| `config-invalid` | user | `ValidationError` mit Feldern |
| `mqtt-auth-refused` | user | CONNACK `NotAuthorized`/`BadUserNameOrPassword` (`ReasonError`) |
| `mqtt-unreachable` | environment | Dial-Fehler, DNS, Timeout |
| `mqtt-tls` | user/environment | `ErrInvalidCAFile`, Handshake |
| `discovery-contained` | bridge | go-hamqtt `OnContained` |
| `discovery-invalid` | bridge | `ValidationError`, `ErrUnpublishable`, Bündel zu groß |
| `command-unroutable` | user/bridge | `OnUnroutable`, `ErrMalformedSet`, `ErrSetConversion` |
| `internal` | bridge | alles andere |

**homeconnect** — `device-unreachable` (Dial), `tls-psk-unsupported`
(`ErrTLSPSKUnsupported`: falsches Image, #59), `crypto-desync`
(`CryptoError`: Schlüssel passen nicht zum Gerät, Profil neu laden),
`services-forbidden` (403 auf `/ci/services`, #64), `init-timeout`,
`profile-invalid`, `appliance-not-in-profile`, `write-window-closed`
(541: Fernstart am Gerät nicht freigegeben), `feature-not-writable`,
`write-refused` (Code ≠ 0 der Antwort).

**daikin** — `oauth-client-missing`, `oauth-reauth-required`,
`cloud-rate-limited` (mit Zählern und Retry-After), `cloud-circuit-open`,
`cloud-unreachable`, `faikin-unreachable`, `write-queue-full`.

**zendure** — `local-unreachable` (nach `unreachableAfter`),
`cloud-token-invalid` (`DecodeToken`), `cloud-login-refused` (code/msg),
`cloud-mqtt-failed`, `write-refused`.

**unifi** — `api-key-refused` (`ErrUnauthorized`), `capability-forbidden`
(`ErrForbidden`, `ErrCapabilityUnavailable`), `console-unreachable`,
`site-not-found`, `classic-login-failed`, `rate-limited`,
`console-version-untested` (Hinweis, kein Fehler).

**keba, mtec** — `modbus-unreachable`, `modbus-timeout`,
`modbus-unit-mismatch` (mit Probe der antwortenden Unit-IDs, #68),
`modbus-exception-illegal-address` (Firmware/Registerkatalog),
`modbus-exception` (übrige Codes), `register-catalog-missing` (mtec),
`value-unmapped` (Katalog-Lücke: bridge).

Die UI gruppiert nach Verantwortung; die Feinheit ist für Bericht, KI und
Issue. Katalogpflege wie v14 §I.7: jedes Issue mit `internal` endet, sobald
die Ursache klar ist, in einem neuen Code mit Test.

### D.5 Geheimnisse und Kennungen

**Nie im Bericht, in keiner Fassung:** MQTT- und Web-Passwort, PSK/IV
(homeconnect `psk64`, `iv64`, Inventory), OAuth Client-Secret, Access- und
Refresh-Token (daikin), App-Token und Cloud-MQTT-Zugang (zendure),
API-Key und Classic-Passwort (unifi), Faikin-Passwort; Nutzlasten von
Login-Anfragen.

**Zusätzlich gehasht in der öffentlichen Fassung** (stabil je Bericht,
Salz nur in der vollen): haId, Seriennummern, MAC, IP (Klasse bleibt:
privat/öffentlich/link-local), Hostnamen, Gerätenamen, Site-Namen und -IDs,
UniFi-Client-Namen, ONECTA-Geräte-IDs, Broker-URL, Pfade. Modell, Marke,
Firmware-Stand, Merkmals- und Registernamen bleiben (sie benennen einen
Typ, keine Installation — wie `model`/`paramset` in go-fabric). Topics
werden segmentweise behandelt: das Präfix bleibt, Kennungs-Segmente werden
gehasht.

**Bereinigung an der Quelle:** Schlüssel-Liste der sensiblen
Log-Attribute (vereinheitlicht aus homeconnect `RedactAttr` und unifi
`config.Secret`), dazu die bekannten Geheimniswerte der laufenden Config in
jedem Text. Ein Log-Attribut behält in der öffentlichen Fassung seinen Wert
nur, wenn sein Schlüssel als beschreibend klassifiziert ist (`err`,
`state`, `code`, `feature`, …) oder der Wert Zahl/Bool/Dauer ist; neue
Schlüssel sind verdeckt, bis sie klassifiziert sind.

**Test je Bridge:** ein Vorgang mit bekannten Geheimnissen (Passwort, PSK,
Token, API-Key) und bekannten Kennungen; keine Fassung enthält ein
Geheimnis, die öffentliche keine Kennung im Klartext. Nebenbei behoben:
der `key`-Fehlalarm in homeconnect und die fehlende Redaktion in daikin,
zendure, keba, mtec.

### D.6 Aktive Proben

Wo die Bridge die Umgebung selbst prüfen kann, in `startup` und auf Abruf
in `connection`: TCP-Erreichbarkeit und DNS des Geräts/der Cloud,
TLS-Handshake, MQTT-Anmeldung, Uhrzeit-Plausibilität (OAuth, TLS),
Modbus-Unit-ID-Probe (keba, mtec), Build-Variante gegen
Gerätebedarf (homeconnect TLS-PSK), Capability-Probe (unifi). Ergebnis als
Befunde mit Schritten.

### D.7 Aufbewahrung

Die letzten 20 Berichte je Art, im Dateisystem: Add-on `/data/diagreports`,
Container/Binär `<state-dir>/diagreports` (XDG-State, neu für zendure,
unifi, keba, mtec; per `DATA_DIR` überschreibbar). Erfolgreiche Vorgänge
kompakt (ohne Log und Nachrichten), fehlgeschlagene vollständig. Dateien
0600. Ohne schreibbares Verzeichnis: nur im Speicher, mit Hinweis in der UI.

## E. Der Weg ins Issue

### E.1 Der Bericht steht im Issue

GitHub nimmt keine Anhänge über eine URL, und eine Formular-URL ist auf
etwa 7 000 Zeichen begrenzt (`ISSUE_URL_MAX` in go-fabric-ui). Ein
Issue-Text darf dagegen bis 65 536 Zeichen lang sein. Daraus:

- **Issue-Fassung:** eine dritte Darstellung der öffentlichen Fassung,
  gedeckelt auf 60 000 Zeichen: Kopf und Diagnose als Markdown, danach der
  öffentliche Bericht als JSON in einem einklappbaren `<details>`-Block.
  Passt er nicht, fällt zuerst die Mitte von Log und Nachrichten, dann der
  Mitschnitt außerhalb der Markierungen; `truncated` nennt den Schnitt, und
  der Text sagt, dass der volle öffentliche Bericht auf Nachfrage als Datei
  nachgereicht werden kann.
- **„Issue öffnen“** tut zwei Dinge in einem Klick: es legt die
  Issue-Fassung in die Zwischenablage (im Klick, vor jedem `await`, wie
  go-fabric-ui) und öffnet das passende Formular, vorausgefüllt mit Titel,
  Version, Installationsart, Modell und Diagnose-Code (Felder `version`,
  `installation` nur im Fehlerbericht, `model` nur in der
  Geräteunterstützung; der Code steht im Titel; die Texte des
  Installations-Dropdowns liefert die Bridge über
  `Bridge.InstallOptions`, sonst `DefaultInstallOptions`). Das Formular hat ein
  Feld „Diagnosebericht“, in das der Nutzer nur noch einfügt; der Hinweis
  dazu steht im Feld selbst und in der UI.
- Ist der Bericht klein genug für die URL (typisch bei `startup` und
  `connection`), geht er ganz in die URL und das Einfügen entfällt.
- Kein Token, kein Dienst dazwischen: die Bridge spricht nie selbst mit
  GitHub.

### E.2 Zwei Formulare

| Formular | Für | Felder |
| --- | --- | --- |
| `bug_report.yml` (gibt es) | etwas geht nicht | wie heute; neues Feld „Diagnosebericht“, liegt er vor, entfallen Debug-Log, Rohwerte und Config |
| `device_support.yml` (neu, de/en) | neues oder teilweise unterstütztes Gerät | Modell (vorausgefüllt), was fehlt oder falsch ist (Freitext), Gerätesteckbrief (`device`), optional Anlern-Mitschnitt (`recording`) |

Die UI wählt das Formular nach der Art: `device` und `recording` →
`device_support.yml`, alles andere → `bug_report.yml`. Ein unbekanntes
Modell zeigt auf der Startseite der UI einen Hinweis „Gerät nicht
vollständig unterstützt — Steckbrief senden“.

### E.3 Ablauf

1. Fehlschlag → die Problems-Karte der UI zeigt die Diagnose (Code,
   Verantwortung, Schritte, übersetzt) und verlinkt den Bericht.
2. Diagnoseseite: Liste je Art, „Bericht erstellen“ für `device` und
   `connection` auf Abruf.
3. Aktionen: „Vollen Bericht herunterladen“ (für die eigene KI),
   „Öffentlichen Bericht herunterladen“, „Issue-Text kopieren“, „Issue
   öffnen“.
4. „Issue öffnen“ nach §E.1, Formular nach §E.2.
5. Der Issue-Text nennt Schema-Version und Code, damit eine Analyse ihn
   erkennt.

KI-Richtlinie: der Bericht ist maschinell erzeugte Rohdaten der Bridge,
die Diagnose ein deterministischer Klassifikator — keine KI-Analyse im
Sinne von `AI_POLICY.md`. Die Formulare sagen das neben dem neuen Feld.

Ohne Web-UI (headless): `<bridge>-util report list|show|export --public`
liest dasselbe Verzeichnis; dazu `<name>/maintenance/set/report`
(erzeugt `device`) und der Kopf des letzten Berichts retained unter
`<name>/maintenance/report` für eine HA-Benachrichtigung. Nicht unter
`<name>/diagnostics/last`: `diagnostics` wäre eine Funktion außerhalb von
mqtt-smarthome 2.0, die die Migrations-Sweeps der Bridges
(`topic.IsFunction` auf der zweiten Ebene) nicht kennen (Owner 2026-12-19).

## F. Wellen

1. **go-bridgeui:** Paket `diagreport` (Rahmen, Recorder, Mitschnitt-Handler,
   Bereinigung, Fassungen, Store, Klassifikator, gemeinsame Codes) +
   Diagnoseseite, Routen, i18n de/en + Geheimnis-Test + Doku. Release.
2. **go-modbus:** `Config.Observer` (Kopfebene, ohne Schreib-Nutzlast).
   Release.
3. **go-homeconnect2mqtt** (Anlass): `startup`, `connection`, `command`,
   `device` mit Abdeckung, `recording` (NOTIFY-genau); Katalog;
   Redaktions-Fixes; Formularfeld und `device_support.yml`; Doku-Abschnitt
   Troubleshooting auf Codes umgestellt.
4. **go-daikin2mqtt + go-zendure2mqtt** (Cloud-Muster: OAuth, Token,
   Ratenlimit).
5. **go-unifi2mqtt.**
6. **go-keba2mqtt + go-mtec2mqtt** (Modbus-Muster, Unit-ID-Probe).

Jede Bridge-Welle: Fakten-Notiz zu den Signalen → Katalog → Recorder →
Golden-Tests je Code (aus Fixtures bzw. Fake-Gerät) → Geheimnis-Test →
Formular und Doku. Releases nur nach Owner-Freigabe.

## G. Besser als vorher, der richtige Schnitt

- **Besser als vorher:** Heute bleibt eine WARN-Zeile, sofern der Nutzer
  das Log überhaupt hat; Debug fehlt fast immer, weil es vorher
  eingeschaltet werden muss; der letzte Fehler ist nirgends gespeichert;
  Rohwerte und Config bereinigt der Nutzer von Hand und leakt dabei
  Kennungen (#59). Danach: ein Klick und Einfügen, keine Rückfrage für die Grunddaten,
  keine Kennung im Klartext, und für Nutzer-/Umgebungsfehler eine
  Anleitung statt eines Issues.
- **Gleiche Anforderungen wie go-fabric:** ein Vorgang ein Bericht;
  Debug-Mitschnitt immer an; zwei Fassungen, Geheimnisse in keiner,
  Bereinigung an der Quelle, Test mit bekannten Geheimnissen; Codes im
  Modul mit englischen Standardtexten, Übersetzung in der UI;
  Verantwortung + Schritte + Belege; 20 je Art, persistiert, Erfolge
  kompakt, 2 MiB; Host-Abschnitte; Issue-Ziel beim Host; Katalogpflege.
- **Schnitt:** Rahmen und Anzeige einmal in go-bridgeui, Protokollwissen
  in jeder Bridge, Beobachtung über die vorhandenen Bibliotheks-Hooks; nur
  go-modbus bekommt einen neuen.
- **Grenzen, im Bericht benannt:** was ein Gerät physisch tut (#93),
  Entscheidungen der Hersteller-Cloud, Netz jenseits der Proben.

## H. Owner-Entscheidungen (2026-12-18)

| Frage | Wahl |
| --- | --- |
| Ort des Rahmens | Paket `diagreport` in go-bridgeui, ohne Abhängigkeit vom HTTP-Server (später auslagerbar) |
| Reihenfolge | Welle 1 go-bridgeui, Welle 2 go-modbus, dann homeconnect zuerst; danach daikin + zendure, unifi, keba + mtec (§F) |
| Issue öffnen | vorausgefülltes Formular der Bridge + Datei-Upload durch den Nutzer (§E.4) |
| Schwerpunkt | Integration neuer Geräte: Arten `device` (mit Abdeckung) und `recording` (Anlern-Mitschnitt), eigenes Formular `device_support.yml` |
| Bericht im Issue | ja: Issue-Fassung im Issue-Text (bis 60 000 Zeichen, JSON in `<details>`), per Zwischenablage + vorausgefülltem Formular; kein Download-Upload nötig (§E.1) |
| MQTT | ja: `<name>/maintenance/set/report` erzeugt einen `device`, `<name>/maintenance/report` meldet den Kopf des letzten Berichts (2026-12-19 statt `diagnostics/last`) |

UniFi-Clientdaten (2026-12-19): im `device` und im Mitschnitt nur Anzahlen
und Typen, in beiden Fassungen; keine Namen, MACs, IPs, Hostnamen, SSIDs.
