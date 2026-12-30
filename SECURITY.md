# Security policy

## Supported versions

Only the latest release of `github.com/SukramJ/go-bridgeui` receives fixes. The module
is v0.x: consumers pin an exact version.

## Reporting a vulnerability

Report it privately through GitHub's private vulnerability reporting:
<https://github.com/SukramJ/go-bridgeui/security/advisories/new>.
Do not open a public issue. Include the version, the bridge and
how its page is opened (directly, through a proxy, through Home Assistant's
Ingress), and the request, page or report that reproduces it. Remove
passwords and tokens first.

## Scope

In scope: anything a device on the network, a web page in the operator's
browser, or text from a device, a cloud service or MQTT can do through this
module — a route that answers without the credentials that are set, a write a
foreign page triggers, script running in the page, a crash or unbounded
memory, a secret handed to the redactor that appears in a diagnostic report,
or an identifier named to the recorder that is readable in a report's public
variant. The workflows of this repository are in scope too.

Out of scope: the bridge's own code and configuration, including its
`Backend` and the routes it adds with `Options.Routes`. By design the page
asks for no password when none is set, may be framed (Home Assistant's
Ingress needs it), and is served over plain HTTP; a proxy provides TLS. Who
may open the page is in the README's "Who may open the page" section.
