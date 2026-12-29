# Changelog

What changed in each release, and what it means if you run Calabi.

Every entry is written from the user's side: what behaves differently now, not
what moved in the code. The binaries for each version, their checksums, and the
build manifest that ties them to a source commit are on the
[releases page](https://github.com/calabinet/calabi/releases).

This file starts at 1.8.0. Earlier releases have their artifacts and
verification instructions on the releases page, but no written changelog.

## 2.16.0 — 2026-12-29

This release prepares the client for the next desktop release. The coordinator,
the edge and Calabi Manager carry the new version number but are otherwise the
same as in 2.15.0.

### Upgrading

- **Self-hosted servers:** nothing to do. Clients on 2.16.0 work with a 2.15.0 server.
- **Windows computers that accept Remote Desktop:** the installed service now sets three graphics policies. See **Remote Desktop** below before you update if you manage those yourself.

### Remote Desktop

- **Changed** — On a Windows computer with Remote Desktop turned on, the installed service prefers H.264 hardware encoding, H.264 4:4:4 and hardware graphics adapters for Remote Desktop sessions. It fills in only the policies that are not set, never turns Remote Desktop on, and restarts nothing. The policies apply to every Remote Desktop session on that computer, and stay when you uninstall Calabi.
- To opt out, set `AVCHardwareEncodePreferred`, `AVC444ModePreferred` or `bEnumerateHWBeforeSW` to `0` under `HKLM\SOFTWARE\Policies\Microsoft\Windows NT\Terminal Services`. A value that is already there is never changed, and one that Calabi added is not added again after you delete it.
- **Added** — A Windows device tells the mesh devices that may sign in to it whether Remote Desktop is turned off, so the desktop app can say so before you enter a password. Other devices get no answer. Earlier versions do not answer, and signing in to them works as before.

### Mesh connectivity

- **Fixed** — File transfer is available on a device that reaches others only through a relay.

### Local console

- **Changed** — The button that removes the selected file transfers is in the header of the list's actions column.

### Packages and upgrades

- **Changed** — The host side of unattended remote control, used by the desktop app, can reconnect after a network interruption, change the resolution and scaling of a physical screen, and restore the screens after an interrupted session. It is still off until the owner of the computer turns it on in the desktop app.
- Desktop and Android releases follow separately and have their own changelogs.

## 2.15.0 — 2026-12-28

This release fixes security problems in self-hosted servers, in the local console
when other machines can reach it, and in OAuth sign-in on endpoints. Read
**Upgrading** before you install it.

### Upgrading

- **Self-hosted servers:** update the coordinator and every edge together,
  coordinator first. An edge and a coordinator on either side of this release do
  not accept each other's endpoint grants, and endpoints are down until both are updated.
  Devices can follow later. No setting has to change; with the new
  `docker-compose.yml`, disabling or deleting a device also ends its endpoints at
  once instead of within 10 minutes.
- **A local console bound beyond loopback:** the generated unlock secret changes
  once, and `/metrics`, `/logs` and `/tunnels` now ask for it. Set
  `CALABI_METRICS_TOKEN` for a Prometheus server on another machine. If people you
  don't trust could reach the console, replace the credentials an exported
  configuration would have shown.
- **Endpoints with OAuth sign-in:** visitors sign in again once.

### Security

- **Fixed** — Self-hosted: a device that was waiting for approval, or that an administrator had barred from publishing, could still open endpoints. Publishing now needs a grant of its own, which only an approved device gets.
- **Fixed** — The local console showed its log, which contained the generated unlock secret, to other machines without asking for it. This concerned only consoles bound beyond loopback with `CALABI_STATUS_ADDR`; the default is not affected.
- **Fixed** — OAuth sign-in on an endpoint could be passed without signing in. Sign-in state and visitor sessions are now separate, and tied to the host, the provider and the endpoint's settings.
- **Fixed** — OAuth and Basic authentication are checked on every request, not only on the first one of a connection. Behind a proxy that shares connections between visitors, one visitor's sign-in could cover another's requests.
- **Fixed** — An endpoint whose OAuth settings are invalid or not loaded yet answers 503 instead of letting visitors through.

Thanks to **Adam Palmer** ([CWA Security](https://cwasec.com), GitHub:
[adam-palmer1](https://github.com/adam-palmer1)) for privately reporting the
first three: publishing without approval, the console log, and OAuth sign-in.
Thanks also to [orshih6](https://github.com/orshih6), who privately reported the
OAuth sign-in problem first.

### Self-hosted servers

- **Added** — Address protection: an external address, a domain or a port, belongs to the device that has it, and no other device can take it while that one is offline. Off by default; turn it on with `calabi-coord endpoint enforce` or in Calabi Manager under Endpoints → Addresses.
- **Added** — `calabi-coord endpoint` and Calabi Manager list whose each address is, and confirm, assign, reserve or release it. Deleting a device can release its addresses too.
- **Added** — `calabi-coord device revoke` shuts out a lost device's key for good.
- **Added** — Edges ask the coordinator about their devices, on the same machine or over TLS from another one with a credential per edge. Disabling or deleting a device ends its endpoints at once, and a coordinator that is briefly away does not interrupt endpoints that are up.
- **Fixed** — An edge without an endpoint domain starts. Leaving `CALABI_TUNNEL_DOMAIN` empty used to stop it, and the mesh relay with it. HTTPS and TLS endpoints stay off until a domain is set.
- **Changed** — A device that asks for an address that is not its own is told so, and tries again by itself.

### Mesh connectivity

- **Fixed** — Devices on the same local network return to the direct local path instead of staying on a route over the internet.
- **Fixed** — After changing its local UDP port, a device opens the new one before reporting it, so that strict firewalls do not block it.

### Local console

- **Added** — `CALABI_METRICS_TOKEN` lets a Prometheus server on another machine read `/metrics`, and nothing else.
- **Fixed** — Switching organizations registers the device again by itself.

### Packages and upgrades

- **Changed** — The Windows and macOS daemon contains the host side of unattended remote control for the desktop app. It is off until the owner of the computer turns it on in the desktop app, and a command-line installation does not have the parts it needs.
- Desktop and Android releases follow separately and have their own changelogs.

## 2.14.0 — 2026-12-10

### Mesh connectivity

- **Fixed** — A transient STUN timeout retains the recently confirmed public endpoint for bounded retries instead of immediately removing it from discovery.
- **Fixed** — Active devices that repeatedly fail to establish any direct path can rotate their local UDP port and retry discovery, with cooldowns and protection for existing direct connections.

### Local console

- **Added** — Endpoint creation and endpoint lists show HTTPS certificate coverage and issuance status, including inherited certificates and retry guidance when issuance fails.
- **Changed** — Bundled by Desktop 3.7.0 and Android 3.6.0. The mesh recovery changes run on clients and do not require a coordinator or relay upgrade.

## 2.13.0 — 2026-12-05

### Self-hosted servers

- **Added** — Calabi Manager provides a browser administration interface for self-hosted devices, subnets, host substitute-address requests, endpoints and invitations.
- **Added** — Administrators can approve and revoke advertised resources, manage device access and initialize or change their management password.
- **Changed** — The self-hosted interface uses one built-in node and aligns device, subnet, service and endpoint management across the server and client.

### Local console and devices

- **Added** — New clients automatically register and prove their device public key when signing in; administrators can recover a device after its key changes.
- **Added** — Device suspension is enforced across endpoint and mesh access, with a visible suspended state in the local console.
- **Changed** — Available subnets show individual substitute addresses separately; turning off subnet acceptance also filters their routes.

### Desktop client

Requires the Calabi desktop app for Windows or macOS.

- **Fixed** — Windows remote desktop input handles mobile UAC interaction more reliably, preserves transferred file timestamps and adapts to desktop window resizing.

### Packages and upgrades

- **Added** — Signed source provenance and seven-platform archives include Calabi Manager alongside the client, edge and coordinator.
- **Changed** — Desktop 3.6.0 and Android 3.5.0 pin this core release. Upgrade the self-hosted coordinator before Manager and clients to use the new management capabilities.

## 2.12.0 — 2026-11-30

- **Added:** The local console shows a persistent new-version notice with a direct link to update settings, including security, required and installation states.
- **Added:** Windows remote desktop hosts can receive an explicitly sent Android file directly into Downloads/Calabi, with transfer progress, cancellation and protection against overwriting existing files. Upgrade the Android app to 3.4.0 and the Windows desktop app to 3.5.0 together.
- **Added:** Compatible Android clients can use native Windows minimize and close controls in applications whose title bars do not handle native touch reliably.
- **Fixed:** Selecting files in Windows Explorer no longer briefly opens the Android keyboard, while rename, address, search and actual text fields retain keyboard support.

## 2.11.0 — 2026-11-29

### Mesh and diagnostics

- **Added:** Relay-assisted synchronization of peer hole-punching probes. Active peers can exchange encrypted discovery triggers through their existing relay to recover a direct connection sooner. Upgrade both peers to use synchronized probing; no coordinator or relay upgrade is required.
- **Changed:** Active peers respond promptly to authenticated discovery probes while waiting for a direct path, with bounded retries and cooldowns.
- **Fixed:** Same-network devices prioritize reachable local endpoints and resist switching to an external hairpin route after a single latency spike.
- **Added:** Device details show the active connection path and transport address, distinguishing local and external direct connections and displaying relay latency when applicable.
- **Fixed:** NAT diagnostics isolate mapping and filtering probes and validate response sources, preventing earlier probes from opening the very mappings being measured.
- **Fixed:** NAT diagnostics distinguish different external routes and retain confirmed UDP reachability when RFC 5780 support is incomplete.

### Windows remote desktop host

- **Added:** A Windows host helper reports verified text-input focus to the Android remote desktop client so its keyboard can open after a text field is tapped, including fields in elevated application windows. Use Android 3.3.0 with an upgraded Windows host.

### Packages and upgrades

Desktop 3.4.0 and Android 3.3.0 pin this core release. Install the corresponding product package to upgrade its bundled core. Standalone core archives and self-hosted component archives retain their separate checksums and signed provenance.

## 2.10.0 — 2026-11-26

### Mesh and diagnostics

- **Added:** On-demand Network and NAT diagnostics in the local console Tools page and `/v1/netcheck` API, classifying NAT1–NAT4 behavior, direct peer-to-peer hole-punching suitability, and local, mesh, and masked external IP addresses.
- **Added:** Authorized cross-member remote login and file-copy grants across mesh devices, managed through coordinator rules and existing device credentials.
- **Added:** Standalone `calabi-stun` dual-IP RFC 5780 STUN server (`pkg/stunserver/cmd/calabi-stun`) for optional self-hosted NAT diagnostics.
- **Fixed:** File-transfer leases and short-lived certificates now tolerate up to ±5 minutes of clock skew between devices.
- **Fixed:** Standalone clients consistently report their product type and application version during registration.

### Packages and upgrades

The core release includes the standalone client, edge and coordinator. Desktop (`3.3.0`) and Android (`3.2.0`) packages carry their own product version and lock this core release. Verify the archives against the published checksums and signed build manifest.

## 2.9.0 — 2026-11-21

### Mesh

- **Changed:** Published IPv4 subnets use their real addresses by default. Request a substitute address for a specific host when you need one. Upgrade the coordinator and clients to use per-host requests.
- **Added:** The local console lists published routes and individual substitute-address requests separately, with their approval and publication status.
- **Added:** Approved devices can use self-hosted desktop RDP without a platform account. Upgrade the coordinator and both desktop endpoints. Windows credentials, certificate checks and access rules still apply.

### Client console

- **Changed:** The overview charts adapt to wider screens and show 30-day traffic history when space allows.
- **Changed:** Edit locally proxied endpoints from the client. Take over an endpoint owned by another device before editing it from this client.
- **Added:** The client can check local target reachability while you enter the address in the endpoint form.
- **Added:** A separate OpenWrt integration provides native LuCI configuration for mesh, subnet routing and endpoints. See [Calabi for OpenWrt](https://github.com/calabinet/calabi-openwrt) for packages and supported firmware.

### Packages and upgrades

The core release includes the standalone client, edge and coordinator. Desktop, Android and OpenWrt packages carry their own product version and source lock. Verify the archives against the published checksums and signed build manifest.

## 2.8.0 — 2026-11-11

## Changes

- **Added:** Product-aware update and version diagnostics for the local console and shared mobile interface. Version labels are available in ten languages.
- **Added:** Update checks in self-hosted mode, with local configuration and no platform update reporting.
- **Changed:** Core updates use a dedicated channel and update state. Desktop package updates retain their existing channel and policy history.
- **Changed:** Desktop and Android applications have independent repositories and release versions. The shared daemon, local browser console, mobile core, edge and coordinator sources remain in this core repository.
- **Fixed:** Desktop update requests select the desktop updater consistently. An unavailable desktop updater no longer falls back to updating the core.

## Packages and upgrades

This core release contains CLI/daemon, edge and coordinator archives for Windows x64/ARM64, macOS Intel/Apple Silicon, and Linux amd64/arm64/armv7. Native desktop installers and the Android APK are published separately as version 3.0.0.

The local browser console reports the running core version, 2.8.0. A daemon owned by a desktop installation is upgraded with that desktop package. Package-manager installations continue to use their package manager. Existing standalone Linux installations can upgrade through their established installation method before using the new core update channel.

## Verify downloads

Verify the client archives with SHA256SUMS, edge archives with SHA256SUMS.edge, and coordinator archives with SHA256SUMS.coord. The signed build-manifest.json records the public source commit, toolchain, production public CA and every archive and binary hash. Compare binary hashes when reproducing a build; archive timestamps can change archive hashes.

Source repository: https://github.com/calabinet/calabi
Source commit: `26260f97adebe7e38ca10daf8a35bb412128832a`.

## 2.7.0 — 2026-11-10

### Desktop client (Windows and macOS)

Install the Calabi desktop app for Windows or macOS to use the features below. Remote assistance lets you help another user on a Windows PC running the Calabi desktop app. They approve screen sharing and grant keyboard and mouse control separately.

- **Added** — Sign in to your own Windows desktop. Choose a recent device to reconnect and optionally save its login credentials on this computer.
- **Added** — Open an SSH terminal for a Linux device. Use the SFTP panel to upload, download, and manage remote files.
- **Added** — Switch between SSH and remote desktop sessions in a shared workspace.
- **Changed** — Windows remote desktop sessions use native rendering by default, with Canvas as a fallback. On Windows, the main Calabi window stays visible while the remote login dialog is open.
- **Changed** — The device and file transfer pages link to their respective switches in the local receiving settings. Assistance and file reception take effect immediately. Inbound connection and subnet settings take effect on save.
- **Fixed** — Windows native remote desktop sessions no longer flicker when leaving full screen with F11 or the session panel.

### Mesh

- **Added** — Configure and preview access rules by protocol and destination port. TCP and UDP can use port ranges, and ICMP has its own rule type.
- **Fixed** — The desktop and Android clients show a specific message when the device limit is reached and distinguish it from a connection still in progress.

### Platform administration

- **Added** — View service health and recent logs in the administration console.

## 2.6.0 — 2026-11-03

### Mesh

- **Changed** — Online devices appear first in the peer list, and the client refreshes mesh status when you return to the window.
- **Fixed** — Your saved node preference is retained after a restart.

### Local console

- **Added** — Pair a browser with the Linux file service using a one-time link. You can manage files in the console and revoke a browser session without interrupting an approved transfer.
- **Added** — Start or stop mesh from the desktop tray.
- **Changed** — On Windows, the account using the desktop during installation can restart the service from the tray without an elevation prompt. The service is now displayed as **Calabi Client Service**.

### Mobile

- **Fixed** — Android shows the home screen once its initial data is ready, so its sections appear together.

## 2.5.1 — 2026-10-30

### Mesh

- **Changed** — Idle devices use bounded, on-demand connectivity probes and less background keepalive traffic, while devices on the same local network can still connect directly.
- **Changed** — Coordinators share network snapshots and send incremental updates, reducing repeated processing and network traffic in large organizations. Updated clients are needed for the client-side savings.
- **Fixed** — Large groups of devices can recover from coordinator interruptions without endless registration retries. Authorization is rechecked during recovery, and revoked access continues to stop stale updates.

### Local console

- **Fixed** — Desktop tray menus follow the interface language in all ten supported languages, and Windows tray clicks and installer layout behave more consistently.

### Mobile

- **Fixed** — Android closes the replacement prompt after a successful device replacement and provides clearer background-running guidance with a fallback when vendor settings are unavailable.

## 2.5.0 — 2026-10-26

**Keep file transfers ready across restarts.** Linux installations can manage
file transfers as a background service. Windows, macOS, Linux and Android
remember whether you enabled receiving; new installations still start with
receiving off, and incoming files still require confirmation.

### Mesh

- **Added** — **A managed Linux file service.** System service installation
  also installs an ordinary-user file service with startup and status controls.
  Manage files in the daemon console, choose a transfer directory, and optionally
  save completed, verified files there. Reception can stay off while the
  management page remains available.
- **Changed** — **Reception preferences survive restarts.** Turning receiving
  on or off is remembered across normal restarts and upgrades. Signing out,
  changing organizations or replacing the file identity does not carry an old
  permission into the new context.

### Local console

- **Added** — **Search for endpoints, devices and file transfers.** The file
  list offers All, Receive and Send filters, keeps records in creation-time
  order, and shows every file in an outgoing batch.
- **Changed** — **Clearer device and transfer views.** Mesh status cards and
  organization device counts return, dialogs follow the client's theme, and
  unavailable receiving devices have shorter status labels.
- **Fixed** — **Saving received files, including replacing an existing file.**
  Save errors no longer incorrectly claim that the original source was moved.
  Removing a source used by a task explains which transfer record to remove,
  and file-agent failures are available in the client's diagnostic log.
- **Fixed** — **macOS incoming-file windows could appear before their contents
  or take time to close after a decision.** The window waits until its contents
  are ready and responds immediately to accept or reject; failed decisions are
  reported without bypassing live authorization checks.
- **Fixed** — **Windows upgrades could lose login information and device
  identity.** Upgrade while retaining data is now the default. Installation
  messages follow the selected language and the installer closes the installed
  desktop and file helper before replacing files. Firewall setup is embedded
  in the client instead of leaving a separate script in the install directory.

### Mobile

- **Changed** — **Compact, expandable search on Android.** Endpoint, device
  and file lists use the same search control sized for small screens.
- **Fixed** — **Android file actions now reflect the receiving device's
  availability.** Sending is disabled when the receiver is unavailable, its
  status is more visible, and duplicate IP-copy actions have been removed.

## 2.4.0 — 2026-10-25

**Send files to your mesh devices.** File transfers are now available in the
Windows, macOS and Android clients. Both devices need a client and coordinator
that support file transfers. Receiving is off until you enable it, and each
incoming request needs confirmation.

### Mesh

- **Added** — **File transfers over existing direct or relay connections.**
  Send one file or a batch, accept or reject incoming files, and save verified
  files to a location you choose. Transfers support pause, resume and cancel;
  interrupted transfers keep their progress, and cancellation is synchronized
  when the other device becomes reachable again.
- **Added** — **A terminal and browser file agent for Linux.** Run it as an
  ordinary user alongside the daemon. The browser file agent uses a designated
  directory for file selection and export.

### Local console

- **Added** — **A unified file transfer centre.** Incoming and outgoing files
  are distinguished, with task filters and a send drawer. Compact tables adapt
  to smaller windows. The device list shows online status and received/sent
  traffic; subnet and service icons open device details.
- **Added** — **Actions in incoming-file reminders.** Windows notifications
  offer accept and reject. macOS uses a Calabi receipt window with visible
  buttons, without a duplicate system notification.

### Mobile

- **Added** — **Android file transfers and system sharing.** Share one or more
  files from another app to Calabi, choose a mesh device, and send. Incoming-file
  notifications offer accept and reject, and completed files can be saved using
  the system file picker. Device rows show their owner's name when available.
- **Fixed** — **The Android quick-settings tile could remain inactive after
  connecting inside the app.** Its state now follows the connection.

## 2.3.0 — 2026-10-18

**TLS endpoints, on your own node.** Nothing to configure: no config file
changed. Update the node before you create a TLS endpoint on it — an older node
can't serve one. Nodes run by Calabi don't take TLS endpoints.

### Endpoints

- **Added** — **TLS endpoints.** A self-hosted node — one connected to
  calabi.net, or one you run with your own coordinator — now also serves TLS
  endpoints on its HTTPS port. For each connection it reads the server name
  from the start of the TLS handshake, before answering: the name of a TLS
  endpoint goes to your service as it is, and the node never decrypts it nor
  holds a certificate for it; any other name is served as HTTPS, exactly as
  before. A node with no TLS endpoint on it doesn't read the handshake at all.
  Create one in the console, or with `calabi sni <local-port> --domain <name>`;
  the documentation has a page on TLS endpoints, including how your service
  gets its certificate (TLS-ALPN-01 works through the endpoint). The separate
  `sni_port` listener stays, off by default.
- **Changed** — **A name is an HTTPS endpoint or a TLS endpoint on a node, not
  both.** Port 443 serves both kinds, so a second endpoint with the same name
  is refused, whichever kind came first.
- **Fixed** — **A TLS endpoint on a node that could not serve it showed as
  online.** Registering an `sni` endpoint on a node with no way in for it —
  before this release, every node without `sni_port` — succeeded, and the
  client showed it online while nothing could reach it. The node now refuses
  it and says where TLS endpoints are served.
- **Fixed** — **The command line called a domain problem an access-protection
  rule.** `calabi http 8080 --domain <name>` with a domain that was not
  registered or not verified printed "this organization requires every tunnel
  to have access protection" in front of the real reason. It now prints the
  reason alone, and an organization's protection rule prints its own sentence
  once.
- **Fixed** — **An IP rule could close a TLS connection without an ordinary
  node log explaining why.** Refusals now appear at INFO level with the
  endpoint's domain and ID, the source IP and `outcome=denied_ip`, including
  on self-hosted nodes that do not report access records to calabi.net. The
  rule is still enforced before a connection reaches the client. TLS
  passthrough cannot return an HTTP error page without terminating TLS.

### Local console

- **Added** — **TLS in the new-endpoint wizard.** It can be chosen when this
  device is connected through your own node, the node is up to date, and it
  serves a verified domain; otherwise the option says which of these is
  missing. Connected to your own server, it can be chosen when the node's
  HTTPS port is on. Lists and details call the type TLS.
- **Changed** — **Access control offers only what an endpoint's type can use.**
  TCP, UDP and TLS endpoints pass bytes through, not HTTP requests, so the
  node never applied Basic auth, OAuth sign-in or header rewrite on them; the
  access-control panel no longer offers these there. An endpoint that already
  has them shows which, and saving keeps them as they are.
- **Changed** — **Settings your plan no longer includes are listed.** When a
  plan that included a rate limit, header rewrite or OAuth sign-in ends, an
  endpoint that has one keeps it, and the node keeps applying it. The
  access-control panel used to hide it; it now lists it, read-only, with a
  button to remove it. Errors from saving are shown in the dashboard's language.
- **Fixed** — **Connected to your own server, saving access control removed the
  OAuth client secret.** On an endpoint with its own OAuth sign-in, saving any
  access-control change — an IP rule, for example — dropped the client secret,
  and the sign-in stopped working. The endpoint list also returned the secret
  in plain text. The secret is now kept unless you enter a new one, and lists
  say only that one is set. A configuration export still includes it, so an
  import restores a working sign-in.

### On calabi.net

- **Added** — **TLS endpoints in the web console**, on any plan. They need a
  self-hosted node that is up to date and a verified domain it serves; the
  console says which is missing, and the server refuses the same cases.
- **Changed** — **TCP, UDP and TLS endpoints take only IP restrictions and rate
  limiting.** The node never applied Basic auth, OAuth sign-in or header
  rewrite on them. The security panel no longer offers these on such
  endpoints, and the server refuses new ones from any client. Ones already
  stored stay as they are and can be removed.
- **Changed** — **Organization login policies need a plan with OAuth sign-in.**
  Saving a login policy, or pointing an endpoint at one, now needs the same
  plan as setting up sign-in on the endpoint itself; before, neither was
  checked. Policies, and endpoints that already point at one, keep working and
  can still be listed and removed.
- **Fixed** — **An endpoint could hold a domain that was not its
  organization's.** Endpoints created from the command line as `sni`, endpoints
  claimed under a different domain, and TCP or UDP endpoints given a domain
  skipped the check that the domain is the organization's own and verified.
  As a domain belongs to one endpoint at a time, such an endpoint kept the
  domain's owner from using it. Every way a domain reaches an endpoint now
  checks it.
- **Fixed** — **After a plan ended, some endpoints could not be saved.** An
  endpoint with a rate limit, header rewrite or OAuth sign-in that the new plan
  doesn't include keeps it, and the node keeps applying it — but every save of
  that endpoint, even of an IP rule, was refused for a setting the console no
  longer showed. Saving now keeps such settings unchanged, the security panel
  lists them and can remove them, and changing them still needs a plan that
  includes them. Errors from saving are shown in the console's language.

## 2.2.1 — 2026-10-15

**Nothing to configure, and no order to update in.** No config file changed,
and neither did anything the client, the edge and the coordinator say to each
other. The changes are in the client, the Android app and the coordinator; the
edge is the 2.2.0 code under the new version number.

### Local console

- **Changed** — **Tunnels are called endpoints.** The local console says
  endpoint wherever it said tunnel — the menu, the list, the wizard, the
  messages — in all ten languages, as the web console and the documentation
  already do. Where it said visitor it now says caller, source address or
  request, whichever was meant. The pages moved with the name: `#/tunnels` is
  `#/endpoints` and `#/tunnels/new` is `#/endpoints/new`; the old addresses,
  with whatever follows them, still lead to the new ones, so a bookmark keeps
  working. The command line and what it prints, the configuration keys and
  the daemon's own API keep their names: nothing that reads or scripts the
  client needs editing.
- **Changed** — **An endpoint's address is labelled External.** The tag in
  front of an address in the endpoint list, and the address row at the end of
  the wizard, said Public. They say External now, the name the web console
  uses.
- **Fixed** — **The Overview page was taller than the window.** Once its
  figures had loaded, the page came out 68–90 px taller than the space it had:
  a scrollbar appeared and the live throughput chart sat below the edge of the
  window — every time in the desktop app, whose window has a fixed size. The
  charts now take the space they are given, and the page fits.
- **Fixed** — **Connected to your own server, the Overview page had three
  more faults.**
  - The relay share of today's and this month's traffic always read 0 B, and
    the 7-day chart showed no relay bars, however much the device relayed.
    Both now come from the device's own mesh metering, as the endpoint share
    already did.
  - The 7-day chart ran backwards, with today on the left, and on a machine
    west of Greenwich every date under it was a day early.
  - With a coordinator connected, the page did not fit in the desktop app. The
    card with the coordinator's mesh usage now takes the place of the 7-day
    chart in the bottom row, and draws its own last 7 days as a full chart.
- **Fixed** — **The German sign-in page.** The text of the button for
  connecting to a self-hosted server ran past the edges of the button. It is
  shorter now.

### Mesh

- **Fixed** — **On Windows, a relay close by could stay marked as refusing
  the device.** A relay that refused a device and later admitted it is struck
  off the refused list once it answers a keepalive. Windows clocks can move in
  steps as coarse as 15.6 ms, and a relay on the same machine or the same LAN
  answers within one step, so the round trip measured exactly 0 — which the
  client read as no answer yet. The refusal stayed on the list: if the link
  dropped afterwards, redialling the home relay could wait out the rest of a
  backoff of up to five minutes, and the relay's round-trip time came and went
  in the status. An answer now counts however short the round trip.

### Mobile

- **Changed** — **The Android app says endpoints too.** The tab, the list, its
  empty and scope notes and the usage figures say Endpoints where they said
  Tunnels, in English and in Chinese.

### Your server

- **Fixed** — **On a coordinator that stores to SQLite, a device's report of
  its endpoints could fail.** The coordinator replaces a device's endpoint list
  in a transaction that reads first and writes second. If another write was
  under way when it came to write, SQLite refused at once instead of waiting
  — the busy timeout does not cover that step — and the report failed until
  the client sent it again a minute later. Transactions now take the write
  lock when they begin, and wait for it under the busy timeout. Nothing to
  migrate: the change is in how the coordinator opens its database file, and
  it takes effect when the coordinator restarts. A coordinator on PostgreSQL
  was not affected.

## 2.2.0 — 2026-10-09

**Nothing to configure, and no order to update in.** No config file changed,
and neither did anything the client, the edge and the coordinator say to each
other. The changes are in the client and the coordinator; the edge is the 2.1.0
code under the new version number.

### Mesh

- **Fixed** — **A device kept sending its internet traffic to an exit device
  that was no longer one.** When the exit device a device had chosen stopped
  offering to be one, or lost its approval, the device that chose it kept its
  internet traffic routed into the mesh with no peer left to take it. It had no
  internet access until someone deselected the exit device on it. The client
  now routes directly for as long as the chosen device offers no IPv4 default
  route, logs `the chosen exit device is not offering the IPv4 default route`
  once, and goes back to using it when the offer returns — no restart, and
  nothing to choose again. A device that offers only `::/0` counts as not
  offering, because sending everything through an exit device covers IPv4
  only. Update the devices that use an exit device; one still on 2.1.0 or
  earlier behaves as before.
- **Fixed** — **A device's home relay moved back and forth between two
  relays.** A device measures each relay with a small UDP round trip and makes
  the fastest one its home, which is where other devices send to reach it when
  relayed. The figure was a single round trip, and one lost packet adds a
  300 ms retry to it — enough to make the home look slower than a relay that
  is really further away. The device moved, then moved back at the next
  measurement five minutes later; each move changes its entry in every peer's
  map and reconnects it to a relay. A relay's figure is now the best of three
  round trips, and a home that stays silent for a whole round is asked once
  more a few seconds later before the device leaves it.

### Local console

- **Added** — **The page where a device publishes subnets says whether each
  one is in effect.** Under Mesh → Routing, a subnet you had saved looked the
  same whether or not other devices could reach it yet, so one still waiting
  for approval read as done. Each subnet, and the offer to act as an exit
  device, now shows its state — Published, Pending approval, Not saved or Not
  connected — and a stand-in address is shown as assigned only once the route
  is approved. While something is pending, a notice says how many subnets
  other devices cannot reach yet and who approves them. The daemon's log says
  the same: `advertised routes are not published yet` with the routes, then
  `all advertised routes are published`. Your own coordinator approves routes
  by itself, so there a saved subnet goes straight to Published.
- **Changed** — **The Mesh page says which relay is which.** It showed two
  different things under the one word "Relay": the relay other devices send to
  when they reach this device, and the relay this device sends to when it
  reaches a peer — which is that peer's choice, and often a different machine.
  The first is now "This device's home relay", with its region, its address
  and the round trip to it. A relayed peer's tooltip names the second as the
  peer's home relay. On calabi.net each also says whether it is one of
  Calabi's relays or one of your own.

### Windows installer

- **Fixed** — **The desktop installer could finish without registering the
  service, and report success.** The app then opened on a console that could
  not find its daemon, and installing again — any version — ended the same
  way. The installer registers the service by running `calabi daemon install
  --system` as the person installing, and that command refuses when the
  command-line client of that Windows account is in standalone mode: typed in
  a shell, it would register a service that signs in to calabi.net, which is
  not what someone in standalone mode is asking for. The installer ignored the
  refusal. An upgrade never met it, because the service was already there; a
  first install, or one after an uninstall, did. The installer now says which
  service it wants (`--platform`, below) and no longer goes by the exit code:
  it looks for the registered service, and if there is none, or it will not
  start, it stops with the daemon's own message, exits 3 or 4, and leaves the
  reason in `service-install-error.log` in the install directory — where a
  silent install (`/S`) can find it.
- **Added** — **`calabi daemon install --platform`.** From a client in
  standalone mode it registers the platform service, for that one install: the
  saved mode stays as it is, and nothing is written into the service's
  environment. The refusal you get without it now lists it among the ways out.

### Your server

- **Fixed** — **A coordinator run from a policy file left every port open.**
  For a meshnet on `CALABI_COORD_POLICY_FILE` with no ACL saved through the
  admin API, the file decided which devices appeared in each other's maps, but
  the packet filter sent to each device was compiled from saved ACLs alone —
  and with none saved, that came out as "anything, from anywhere". So two
  devices a rule connected on one port could reach each other on every port.
  Devices the file kept apart stayed apart. The filter is now compiled from
  the file, and the admin API's access check and save preview, which started
  from the same wrong baseline, read it too. Update the coordinator: devices
  get the corrected filter with their next map and need no update themselves.
  A meshnet whose ACL was saved through the admin API was not affected.

### On calabi.net

- **Fixed** — **Clicking an approved route in the console's device list
  revoked it.** Under Mesh → Devices, an approved subnet was a tag that took
  the approval back when clicked — no question asked, and nothing to say what
  had just happened — and other devices lost the subnet at once. An approved
  route now opens a menu, to copy the address or to revoke, and revoking asks
  first and says what it costs: devices lose access immediately, and a
  stand-in address goes back to the pool, so approving again may give a
  different one. A route waiting for approval is still approved with one
  click, and every change is confirmed on screen. Exit devices and services
  waiting to be confirmed work the same way.
- **Changed** — **Switching a device between Calabi's nodes and your own moves
  its home relay right away.** The Platform / Self-hosted switch at the top of
  the local console also decides which relays the device prefers as its home.
  That part followed up to half a minute later, by stopping the mesh session
  and joining again, which interrupted every mesh connection for a moment. The
  home relay is now picked again in place once the endpoints have reconnected,
  and the mesh session stays up. The confirmation shown before switching says
  the home relay moves too.

## 2.1.0 — 2026-09-29

**Devices reach relays over TLS.** There is nothing to configure, and nothing
stops working while you upgrade: a relay switches to TLS only once the
coordinator, the relay's edge and the device all run 2.1.0, and until then it
works in plaintext as before. Update the coordinator first, then your edges,
then devices, and leave the new `mesh.require_tls` off until every device has
been updated.

### Mesh

- **Changed** — **Devices reach relays over TLS.** A relay speaks TLS and the
  older plaintext protocol on the same port (3340). A device whose relay map
  marks a relay as TLS uses TLS only, and checks its certificate the way it
  checks that node's edge: your coordinator's fingerprint for it, or public
  roots with `CALABI_COORD_EDGE_TRUST=system`. A relay presents its node's own
  certificate (`tunnel.control_cert_pem`, or the self-signed one in
  `state.dir`), so there is nothing new to set up; a `role: mesh` node may now
  name one with `tunnel.control_cert_pem` too. Your coordinator reads each
  relay's certificate on 3340 once a minute, as it does the edge's, and marks a
  relay as TLS only after completing a TLS handshake with it. A device that
  fails the check does not fall back to plaintext. The new setting
  `mesh.require_tls` (`CALABI_EDGE_RELAY_REQUIRE_TLS`, off by default) refuses
  plaintext. Clients older than 2.1.0 speak only plaintext, so leave it off
  until every client is updated.
- **Fixed** — **A subnet router started with `calabi mesh up` published its
  subnets under their real addresses.** Since 1.8.0 a subnet router asks for a
  stand-in prefix on every route it publishes, but the foreground command still
  asked only for the routes named in `--alias-routes` — a flag its own help
  calls ignored, and empty unless given. So `calabi mesh up --advertise-routes`
  asked for none, and a peer whose own LAN uses the same range could not reach
  the subnet. It now asks the way the daemon does: once such a router is
  upgraded, peers reach its subnets at a stand-in address in `100.96.0.0/11`
  rather than the real one. Routers run by the daemon, including installed
  services, were not affected. `--alias-routes` is still accepted, so existing
  scripts keep running, and is now actually ignored: a value it cannot parse no
  longer stops the command.
- **Fixed** — **`stun_port: 0` did not turn a relay's STUN responder off**, and
  neither did `CALABI_EDGE_RELAY_STUN_PORT=0`. The settings table says 0 turns
  it off, but the edge read 0 as "use the default" and kept answering STUN on
  3478. Now 0 turns the responder off, and leaving the setting out still means
  3478. So if one of your relays says `stun_port: 0`, its STUN stops when you
  upgrade that edge: devices can no longer measure the relay, and do not pick
  it over one they can. To keep STUN, delete the line. A coordinator of your
  own lists a relay's STUN port from its own settings, so for a relay with STUN
  off leave `CALABI_COORD_DERP_STUN_PORT` (or `stun_port` in the map file)
  unset too.

### Your server

- **Fixed** — **A pinned fingerprint could be matched by any certificate the
  server sent**, not only its own: a server in the path could present its own
  certificate followed by the real one. The client now accepts a pin on the
  server's certificate, or on a CA that certificate verifiably chains to. This
  is the check behind `CALABI_EDGE_PIN`, the fingerprint in an invite link, and
  now a relay's certificate. Update devices to get it.
- **Fixed** — **An edge whose listener or background task stopped on its own
  exited quietly**, with status 0 and no log line, so it looked like a clean
  stop. It now logs `task exited before shutdown` with the task's name and exits
  with status 1, so the log says why and a restart policy that acts only on
  failure restarts it. Stopping the edge with a signal still exits 0.

### Updates

- **Fixed** — **`calabi update` on a device signed in to your own server said
  it was a dev build, or that updates were disabled.** Neither was true, and no
  setting turns updates on there: a device connected to a self-hosted server
  does not update itself, so your deployment never contacts
  download.calabi.net. It now says that, and that whoever runs the server
  distributes the client — the coordinator, the edges and the devices run the
  same version.

### On calabi.net

- **Changed** — **Relays on calabi.net are reached over TLS**, including the
  one a self-hosted node runs. Devices check them against the calabi.net CA and
  their host name. A self-hosted node checks the certificate it serves on 3340
  the same way and reports the result, and only a relay that passes is marked
  as TLS. A node whose certificate was issued without its public address keeps
  plaintext until the certificate is re-issued; the node's log and its details
  in the console say so.
- **Changed** — **A self-hosted node's relay admits only your organization's
  devices.** Each device proves a grant signed by calabi.net, as it already
  does on Calabi's relays; a device of another organization, or one presenting
  no grant, is turned away. The node learns the key from calabi.net when it
  registers its relay, so `coord_pubkey` and `require_auth` need not be set,
  and `require_auth: false` no longer turns it off on a node connected to
  calabi.net. Until calabi.net first answers, a relay with no key kept in
  `state.dir` does not listen. Devices need no update: every client with the
  mesh already answers the relay's check.
- **Fixed** — **A node's own relay with STUN off would have been listed with
  STUN port 3478.** calabi.net filled in 3478 for a relay that registered itself
  with none, so its devices would have measured a port nothing answers on. It
  is now listed without a STUN port. Until the `stun_port: 0` fix above, no
  relay could get into that state.
- **Fixed** — **A self-hosted node that could not register with calabi.net
  said so only in debug logs**, so a relay that never showed up in your mesh
  looked healthy. The first failure is now a warning that says what it breaks,
  a reminder follows every 10 minutes while it lasts, and the recovery is
  logged.
- **Fixed** — **The console's setup for a self-hosted node wrote the config
  layout from before 2.0.0**, and left `state.dir` out of a relay-only node's
  config. It now writes the current layout, and every node gets a `state.dir`,
  where a relay keeps calabi.net's key and its certificate across restarts.

## 2.0.0 — 2026-09-23

**The edge's config file changed.** A server that has been running since 1.14.0
will not start on the new edge until its config catches up, so take this part
before you pull.

**If you run the server bundle** (`deploy/server`), take the new
`docker-compose.yml` along with the new image. That file writes the edge's
config, and the version of it shipped before this release is one the new edge
refuses: it had no `public:` block, which is now required of a node that serves
endpoints. Your `.env` needs nothing new — the value comes from
`CALABI_PUBLIC_HOST`, which you already set.

**If you wrote your own edge config**, two things can stop it: `public.host` is
now required on a node that serves endpoints, and a handful of settings that had
quietly done nothing for some time are now refused instead of ignored. Both are
spelled out under "Your server" below, and the edge names the exact line on
startup rather than coming up half-working.

Everything that merely moved still loads from where it was, so the rest of your
file is fine as it stands. A machine that only relays mesh traffic does not need
`public.host` at all. The client's own config file is renamed in this release
too, but it migrates itself and needs nothing from you — also below.

### Updates

- **Fixed** — **A client in a container was told to reinstall itself as a system
  service.** Running the `calabinet/calabi` image, the local console and
  `calabi update` said the daemon was not a privileged system service and to
  reinstall it with `calabi daemon install --system` — a command the same binary
  refuses inside a container, because a container supervises its own process and
  has no OS service to install. A container is now recognised before anything
  else is decided, and gets the answer that works: pull the new image and
  recreate the container. It still checks, so the console still says a newer
  version exists. A container running as root was also a case where the daemon
  believed it could install: it downloaded and verified an installer on every
  cycle and only then found there was no service manager to restart. It no
  longer starts.

### Local console

- **Fixed** — **The console gave a container four more pieces of advice it
  could not follow.** Settings listed `calabi daemon install / start / status /
  stop / uninstall` with copy buttons — every one of which this binary refuses
  in a container — and the pinned-identity notes said to reinstall or uninstall
  the service to change the key or take the machine offline. The daemon now
  tells the console it runs in a container, and those four places say what
  works there instead: recreate the container with a different
  `CALABI_API_KEY`, stop or remove it, manage it with your container runtime.
  The same correction reaches the log a container operator actually reads: a
  rejected API key no longer answers with `calabi daemon install --api-key`.
  Clients installed on a machine are unchanged, wording included.

### On calabi.net

- **Fixed** — **A payment that settled slowly could leave your order
  unpaid.** Paying in USD goes through Paddle, and its local payment methods
  (WeChat Pay, Alipay and similar) confirm the money some minutes after you are
  finished — long enough, occasionally, to miss the 30-minute window an order
  stayed open for. The order was marked expired, the payment then arrived with
  nothing left to apply it to, and the money had been taken. USD orders now stay
  open for two hours, and a payment that still arrives after that completes the
  order instead of being dropped. Orders you canceled yourself are not affected:
  a payment on one is reported for a human to look at, never turned into a
  subscription behind you.

- **Fixed** — **A payment link sent by Paddle said it was invalid.** The payment
  page read the transaction id from `?txn=`, but links Paddle generates itself —
  the one behind "copy payment link", and the reminder it emails about an
  unfinished payment — carry it as `?_ptxn=`. Every one of those landed on
  "this payment link is invalid or has expired" with the id sitting in the
  address bar under a different name. Both spellings work now. Opening such a
  link fills the page in; it does not start a checkout on its own, so the
  agreements still have to be ticked.

### Your server

- **Changed** — **The edge config is grouped by service, and the node has one
  address.** Two things were wrong with the old file at once.

  Nothing in it said which half of the program would read a given setting:
  `control:`, `http:`, `relay:` and the rest all sat at the top level, so a
  relay-only config looked exactly like an edge's. And four of those blocks
  named an *address* — `control: { addr: ":7443" }` — whose host half was always
  empty, because every one of those listeners has to be reachable from outside
  the machine. They named ports while looking like addresses, sitting among the
  settings that really are addresses. The port was then written twice: once on
  the listener, once inside `public.addr`, with nothing comparing them — move
  the listener, forget the other line, and every client goes on dialing a port
  nothing is listening on.

  The layout now follows the two services. `tunnel:` holds what only endpoints
  read, `mesh:` (formerly `relay:`) what only the mesh relay reads, and the top
  level what both use. Where this node can be reached is one setting, and each
  service names only the port it wants:

  ```yaml
  node_label: my-server
  role: both
  mode: standalone
  coord_pubkey_file: ./coord.pub
  state: { dir: ./state }

  public:
    host: server.example.com

  tunnel:
    base_domain: endpoints.example.com
    control_port: 7443
    http_port: 80
    https_port: 443

  mesh:
    derp_port: 3340
    stun_port: 3478
  ```

  A node running `role: mesh` can now delete its whole `tunnel:` block, and one
  running `role: tunnel` its whole `mesh:` block.

  `public.host` is **required** on a node that serves endpoints. It is what
  clients dial and the name its certificate is issued for. It used to be
  optional, falling back to the listener's bind address — a usable dial string
  only on the one machine that is also the client. A node that only relays mesh
  traffic still does not need it; it is named in your coordinator's relay map.
  From the environment: `CALABI_EDGE_PUBLIC_HOST`.

  **Apart from that line, an existing file keeps working.** Every setting that
  moved still loads from where it was: `control: { addr: ":7443" }` as
  `tunnel.control_port: 7443`, `https: { self_signed: true }` as
  `tunnel.https_self_signed: true`, `relay:` as `mesh:`, and `public.addr` as
  `public.host` — the last provided the port written into it matches the
  listener's. A file that spells one setting both ways, or whose two ports
  disagree, is refused rather than guessed at, naming the one to keep.

  One thing this shape cannot express: an external port different from the one
  bound. If you reach your edge through a mapping like that, bind the external
  port directly. A bind address that names a host — `control.addr:
  "10.0.0.5:7443"` — is refused rather than quietly widened to every interface.

  **Some settings are now refused rather than ignored.** They had not done
  anything for some time, and a file that still carries one describes a node
  that does not exist. The `identity:`, `quota:`, `config_svc:` and `nats:`
  blocks and `tunnel.addr` / `cert.addr` went when the edge stopped reaching the
  control plane directly. `presence.interval_seconds` and `cert.refresh_seconds`
  go now: both had a working default, and in the whole history of this
  repository no deployed config ever set either one. `edge_class` and `org_id`
  go for a different reason — which paying plans are routed to a node, and which
  organization it belongs to, are not decisions a node should be making from a
  file on its own disk. On calabi.net both come from the certificate that node
  authenticates with, and a server you run yourself never used either. Delete
  them from your file.

  Refusing rather than ignoring is the point. Removing the settings alone would
  have been enough to stop them working — a key the edge does not know is
  skipped — and that is the outcome worth avoiding: you would set a cadence, get
  the default, and never be told.

  One more rename, for anyone running several edges in one region: the edge
  config's `mesh:` block used to mean **edge-to-edge forwarding of endpoint
  traffic**, which has nothing to do with the mesh. It is now
  `tunnel.peer_forward:`. This is the one old spelling that is *not* migrated
  silently — `mesh:` means the relay now, and quietly reading a peer-forward
  block as relay settings would take a node out of its region's forwarding pool
  without saying so. A file that still has it is refused, and the error says
  what to rename it to.

- **Changed** — **A replaced control certificate is picked up without a
  restart.** The edge read `control_cert_pem` / `control_key_pem` once at start.
  Renewing those files, or swapping a self-signed certificate for a real one,
  changed nothing until the next restart — the edge went on presenting the copy
  it had read, and kept presenting it after it expired. It now re-reads them
  when they change. A rotation caught half-done (the certificate written, the
  key not yet) keeps serving the pair that still works and tries again on the
  next connection, rather than turning a moment into a refused device.

- **Changed** — **The daemon's config file is now `calabi.yaml`, and the
  coordinator moved to a `server:` block.** The file stopped being about
  endpoints a while ago: a machine that only joins your server has a complete,
  working config in which `tunnels:` is empty. And the coordinator — which
  server the device belongs to, and how it proves itself there — was nested
  under `mesh:`, which read as though a device that never turns the mesh on
  did not need it. It does: `calabi http 8080` reaches its edge by asking that
  same coordinator. So `coord`, `trust`, `pins`, `ca_file`, `auth_key` and
  `name` now sit in a top-level `server:` block, and `mesh:` keeps only the
  overlay's own settings.

  ```yaml
  server:
    coord: server.example.com:7012
    trust: pin
    pins: ["sha256:…"]
    auth_key: ck_…
  mesh:
    enabled: true          # optional — endpoints work without it
  tunnels: []
  ```

  **You do not have to do anything.** A file in the old shape still loads, and
  is rewritten into the new one the next time anything saves it. The file the
  console manages in your data directory is renamed from `tunnels.yaml` to
  `calabi.yaml` the first time this version runs; if that rename cannot be
  performed, it keeps using the old name. A file you pass with `--config` or
  `CALABI_DAEMON_CONFIG` is yours and is never renamed — call it whatever you
  like.

  One thing to know if you go back: an older client looks for `tunnels.yaml`
  and does not understand `server:`, so after downgrading it will believe the
  machine has not joined. Renaming the file back restores it; nothing is lost.

- **Changed** — **The edge's two roles are now called `tunnel` and `mesh`.**
  `role: edge` said nothing useful inside a program called `calabi-edge`, and
  since the relay merged into that program the setting has not been asking
  which binary you are running — it asks which of the two services this machine
  provides. Those services are called tunnels and mesh everywhere else, so the
  roles are now `tunnel`, `mesh` and `both`.

  **Nothing to change.** `edge` and `relay` are still accepted and will stay
  accepted — including `CALABI_EDGE_ROLE=relay`, which is the line this guide
  has always given for running a relay on its own. An existing machine keeps
  working across the upgrade untouched.

## 1.14.0 — 2026-09-21

**Your phone can refuse to be reached**, and a server you run yourself can be
watched. Most of this release is fixes; the two additions are in **Mobile** and
**Your server** below.

**What is in this repository and what is not.** Calabi is also a hosted service,
and one release covers both. **Mesh**, **Your server** and **Mobile** are
changes in what this release ships, built from this tree. The last section,
**On calabi.net**, is the hosted control plane: its code is not in this
repository, and a self-hosted deployment does not get it. This time that section
is the larger one — bandwidth limits and endpoint approval are decisions a control
plane makes, and a coordinator with no control plane behind it makes none of
them.

### Mesh

- **Fixed** — **Switching organization kept the exit device of the one left.**
  The phone and the desktop went on showing it, and looked for a device of that
  name in the new organization; one there that offered an exit would have
  carried all the traffic. Switching to another organization or signing out now
  clears the exit device, and so does leaving a self-hosted server on the phone.
  Switching to the organization you are already in keeps it.

### Your server

- **Added** — **Monitoring.** `deploy/server/monitoring` runs Prometheus beside
  the coordinator and the edge, scraping both over loopback, with three alerts:
  either program stopped answering, the edge has been failing or shedding
  visitor traffic for ten minutes, the coordinator has been failing device RPCs
  for ten minutes. It reaches nothing of ours. The alerts come with unit tests
  and instructions to run them, because a rule naming a metric nothing emits
  parses perfectly, loads without a warning, and then never fires — which looks
  exactly like a healthy server. The README says which failures the alerts
  deliberately ignore, and how to add your endpoints' upstreams if you run those
  too.

### Mobile

The app signs in to calabi.net, or joins a self-hosted server directly.

- **Added** — **Block incoming connections**, under Settings → This device —
  the same switch the desktop has had since 1.10.0. Nobody on the mesh can open
  a connection to the phone, whatever the access rules allow; connections the
  phone starts still work. It is the one access-control decision that belongs to
  the person holding the device rather than to an administrator. While it is on,
  the Mesh tab says so — a phone refusing everything otherwise looks exactly
  like a healthy one.
- **Changed** — **Device rows no longer list the services on each device.** A
  service could only be opened in a browser or copied, and most of what runs on
  a mesh is neither — SSH, a database, a file share. Tapping the browser one
  while the mesh was off sent you to an address that could not answer.
- **Fixed** — **A server the phone cannot reach now says so.** It used to print
  the network stack's own error, in English, on three tabs at once. It is one
  sentence now, in one place, with the other screens saying only that they have
  nothing to show.
- **Fixed** — The exit-device list said *no device on this server offers to be
  an exit device* after failing to reach that server, and the usage figures
  showed an empty card for the same reason. Both now say the list could not be
  read.
- **Fixed** — *Forgot password* on the sign-in page opened the page the reset
  email links to, which said the link was invalid or expired. It now opens the
  form that sends the email. calabi.net already forwards the old link there, so
  earlier versions of the app work too.

### On calabi.net

The hosted control plane. **None of this is in this repository**, and a
self-hosted deployment does not get it. The code for the first two entries is
here, but what switches them on is not: an edge and a coordinator with no
control plane behind them apply no limits at all.

- **Added** — **Bandwidth is limited in two tiers.** Each endpoint has its own
  allowance, and everything an organization runs shares a second one above it.
  Before, the allowance sat on a client connection, so an organization got a
  multiple of it by opening several.
- **Added** — **Relayed mesh traffic is limited the same way**, per device and
  per organization. The client slows itself down to the rate it is given, and
  the relay enforces it if the client does not — a relay cannot slow traffic
  down gently, it can only drop, and inside WireGuard a dropped packet costs a
  round trip.
- **Added** — **Endpoints created by members can require an administrator's
  approval**, under Endpoints → Settings. Off by default, and turning it on does
  not touch endpoints that already exist. An endpoint waiting for approval is created
  but not served; the daemon and the CLI say which it is instead of reporting a
  failure. Turning the setting back off releases everything queued.
- **Changed** — **The website and the console follow your system's light or dark
  appearance**, and keep the same choice across both. The sign-in and sign-up
  pages have a dark appearance too, so signing in no longer changes the skin
  under you.

## 1.13.0 — 2026-09-19

**Your own server, as one thing.** `calabi-coord` and `calabi-edge` together are
a self-hosted Calabi server, and the coordinator is every device's identity. A
device joins it once — an invite scanned on the phone, pasted into the console,
or `calabi join` in a terminal — and from then on the coordinator tells it where
the edge is and signs the grant the edge lets it in with. The same device has
endpoints and the mesh, and the mesh can be switched off on it without losing the
endpoints. `deploy/server` runs the coordinator and the edge from one compose file
and one `.env`.

**What is in this repository and what is not.** **Your server**, **Endpoints**,
**Mesh**, **Local console** and **Mobile** below are changes in what this
release ships, built from this tree. The last section, **On calabi.net**, is the
hosted control plane: its code is not in this repository, and a self-hosted
deployment does not get it.

**Things that behave differently for setups that already exist.**

- **A self-hosted edge takes no tokens any more.** It needs `mode: standalone`
  and the coordinator's public key (`coord_pubkey`, or `coord_pubkey_file` where
  the coordinator writes it; `calabi-coord pubkey` prints it), and accepts
  devices by the coordinator's grants, for endpoints and relay alike. A config
  that still lists `accepted_tokens` is refused at start and says why; an empty
  list is ignored, so calabi.net's own edges, whose files carry
  `accepted_tokens: []`, start as before.
- **`tunnels.yaml` no longer names the edge.** `server`, `token`, `token_env`,
  `insecure`, `ca_file`, `trust` and `pins` at the top level are refused in a
  file you wrote, and dropped with a warning from the console's own. Join the
  coordinator — `calabi join`, or a `mesh:` block with a key — and the edge
  comes from it.
- **`calabi http`, `tcp`, `udp` and `sni` in standalone mode** use the device
  this client joined as, and no longer read `CALABI_SERVER`, `CALABI_TOKEN` or
  `CALABI_INSECURE`. A client that has not joined says so.
- **A standalone relay always checks grants**, and needs the coordinator's key.
- **A self-hosted coordinator serves TLS.** One without certificate files used
  to serve plaintext; it now makes a self-signed certificate on its first start
  and keeps it in `./coord-tls` (`CALABI_COORD_TLS_DIR`). Pin its fingerprint on
  the devices (`calabi-coord fingerprint` prints it; invites carry it), or set
  `CALABI_COORD_TLS=off` to stay on plaintext.
- **Removing a key from the coordinator's key file no longer takes its devices
  off.** Devices come back by proving they hold their device key. Disable or
  delete a device to remove it (`calabi-coord device`).
- **A coordinator with a database has no built-in key.** `dev-meshnet-1-key`
  works only on a coordinator with neither a key file nor a database.
- **A connection to your coordinator is never checked against the CA compiled
  into the client**, which is calabi.net's. `ca_file:` is now the only CA
  trusted for it, not one more.

### Your server

- **Added** — **`deploy/server`**: the coordinator and the edge on one machine,
  from one `docker-compose.yml` and one `.env` (the public address, an admin
  token, the endpoint domain). The edge's config is written from the `.env`, the
  coordinator hands the edge its public key over a shared volume and reads the
  edge's certificate itself, and both run with `CALABI_ENV=production`. It runs
  with Docker Compose or `podman compose`.
- **Added** — **The coordinator is released.** Archives for the same seven
  platforms as the client and the edge, `SHA256SUMS.coord`, entries in the build
  manifest, and a docker image, `calabinet/calabi-coord` (amd64, arm64), which
  keeps its certificate, its grant key and — by default — a SQLite database in
  the `/data` volume.
- **Added** — **Grants.** A coordinator without a platform behind it signs a
  grant for each device with a key it creates on first start
  (`./coord-grant.key`, or `CALABI_COORD_RELAY_GRANT_KEY_FILE`).
  `CALABI_COORD_GRANT_PUBKEY_FILE` writes the public half for an edge to read;
  `calabi-coord pubkey` prints it. A grant lasts an hour and devices renew it; a
  disabled or deleted device keeps its endpoints at most until its grant runs out.
- **Added** — **The coordinator names the edge.** `CALABI_COORD_EDGE_ADDR` is
  where devices dial it. Its fingerprint comes from `CALABI_COORD_EDGE_PIN`, or
  the coordinator reads the certificate the edge presents
  (`CALABI_COORD_EDGE_PROBE_ADDR` when it reaches the edge another way) — every
  few seconds until it has one, then every minute — so an edge that replaces its
  certificate is followed by every device without anyone confirming it.
  `CALABI_COORD_EDGE_TRUST=system` is for an edge with a public certificate.
  A device waiting for approval gets no edge.
- **Added** — **Invites.** `calabi-coord invite` prints a `calabi://join` link, a
  QR code, and the same as a `calabi join "…"` command line. By default an
  invite admits one device, for 24 hours; `--uses`, `--reusable`, `--expires`,
  `--no-expiry` and `--tag` change that. `calabi-coord authkey create`, `list`
  and `revoke` manage keys without the link. The coordinator stores only a hash
  of each key.
- **Added** — **`calabi-coord device list | approve | disable | enable |
  delete`**, so managing devices needs no hand-written calls to the admin API.
- **Added** — **The edge keeps its self-signed control certificate** in
  `state.dir` (`control.crt`, `control.key`) when it has no certificate files;
  `calabi-edge -fingerprint` prints the fingerprint. Without a `state.dir` it
  still makes a new certificate at every start, and now warns.
- **Fixed** — **A self-hosted relay crashed a minute after devices used it.** A
  relay with a label and no control plane set up usage reporting with nothing to
  report to, and the first report crashed the process. Relays that report to
  calabi.net (BYOI) were not affected.
- **Fixed** — **A coordinator on SQLite could fail a write with "database is
  locked"** when two writes met; it now waits its turn.
- **Fixed** — **An edge hot-reload could say "applied" and change nothing.**
  Only a fixed list of fields was compared, so a change to any field added
  since — `mode`, `role`, every `relay.*` setting — was logged as applied and
  took effect only at the next restart. A reload that changes anything but
  `base_domain` is now refused, naming the fields, and goes through the same
  steps as start-up.
- **Changed** — (coordinator) Connection records keep the relayed part of each
  hour's bytes; the new columns are added on start. The key file is re-read when
  it changes, every two seconds.

### Endpoints

- **Added** — **`calabi join <invite>`**, the terminal's way onto your server:
  it hands the join to the running daemon, or saves it and starts the daemon.
  `--name`, `--pin`, `--replace`, `--no-start-daemon`.
- **Changed** — **A device signs in to your edge with its coordinator's grant**
  and the proof of its own key, answering a challenge the edge makes for each
  connection. It dials the edge pinned to the fingerprint the coordinator gave,
  and renews the grant on a live session before it runs out.
- **Changed** — `calabi daemon` in standalone mode without `--config` runs the
  console's own `tunnels.yaml` from its data directory instead of exiting with
  "missing --config".
- **Fixed** — **`calabi mesh` commands failed while a `calabi http` ran beside
  the daemon.** A `calabi http`, `tcp`, `udp` or `sni` started while the daemon
  ran recorded its own status page as the daemon's console, and `calabi mesh
  up`, `down` and `status` then went to that page. Only the daemon records its
  console now.
- **Fixed** — `calabi daemon start` looked for the service's console only beside
  the `calabi` binary. It now also looks in the system data directory, where the
  desktop app's service keeps it, and otherwise says that `calabi daemon status`
  will show the address.
- **Fixed** — The status page said the requested port was busy when
  `CALABI_STATUS_ADDR` asked for any port (`…:0`).

### Mesh

- **Added** — **The mesh is a switch, not the sign-in.** Off — in the console,
  or `calabi mesh down` — the device leaves the mesh and keeps its endpoints, and
  stays off across restarts; `calabi mesh up` with no arguments puts it back. A
  daemon reports its endpoints to the coordinator either way.
- **Added** — **A key is only for joining.** A device that has joined comes back
  by proving it holds its device key. A daemon remembers which device it is
  (`mesh-reauth.json` in its data directory), so `auth_key:` can come out of its
  `mesh:` block. A key's expiry and use limit apply to new devices.
- **Added** — **Leaving.** A device that leaves from the phone or the console is
  marked as signed out and needs a new invite to come back. Its record, address
  and seat stay.
- **Added** — **Checking the coordinator's certificate**: `--trust` (`system`,
  `pin`, `ca`, `plaintext`, or `platform` for calabi.net), `--pin` and
  `--ca-file` on `calabi mesh up`, and `trust:`, `pins:`, `ca_file:` in the
  `mesh:` block.
- **Added** — **The relay address is optional.** Without `--relay` a device takes
  its relays from the coordinator's directory.
- **Added** — **Endpoints and traffic on your coordinator.** A daemon that has
  joined reports its endpoints — name, type, addresses, whether each is up, bytes —
  every five minutes and whenever the list changes. The coordinator keeps the
  list and, with a database, endpoint traffic by the hour for 92 days, and gives
  both, with this month's relayed traffic, to the phone and the console.
  calabi.net's coordinator refuses these calls.
- **Fixed** — **A disabled device kept its session.** Every call on a disabled
  device's session is now refused.
- **Fixed** — **Desktop exit devices: relays dialed later went into the mesh.**
  Every relay in the coordinator's directory now keeps the machine's own route,
  including one that appears later.
- **Fixed** — **A device the relay turned away dialed it again every 15
  seconds.** A device deleted on the coordinator, or out of touch with it for
  more than an hour, holds a relay grant that has expired. The relay refused it,
  and the device dialed again on every keepalive sweep for as long as it ran —
  a connection and a warning in the relay's log every 15 seconds. After a
  refusal it now waits longer each time, from 15 seconds up to 5 minutes, and
  keeps asking at that pace. Getting back in touch with the coordinator, waking
  from sleep and a network change each bring an immediate retry. A relay that
  restarts or refuses the connection outright is still retried every 15 seconds.
- **Fixed** — **Right after a device started, reaching another device took about
  five seconds.** The first WireGuard handshake went out before the relay had
  let the device in — before the relay connection was up, or after it was up
  but before the relay had checked the device's grant — and was lost, and
  WireGuard waits five seconds before trying again. Packets now wait, for up to
  three seconds, until the relay admits the device or a direct path is found,
  and go out then. The daemon's log no longer shows `Failed to send handshake
  initiation: use of closed network connection` at start.
- **Changed** — WireGuard's own messages are now part of the daemon's log. They
  used to go to standard output, which a service's log file did not include.

### Local console

- **Added** — **Connect to a self-hosted server**, on the sign-in page and on a
  standalone daemon that has nothing to connect to yet: an invite link, or the
  coordinator's address and a key. The coordinator's certificate is settled
  first — the invite's fingerprint, the system's trusted roots, or a fingerprint
  you compare — and the key is spent last, so a join that stops halfway spends
  nothing. The daemon then starts again in place, on the same port. Signed in to
  calabi.net, it offers to sign out first.
- **Added** — In self-hosted mode: the server in the account menu; a
  *Self-hosted server* card in Settings with the coordinator, the edge this
  device's endpoints run on, and the mesh switch; *Endpoints on this network* and
  *Network traffic this month*; banners when the machine is not connected yet,
  when the coordinator's certificate changed (both fingerprints, and a button
  that trusts only the one presented now), when the device waits for approval,
  needs a new invite, or is disabled. *Disconnect and forget this server* tells
  the coordinator, deletes the console's `tunnels.yaml` — endpoints included,
  counted in the confirmation — and goes back to the calabi.net sign-in page.
- **Added** — A standalone daemon's console saves what the device advertises,
  its routing settings and its declared services into the config.
- **Fixed** — **Not signed in and unable to reach calabi.net, the console showed
  "cannot reach the server" instead of the sign-in page.** A daemon holding no
  credentials now answers "not signed in" itself.

### Mobile

- **Added** — **Join your own server**: *Connect to a self-hosted server* on the
  sign-in page. Scan an invite's QR code, open its `calabi://join` link (a phone
  signed in to calabi.net asks first), or type the address and key. A
  certificate that is neither in the invite nor trusted by the system is shown
  for you to compare with `calabi-coord fingerprint`.
- **Added** — Joined to your own server, the phone shows its devices, the
  endpoints of the desktop daemons, and this month's traffic, also while it is not
  connected. Settings shows the server where the organization was; *Leave this
  server* leaves it. When the server presents another certificate, the phone
  shows both fingerprints and keeps trying with the old one until you trust the
  new one.
- **Added** — **Quick Settings tile.** Settings has a *Quick Settings tile* row:
  on Android 13 and later one system dialog adds it; before that the app shows
  the steps, with separate ones for Huawei and Honor.
- **Changed** — The *Devices* tab is now *Mesh*, beside *Endpoints*.

### On calabi.net

The hosted control plane. **None of this is in this repository**, and a
self-hosted deployment does not get it.

- **Changed** — **Devices come back by proof.** A device reconnecting to the
  mesh proves it holds its device key instead of presenting its sign-in again.
  At that moment the control plane checks that the account is still active and
  a member of the organization, or that the API key is not revoked or expired,
  and refuses it otherwise. Needs a client from this release; older clients
  present their sign-in on every reconnect, as before.
- **Fixed** — In Mesh → Services → Add service, the local address can only be
  this machine (`127.0.0.1` or `localhost`), as the coordinator already
  required. The form said to enter another machine on the LAN, then showed the
  coordinator's error; it now says what is allowed and checks it before sending.
  A device reaches other machines on its LAN through a subnet route.

## 1.12.0 — 2026-09-18

**The first Android app**, and staged rollouts for the automatic update. Client
and edge move together, as always; the edge has no changes of its own.

**What is in this repository and what is not.** Calabi is also a hosted service,
and one release covers both. **Updates**, **Mesh**, **Local console** and
**Mobile** below are changes in what this release ships, built from this tree.
The last section, **On calabi.net**, is the hosted control plane: its code is not
in this repository, and a self-hosted deployment does not get it.

**Two things behave differently for setups that already exist.**

- **A platform daemon now reports how each of its self-updates went** — from and
  to which version, which step failed, the error — to the control plane it is
  signed in to, over the connection it already registers the device on. A
  standalone daemon has no update agent and reports nothing.
- **On calabi.net, a newly advertised subnet route waits for an administrator.**
  Routes that are already working keep working. An organization that wants
  routes to take effect on their own turns off *Routes need approval* under
  Mesh → Settings. A self-hosted coordinator is unchanged: it has no console to
  approve in, so it still approves every route itself, exit routes included.

### Updates

- **Added** — **Staged rollouts.** A release can reach machines over a number of
  hours instead of all at once. Each machine works out from its own install ID
  whether its turn has come, and the local console says so — *being rolled out
  in stages; this machine's turn has not come yet* — with the time its turn is
  expected. *Update now* is not held back, and neither is a machine below the
  minimum supported version. Clients 1.11.x and older do not know about stages
  and install 1.12.0 as soon as they see it.
- **Added** — **Update results** (see above). The daemon records that an update
  started before it launches the installer, so an install that takes the service
  down and never brings it back still shows up — as started, with no result. The
  next process to start reports whether it is the new version. Results that
  cannot be sent yet wait in a local queue of at most 50.
- **Fixed** — **macOS: an automatic update could stop at "Updating" for good.**
  The package let the installer put `Calabi.app` wherever it found another copy
  with the same bundle ID, and on a machine with a second copy the install
  stopped before the service was restarted. The package now always installs to
  `/Applications`. The daemon also waits for the installer it started: if the
  installer exits and the daemon is still the old one, the console reports the
  failure with the installer's last line of output, and a second installer is
  never started while one is running.

### Mesh

- **Fixed** — **Exit devices did not work.** Two route checks each read the
  default route as a claim on the mesh's own address range: from 1.8.0 the
  coordinator dropped a device's `0.0.0.0/0` advertisement when it registered,
  and from 1.9.0 the client dropped the chosen exit device's default route
  before it reached WireGuard. Both now treat `0.0.0.0/0` and `::/0` on their
  own; every other route overlapping the mesh range is still refused. On
  calabi.net the coordinator side is already fixed — a device that already had
  exit-device mode on needs it turned off and on once to advertise again. A
  self-hosted coordinator needs this release.
- **Fixed** — **Linux subnet routers piled up NAT rules across restarts.** A
  router that crashed or was killed, rather than stopped, added its masquerade
  rule again on the next start; one machine had forty identical copies. Rules
  now carry a comment naming the device, and each start removes the ones it left
  behind — including uncommented copies from older versions — before adding its
  own. With nftables every device has its own table, so two clients on one
  machine no longer delete each other's rules. The platform daemon also waits for
  the mesh to shut down, up to 15 seconds, before it exits.
- **Changed** — (coordinator) A device's periodic endpoint report no longer
  pushes a new network map to every peer unless its endpoints or home region
  actually changed. In a mesh of N devices, each one used to receive about N maps
  a minute.

### Local console

- **Changed** — Services are a tab of the Mesh page, beside Devices and Routing,
  as they are in the web console. The old `/services` address redirects.
- **Fixed** — **On a machine with the desktop app installed, `calabi login`
  started a second daemon.** From a terminal without administrator rights it
  could not query the service, took that for "not installed", and started
  another daemon on `:7401` — a second device, joining the mesh as whoever typed
  the command. Not being allowed to query the service now counts as installed:
  login leaves the service alone and says whether it runs on its own sign-in or
  on an API key.
- **Fixed** — `calabi daemon status` in the same terminal printed
  `Access is denied` and exited 1. It now says the service is installed, that
  this shell cannot query its state, and where its console answers.
- **Fixed** — **macOS: `calabi daemon start`, `stop` and `restart` operate the
  service the installer registered** (`com.calabi.daemon`). They looked for a
  service named `calabi` that the installer never creates, and `install` would
  register a second root service over the same data directory. `install` now
  refuses, and `uninstall` prints the removal steps.
- **Fixed** — `calabi logout` said "logged out" when nothing had been: when the
  daemon runs on an API key and refused, when an installed service it cannot see
  was still signed in, and when there was no sign-in at all. It now says what it
  did and did not touch, and exits 1 when refused.
- **Fixed** — The command line and the running daemon no longer spend the same
  refresh token. A refresh token works once; when both refreshed at the same
  moment, the one that lost was signed out.
- **Fixed** — Settings no longer offers *Sign out* on a daemon that runs on an
  API key or in standalone mode, where it failed and the page flashed back as if
  it had worked. On an API key it shows the identity the service runs as, and
  how to change it: reinstall the service with a different key.
- **Fixed** — The desktop tray's *Restart* and *Stop* hints give commands that
  work on that platform — `launchctl` on macOS, `Restart-Service` and
  `Stop-Service` in an administrator PowerShell on Windows — instead of
  `sudo calabi daemon restart`, which neither installer puts on the PATH.

### Mobile

**Calabi for Android, first release.** It makes a phone a device in your
organization's mesh. It signs in to calabi.net; it does not join a self-hosted
coordinator. Android 8.0 or later, 64-bit and 32-bit ARM, in English and
Simplified Chinese.

It is not on Google Play: `calabi-android.apk` is on the download page, and
Android warns before installing an app from outside the store. It does not
update itself — a newer APK installs over it. The certificate it is signed with
is printed on the releases page, to check before installing.

- **Mesh device** — connect and disconnect in the app or from a Quick Settings
  tile, and see the organization's devices and whether each is reached directly
  or through a relay. After Wi-Fi drops, the mesh is back within about two
  seconds of the network returning.
- **Exit device** — send all of the phone's traffic out through a device in
  your mesh. Other mesh devices stay on direct connections meanwhile.
- **Connect at startup** — off by default.
- **Background running** — some Android builds stop background apps, VPN
  included, a while after the screen goes off. When the app finds it was stopped
  that way it says so and opens the vendor's page for allowing background
  activity (Huawei, Honor, Xiaomi); on other phones it asks to be exempt from
  battery optimization.
- **Endpoints, read-only** — the endpoints you can see in the organization, with
  their public addresses to copy, share or open, and access records for the last
  24 hours or 7 days. The phone does not serve endpoints.
- **Usage** — this month's traffic against the plan's limit, the last seven
  days, and mesh device seats.
- **Replace an old device** — reinstalling the app creates a new mesh key, so
  the phone joins as a new device. The app offers to remove your own offline
  device of the same platform and take over its name.

### On calabi.net

The hosted control plane. **None of this is in this repository**, and a
self-hosted deployment does not get it.

- **Added** — **An organization update policy**, under Clients → Update policy.
  Administrators can require the organization's machines to install at least
  security updates, or everything, automatically, and cap how many days a
  machine may hold an update back. It only tightens: each machine follows
  whichever of its own setting and the organization's is stricter, and gets its
  own choice back when the policy is removed. It needs a 1.12.0 client, whose
  local console shows the setting in effect and greys out what the organization
  does not allow.
- **Added** — The client list marks a machine whose last update failed, and the
  client's details show its most recent update.
- **Changed** — **New subnet routes wait for an administrator** (see the top of
  this release). The switch is *Routes need approval* under Mesh → Settings; an
  exit device always needs approval.
- **Changed** — In Mesh → Devices, a device offering to be an exit device shows
  one *Exit device* tag — green when approved, orange when waiting — which an
  administrator clicks to approve or revoke.
- **Fixed** — Turning off mesh connection records did not stay off: the stored
  records were deleted once, recording carried on, and the switch showed as on
  after a refresh. An organization that turned them off before this fix needs to
  turn them off again.
- **Fixed** — Saving one mesh setting could switch another back — device
  approval, connection records, route approval.
- **Fixed** — A member could read a colleague's endpoint by its ID through the API
  although the list hid it. They now get the same "not found" as for an endpoint
  that does not exist.
- **Fixed** — Typing the two-step verification code through an input method put
  each digit into two boxes.
- **Changed** — The sign-in page shows a preview of the console beside the form.
- **Added** — The download page offers the Android app, and the version number
  links to that release's notes.

## 1.11.1 — 2026-09-16

A fix release for the automatic update 1.11.0 introduced. Client and edge move
together, as always; the edge has no changes of its own.

### Updates

- **Fixed** — **On Windows, an automatic update reported success and replaced
  nothing.** The installer overwrote the daemon's executable while the service
  was still running it. Windows does not allow that, and a silent install does
  not fail on it: it skips the file, exits successfully, and records the new
  version in Apps & features. The desktop shell was updated, the daemon was not,
  and the next restart tried again. The installer now stops the service and
  waits until the file is actually released before copying — and if it cannot,
  it restarts the service and refuses, rather than skipping the file. Verified
  on a running service: the daemon is replaced and the service is back within
  two seconds.
- **Fixed** — **A client installed some other way was handed the desktop
  installer.** A Windows client installed with scoop or from a zip and running
  as a service received the desktop installer: the machine gained a desktop app
  while its daemon stayed at the old version. A Homebrew install on macOS was
  handed the .pkg the same way. Such an install now says that it updates the way
  it was installed — `scoop update calabi`, `brew upgrade calabi`, or a new
  archive — in the local console and in `calabi update`, and never runs the
  installer. The Windows installer also refuses to take over a Calabi service it
  did not create, which protects machines still running an older client.

### On calabi.net

The hosted control plane. **None of this is in this repository**, and a
self-hosted deployment does not get it.

- **Added** — The download page offers the macOS desktop package, and a GitHub
  download link beside every file.
- **Fixed** — Actions inside a drawer no longer open a second dialog on top of
  it: creating an endpoint for a client that is offline, and reopening a support
  ticket, now ask in place.

## 1.11.0 — 2026-09-16

**A client that knows when it is out of date.** Until this release the only
machines that ever learned a newer version existed were the ones somebody
happened to open a console on; a server installed once and left alone could sit
six versions behind with nothing anywhere saying so. Every daemon now checks,
says so where you will see it, and — where it is allowed to — installs it on a
schedule you choose. Client and edge move together, as always.

**What is in this repository and what is not.** Calabi is also a hosted service,
and one release covers both. **Updates**, **Endpoints** and **Local console** below
are changes in the binaries attached to this release, built from this tree. The
last section, **On calabi.net**, is the hosted control plane: its code is not in
this repository, and a self-hosted deployment does not get it.

**Two things behave differently for setups that already exist.**

- **Every daemon now makes one request every six hours** to
  `download.calabi.net`, to read a signed list of published versions. It
  downloads and installs nothing. Setting `CALABI_UPDATE_MANIFEST` to an empty
  value turns the check off entirely.
- **A daemon running as a privileged system service can now replace itself.**
  What it does unasked is a setting on that machine, which starts at *automatic*
  on Windows and macOS and at *security updates only* on Linux — a Linux daemon
  is usually a server, and a server should not restart itself for a routine
  release. A daemon that is **not** a privileged service never installs
  anything: it reports and waits for you.

### Updates

- **Added** — **Every daemon checks; only a privileged service installs.** These
  are two different permissions and they are now two different answers. A daemon
  that cannot install says which of the reasons applies — nothing was published
  for this platform, this install is not a system service, the manifest is
  malformed — instead of failing a check every six hours and telling nobody.
- **Added** — **A per-machine setting**, in the local console under Settings:
  *automatic*, *security updates only*, or *notify me*. Under *automatic* an
  update waits for a maintenance window (03:00–05:00 by default, on the
  machine's clock) and waits again while traffic is still moving through the
  client — with a backstop, seven days by default, after which it stops waiting.
  A laptop that is closed every night and a server that is busy every night both
  still land the update.
- **Added** — **Security releases skip the waiting rules** but do not override
  *notify me*. A release below the publisher's minimum supported version
  overrides even that, and the console says so plainly rather than letting the
  restart be a surprise.
- **Added** — **`calabi update` and `calabi update --check`**, for the machines
  that never have a console open. They drive the running daemon rather than
  doing the work themselves, so there is exactly one set of signature checks in
  front of the installer.
- **Added** — **Linux installs in place** — the new binary is unpacked, run once
  to prove it works, swapped in, and the service is restarted. Windows and macOS
  run their own installers, as before.
- **Added** — **The version list is signed as a whole.** One signature covers the
  version, every platform's installer URL, its SHA-256 and its own signature, so
  a manifest cannot be edited to point a privileged service at a different file.
  A daemon also refuses a manifest offering a version older than one it has
  already seen, unless the publisher marked it a deliberate rollback — replaying
  a genuinely signed older release is a downgrade that needs no key.
- **Changed** — The local console's Settings page: updates are their own card,
  and the account card is gone — the organization you are serving now appears in
  the account menu, where the rest of your identity already was.

### Endpoints

- **Fixed** — **`calabi http 8080` works in an official build.** One-shot
  commands never looked for an edge; they used a default address that release
  builds deliberately leave empty, so the first command in the documentation
  failed for everyone who had not also installed the service. They now find an
  edge the same way the daemon does, and they honour `CALABI_EDGE_AFFINITY`, so
  an organization with its own edges does not silently land on the platform.
- **Fixed** — Restarting a self-hosted edge no longer takes the command line down
  with it. The edge a client is anchored to is a preference, not a wall.
- **Fixed** — A one-shot command no longer serves the full dashboard page, which
  had no API behind it, and no longer counts endpoints pushed from the control
  plane as its own — which is why its own endpoint appeared twice.
- **Fixed** — An endpoint created from the command line now registers the device,
  like every other way of creating one.
- **Fixed** — An endpoint whose upstream has never been probed is no longer reported
  as healthy.
- **Fixed** — (edge) A subdomain sequence that rolled backwards could land on a
  row belonging to another organization, and the edge claimed it.

### Local console

- **Fixed** — `login` and `logout` now tell the running daemon. Signing out used
  to delete the credentials file while the daemon kept serving the old session.
- **Fixed** — The address the console prints is where it is listening now, not a
  pointer left behind by a previous start; and when it is not on `:7400` —
  which is normal with a second client on the machine — the CLI says where it
  is instead of looking broken.
- **Fixed** — `--standalone` survives `daemon install`. The service came back
  wired to the platform, quietly undoing the choice.
- **Fixed** — The overview's endpoint card showed the organization's quota rather
  than the one that applies to you, and the relay figure had quietly become a
  local measurement while its label still said otherwise.

### On calabi.net

The hosted control plane. **None of this is in this repository**, and a
self-hosted deployment does not get it.

- **Fixed** — The same account saw traffic figures three orders of magnitude
  apart depending on whether it was the web console or an agent asking. Traffic
  is one figure for the whole organization, for every member — the narrower
  answer does not exist, because relayed bytes are recorded between devices and
  can never be attributed to a person. Per-member *quotas* are unaffected; those
  are still per member.
- **Fixed** — The monthly-traffic card said "0" for organizations serving from
  their own edges.
- **Changed** — An endpoint's **Settings** tab is administrators only. Mesh
  connection records are now visible to auditors, and members can see the
  records for their own devices.
- **Changed** — Creating and editing an endpoint, and adding a self-hosted node,
  are drawers rather than full pages.
- **Added** — An endpoint records **which door it was created from** — command
  line, local console, web console or API key — shown in the admin console.

## 1.10.0 — 2026-09-14

The largest release since the mesh shipped, and most of it answers one question
asked twice: **who may reach this, and can you find out afterwards who did.**
Client and edge move together, as always.

**What is in this repository and what is not.** Calabi is also a hosted service,
and one release covers both. **Endpoints**, **Mesh** and **Local console** below
are changes in the binaries attached to this release, built from this tree. The
last section, **On calabi.net**, is the hosted control plane: it changes what
calabi.net users see, its code is not in this repository, and a self-hosted
deployment does not get it. It is listed because the same binaries serve both —
not as something you will find here.

**Three things behave differently for setups that already exist.** All three are
on calabi.net.

- An IP allow list of `0.0.0.0/0` no longer counts as access protection, and
  neither does a deny list on its own. If your organization requires protection,
  endpoints configured that way now appear in the violations list. Nothing that is
  running is stopped.
- `--ip-allow` and `--ip-deny` now take effect. The client always sent them; they
  used to be accepted, noted as self-hosted-only, and discarded. An endpoint started
  with them is now really restricted by them.
- **Upgrade your self-hosted edges along with the client.** An edge older than
  1.10.0 does not understand an endpoint that references an organization's sign-in
  application, and serves that endpoint **with no sign-in at all** rather than
  refusing. Older edges also collect no access records.

### Endpoints

- **Added** — **A per-visitor rate limit** (`per_ip_per_minute`) beside the
  existing per-endpoint one. A single cap shared by all visitors is also the lever
  an abuser pulls to take the endpoint down for everyone; the two now apply
  together, and the existing setting still means exactly what it meant before.
- **Changed** — **Every refusal the edge serves now looks the same.** Being
  turned away by a password prompt, by a sign-in that was declined, or by a
  sign-in that did not complete used to produce a bare line of internal text
  with nothing to quote at support, while an IP refusal produced a proper page.
  All of them now carry the same page, a `CAL-xxxx` code and a warning mark —
  and none of them tell a stranger anything about the organization's account.
- **Fixed** — The client now reports whether the edge **applied** the security
  flags it was given, instead of inferring it from its own `--standalone`
  setting. An edge wired to a control plane does not apply them, which the client
  had no way to detect: `--basic-auth` went nowhere, every console correctly
  showed no protection, and the warning that would have said so was suppressed by
  the very flag that made it wrong.
- **Fixed** — Two ways the edge's port pool disagreed with the endpoints that
  actually exist. At startup the pool was empty, so the first claim could hand
  out a port a live endpoint held — and the loser was deleted. And a port
  persisted during a session was not marked as taken, so the same number was
  offered again and the claim was refused with "remote port already bound",
  leaving an endpoint waiting for a client that was already connected. Ports are
  now reserved when the endpoint is persisted and released when it is deleted.

### Mesh

- **Added** — **Access rules can name people.** Selectors were all machines —
  names, tags, groups of machines — so "each person may reach only their own
  devices" could not be written down at all; it had to be maintained by hand,
  per person, per laptop. There are now `user:`, `autogroup:member` and
  `autogroup:self`, and a group may contain users, so a rule keeps meaning the
  right thing after somebody replaces a machine.
- **Added** — **Block incoming connections**, on the device, for its owner. The
  device stays visible and can still start connections, but accepts none. It is
  enforced on the machine itself rather than by the coordinator, so it holds
  when the coordinator is unreachable and in the many networks that never wrote
  a rule at all, and it outranks any rule that would have allowed the
  connection. Replies on connections the machine itself started still arrive.
- **Added** — **Connection records.** Which device talked to which, in which
  hour, how many bytes, and whether it went direct or through a relay. No
  endpoint addresses and no public IPs are in it — the location trail those
  would form is exactly what the mesh deliberately does not keep. The
  coordinator holds them and enforces the retention period. They are reported by
  the clients themselves, which the console says plainly: this is evidence, not
  proof, and it is never an input to an authorization decision.
- **Added** — Devices report their operating system; the peer list shows the
  machine name instead of a public key, says which services a device offers, and
  can be filtered by name, address or service.
- **Added** — A device waiting for approval is told so, and a client that cannot
  connect can say why.

### Local console

- **Fixed** — The console occasionally bounced to its login screen, and opening a
  new tab worked. Two parts of the daemon refreshed the sign-in at the same time
  and one of them was told to sign in again; every part now shares one refresh.
- **Changed** — The endpoint pages were rebuilt: creating one is a series of steps
  rather than one long form, and the protocol is shown as a badge.

### On calabi.net

The hosted control plane. **None of this is in this repository**, and a
self-hosted deployment does not get it — it is here because the same binaries
serve both, and because two of these change what an already-running endpoint does.

- **Added** — **Access records.** Per endpoint and per hour: which visitor
  addresses connected and how each connection ended. Off by default, enabled per
  organization, with a retention period you choose. These are connections, not
  requests: one keep-alive connection carrying fifty requests is one row.
  Request lines, paths, headers and user agents are not recorded — that is the
  local console's job, on your own machine. An endpoint being scanned cannot make
  the table grow without bound: at most 256 distinct addresses per endpoint per
  hour are listed individually, and the rest are counted together. The edge-side
  collection ships in `calabi-edge`; everything that stores, keeps or reads them
  does not.
- **Added** — **Reusable IP policies, and an organization baseline.** Name an
  allow/deny list once and reference it from any number of endpoints instead of
  copying addresses into each. An organization can require that every endpoint it
  publishes has access protection, and can name a default IP policy applied to
  new endpoints that arrive without any — without which `calabi http 8080` is not
  governed by the baseline, it is refused by it.
- **Added** — A second baseline covering **raw ports only**: TCP, UDP and SNI
  endpoints must carry IP rules. The people willing to publish an unprotected demo
  link and the people willing to publish an unprotected database port are not
  the same people, and one switch for both made them choose neither. This also
  closes a gap: a raw-port endpoint carrying Basic Auth used to count as
  protected, while the edge — which passes those bytes through untouched — never
  asked anyone for a password.
- **Added** — **Organization sign-in applications.** An OAuth client secret is
  now stored once for the organization instead of being copied into every
  endpoint's configuration, where anything that could read the endpoint list could
  read it. Endpoints reference the application by name, and the edge fetches the
  credential over its own authenticated connection when it serves one. Deleting
  an application that endpoints still reference is refused, and says how many.
- **Added** — **Offline notification**, per endpoint and off by default. An endpoint
  that stops serving can email you instead of waiting for somebody to hit a 502.
  Ten minutes of grace, so a reconnect or a deploy does not trigger it, and one
  message per outage rather than one per report.
- **Added** — Endpoints can be **disabled automatically after N days with no
  visitor**. This is the only setting here that touches something already
  running, so it acts only when it can tell "nobody used it" apart from "we were
  not watching": access records must be on, and must have been on long enough.
- **Added** — **Per-member quotas.** An organization can set a default quota that
  new members inherit, and override it for one person: endpoints, raw-port endpoints
  and mesh devices. Personal limits are not reserved capacity — the organization
  total is still the ceiling, and the limit that applies is the smaller of the
  two. Administrators are not bound by the default, but are bound by a limit set
  for them specifically. Going over only blocks creating something new; nothing
  existing is stopped.
- **Removed** — The limit on how many clients an organization may register. This
  product does not charge for machines, and the limit had never been enforced
  anywhere; it is gone rather than quietly switched on.
- **Added** — **Members can manage their own devices** — rename, disable, delete
  — instead of looking at a page of greyed-out buttons. The thirteen actions
  that decide how the *network* behaves (approvals, tags, routes, rules, relays,
  services) stay with administrators. A device carrying a tag belongs to the
  organization rather than to a person — a gap that also left a hole in this
  rule, now closed — and a device publishing an approved route cannot be deleted
  by its owner until the route is withdrawn.
- **Changed** — Removing a member now **disables the mesh devices in their
  name**, stops their endpoints and revokes the API keys they minted, before the
  membership goes. Until now a removed member's connected daemon kept serving on
  the organization's domain, their keys kept managing its endpoints, and a laptop
  that never disconnected stayed inside the private network indefinitely — the
  console door closed, the data plane's did not. Tagged devices and endpoints
  running on an organization agent are left alone: stopping a CI runner because
  whoever installed it left is an incident, not offboarding.
- **Changed** — Switching organizations ends the session you switched away from.
- **Fixed** — An endpoint that has not been claimed no longer has its configuration
  broadcast to every edge, self-hosted edges included.
- **Fixed** — An installed agent never reported whether it could reach the
  service it forwards to. The console showed such endpoints as online while the
  local probe had been failing since the agent started; only interactive
  sessions reported. Agents carry their credential in the environment, and the
  health reporter was the one code path that looked only in the credentials
  file.
- **Changed** — The edge reports its own version, so the consoles can show what
  each edge is running.

## 1.9.0 — 2026-09-11

A security release. Most of it closes holes found in a review of the mesh after
it shipped; the rest concerns the edge, the self-update, and who may use the
local console.

**Upgrade clients before the coordinator.** A 1.9.0 coordinator refuses to enroll
nodes that speak an older mesh protocol — every client before 1.9.0 — while a
1.9.0 client still enrolls with an older coordinator. If you run your own
coordinator, update your clients first. Endpoints are not affected either way.

### Mesh

- **Changed** — Mesh protocol 2. Enrolling now proves possession of the node's
  private key — the coordinator issues a one-time challenge and the node answers
  it with the key — and returns a session token that every later call from that
  node carries. Before, those calls (fetching the network map, reporting
  endpoints and service health) identified the node only by its number, so
  anyone who could reach the coordinator could read an organization's map or
  overwrite a node's endpoints, and a member of an organization could enroll as a
  colleague's device. A coordinator on this version refuses nodes older than
  protocol 2 and tells them to upgrade.
- **Fixed** — A member could advertise a colleague's mesh address as a subnet
  route and draw that colleague's traffic. Routes inside the mesh's own address
  range are now refused, a route overlapping one that another node already
  publishes waits for an admin instead of being approved automatically, and
  clients ignore a peer's claim to route another node's address.
- **Changed** — Two devices enrolling under the same name no longer share it: the
  second gets a `-2` suffix. Before, a newcomer could inherit whatever ACL rules
  granted by device name. If your ACLs name devices, check they still point where
  you meant.
- **Changed** — Only a credential that can write may enroll a node. A read-only
  API key is refused.
- **Fixed** — One organization could fill the coordinator's table of pending
  enrollment challenges and stall enrollment for everyone. The table is now
  bounded per network.
- **Fixed** — One organization could exhaust the shared pool of subnet-alias
  addresses. The per-network budget is now capped.
- **Fixed** — Enrollments racing each other could exceed the seat limit.
  Enrollment within one network is now serialized.
- **Fixed** — A node that reconnected quickly could be left on a stream that no
  longer received map updates — including an ACL an admin had just tightened —
  until a periodic refresh up to 15 minutes later.
- **Changed** — A service added from the console can only point at the device
  itself (loopback). An arbitrary target made every member's machine probe
  whatever it could reach. A device declaring its own services is unaffected.
- **Fixed** — With relay authentication on, a relay no longer forwards packets
  between two different networks, which let one organization run up another's
  relay usage.
- **Fixed** — A coordinator whose auth-keys file is set but unreadable now refuses
  to start, instead of falling back to a built-in development key.
- **Fixed** — A signed-in client whose endpoint session stayed up for a long time
  let its access token expire, after which the mesh's next re-enrollment was
  refused every 30 seconds, indefinitely. The client now refreshes the sign-in
  once when the coordinator refuses it, and retries.
- **Removed** — The coordinator's relay-usage pull (`usage_collection` in the
  relay map, `RELAY_USAGE_TOKEN`) never worked and is gone. A map file that still
  mentions it loads as before.

### Edge

- **Fixed** — Requests forwarded between edges in the same region skipped OAuth
  authentication, Basic Auth and rate limiting; only IP rules applied. The full
  set now applies on that path too.
- **Fixed** — After OAuth authentication, the redirect back only goes to a path on
  the same site.
- **Fixed** — An ACME http-01 challenge is answered only under the domain it was
  issued for. On calabi.net, a certificate for your own domain now also requires
  the domain to be verified in your organization.

### Local console

- **Changed** — Visitors from another machine must enter the console's **unlock
  secret**. The console hands its write token to whoever can load it, and once it
  was bound beyond loopback nothing checked who that was; it also answered pages
  that pointed their own name at this machine (DNS rebinding). On the machine
  itself nothing changes. The secret is generated on first start, saved as
  `console-secret` in the data directory, and printed in the log when the console
  listens beyond loopback (`docker logs` for the container image); set
  `CALABI_STATUS_SECRET` to choose your own. Five wrong attempts pause that
  address for a few minutes, and an unlock lasts 12 hours. The console is still
  plain HTTP: across a network you don't trust, use an SSH tunnel or an HTTPS
  proxy.
- **Fixed** — Another website could make the console sign the daemon into that
  site's account: the login endpoint needs no token, and nothing checked where
  the request came from. Cross-site requests are now refused.
- **Changed** — On Windows, a system service's data directory (credentials, mesh
  key) is restricted to SYSTEM, Administrators and the account running it; it was
  readable by every local user. Existing installs tighten on their next write.
- **Changed** — When the platform hides its commerce pages, the console no longer
  tells you to upgrade your plan. The feature the console called a "login wall" is
  now called OAuth authentication.

### Updates and connectivity

- **Changed** — The self-update manifest must carry a valid signature
  (`latest.json.sig` beside `latest.json`); the client will not move below the
  newest version it has seen unless the signed manifest says `"rollback": true`;
  and it only downloads installers from the manifest's own origin. If you
  distribute your own updates, `updatekit merge` now writes the signature.
- **Fixed** — Edge discovery gave the control plane 3 seconds to answer, DNS and
  TLS included. On a path that had just changed — a new egress IP, a re-dialled
  uplink — that failed every time. It now allows 10 seconds.
- **Fixed** — Two parts of the client refreshing the sign-in at once could spend
  the same refresh token and leave one with nothing; a refresh could also undo a
  region switch saved while it was in flight, or overwrite a sign-in made
  meanwhile.
- **Security** — Updated dependencies with known vulnerabilities: gRPC 1.82.1 and
  golang.org/x/text 0.39.0.

## 1.8.1 — 2026-09-09

A follow-up to 1.8.0, and almost entirely about things that reported the wrong
state: an endpoint that stayed down for five minutes after its network came back, a
console that called a working feature unavailable, and a startup line that
announced a problem which did not exist. Client only — the edge is unchanged, and
is rebuilt at the same version as always.

### Reconnecting after an outage

- **Fixed** — A regression in 1.8.0. When the control plane could not be reached
  at all — the ordinary shape of a network outage — the client classified it as
  "there is no edge in your region", a condition only a person can resolve, and
  dropped to retrying every five minutes. Endpoints came back up to five minutes
  after the link did, while the mesh returned in seconds. 1.8.0's note that
  network failures retry with a back-off capped at one minute was true of the
  policy and not of this path; it is true of both now.
- **Fixed** — An endpoint session whose link died waited for the operating system to
  notice, which took minutes. The session now watches for silence from the edge
  itself and drops the session after three missed heartbeats (45 seconds by
  default), the same way the mesh already did.
- **Fixed** — Suspending and resuming a machine is detected on the endpoint plane
  too, instead of only on the mesh.
- **Added** — The session watchdog logs its interval and deadline when it arms.
  A mechanism that is silent when all is well cannot otherwise be told from one
  that never started.

### Mesh

- **Changed** — MagicDNS no longer takes over the system resolver unless asked.
  It was withdrawn from the documentation before 1.8.0 — it is Linux-only, while
  the machines someone would type `web-01.mesh` on are mostly not — but the code
  kept running, so it still rewrote `/etc/resolv.conf` on every Linux node. A
  daemon that then exited ungracefully (a crash, a reboot, a binary swapped under
  a running service) left that file pointing at a resolver which was no longer
  there, and the host had no DNS at all, for anything. To keep it, set
  `magic_dns: true` in the daemon's mesh config or pass `calabi mesh up
  --magic-dns`. A machine already in that state is repaired by restoring
  `/etc/resolv.conf` from `/etc/resolv.conf.calabi-orig`.
- **Fixed** — A machine that was rewriting subnet-alias traffic correctly could
  be told that it could not. The console re-derived that answer on every request
  by running `iptables`, and every failure — including losing a race for the
  iptables lock against the daemon's own rule installation, which is exactly what
  publishing another route triggers — was reported as "this machine cannot do
  it". It now reports what happened when the rules were really installed, and
  reports nothing at all when it could not find out.
- **Fixed** — Every `iptables` command the client runs now waits for the lock
  rather than failing the instant another process holds it. The same race could
  equally have failed a real rule installation, which fails silently.
- **Fixed** — The "cannot install" warning replaced the assigned alias mapping
  instead of appearing beside it, so a machine wrongly reported as incapable also
  lost sight of the rewrite it was performing.
- **Fixed** — A node that had not finished enrolling was shown as broken rather
  than as still starting.
- **Fixed** — The overview reported the relay row from whether the mesh was up
  rather than from whether the relay was actually carrying traffic, and switching
  region or egress node reloaded the entire page instead of refreshing the data
  that changed.
- **Added** — The mesh page reports the round-trip time to the relay separately
  from the end-to-end time to the peer. On a relayed path those are different
  measurements, and only one of them is a single leg.

### Diagnostics

- **Fixed** — The daemon announced "requested port busy — fell back" at startup
  when nothing was busy and nothing had moved. A dual-stack host reports a
  wildcard bind under a different name than the one requested, and the check
  compared the two spellings instead of the two ports.

## 1.8.0 — 2026-09-09

Mostly a mesh data-path release: several separate faults were making relayed
traffic far slower than the link could carry, and the tooling could not tell
them apart. Client and edge move together, as always.

### Mesh data path

- **Fixed** — Relay links could hold more than 20 seconds of queued data before
  putting it on the wire, so a busy link answered minutes late instead of
  dropping anything. Sends now go through a bounded queue with a 500 ms
  deadline. On a slow link, sustained round-trip time fell from 5.7 s to under
  200 ms.
- **Fixed** — A single peer that stopped reading could stall every other peer
  sharing the same relay: forwarding ran on the link's read goroutine, so one
  blocked write stopped the whole source link.
- **Fixed** — Relay frames were written in two pieces (a 5-byte header, then the
  payload). With `TCP_NODELAY` on, that interacted badly with delayed ACKs and
  serialised a stream that should pipeline. A loopback benchmark went from
  338 to 533 Mbit/s.
- **Fixed** — Data-path counters reset to zero whenever a relay socket was
  rebuilt, so totals went backwards.
- **Changed** — The mesh MTU floor is now 576 (was 1280), and can be set from
  the environment.

### Diagnosing a slow mesh

- **Added** — `calabi mesh relaytest` measures **one leg** of the relay path on
  its own, in per-second buckets, instead of only reporting an average over the
  whole run. `--oneway` isolates the sending direction, and works on direct
  paths too. A probe that does not complete its full duration no longer reports
  a rate at all — that number looked most like an answer exactly when it was not
  one.
- **Added** — `calabi mesh status` reports data-path counters that separate
  "we dropped it" from "the network dropped it", plus how long the writer spent
  blocked on the relay socket.

### Mesh subnet routing

- **Changed** — Published subnets are always exposed under a stand-in prefix
  (`100.96.0.0/11`) instead of their real addresses. The per-route toggle is
  gone: whether the rewrite can be installed is now detected by actually trying
  it, rather than asked of the one person with no way to know. Consumers need
  no changes.
- **Changed** — Only `/24` and smaller prefixes are accepted. A single host is
  written as a bare address.
- **Added** — Each meshnet has an alias-address budget (one `/24` by default),
  adjustable per organisation from the admin console. When an allocation fails,
  the device that asked for it now says so instead of silently publishing
  nothing.
- **Added** — The device lists in both consoles show the real → alias mapping,
  and a report lists devices that hold an alias block but have not been online
  for a long time.
- **Fixed** — Four address leaks in the alias pool; allocation is now a buddy
  allocator.

### Client

- **Fixed** — After a network outage lasting more than about 2.5 minutes, the
  client stopped reconnecting its endpoints permanently and waited for someone to
  click something in the local console. On a machine installed as a service
  there is nobody to click, so the only cure was restarting the service — while
  the mesh, which has no such limit, came back on its own. Network failures now
  retry indefinitely with a back-off capped at one minute. The "no edge in this
  region, switch manually" prompt still appears, because that one a user can act
  on, but the client keeps retrying underneath it.
- **Fixed** — Suspending and resuming a machine left the endpoint session holding
  a TCP connection the far side had long forgotten, and it was only noticed when
  the OS keep-alive gave up minutes later. Resume is now detected and the
  session re-established within seconds, the same way the mesh already did.
- **Fixed** — On Linux, shutting the mesh down non-gracefully could leave the
  machine's DNS permanently broken, and the breakage survived restarts.
- **Fixed** — A daemon installed as a service on Linux or macOS had no `HOME`
  and could not read its own credentials.
- **Fixed** — `calabi daemon install` now checks the SELinux label of the binary
  it is about to install, instead of producing a service that fails to start
  with no log entry.
- **Fixed** — When the control plane could not be reached, release builds
  reported a connection refused from `localhost` — describing the machine you
  are standing on rather than the thing that is broken.
- **Fixed** — `calabi mesh status` and `calabi mesh down` no longer assume the
  daemon is on `127.0.0.1:7400`, and gated commands ask the daemon for the local
  token instead of guessing its file path (every gated command returned 401 on
  macOS).
- **Fixed** — The throughput chart in the local console could report several
  GB/s. Two pollers on different intervals were summed into one counter and
  differenced against the wrong clock.
- **Fixed** — Linux archives shipped a binary without the execute bit, so the
  documented `tar xz && sudo mv calabi /usr/local/bin/` ended in "Permission
  denied".
- **Fixed** — The mesh page no longer presents `<name>.mesh` as an address you
  can type; MagicDNS is Linux-only and remains deferred.

### Release integrity

- **Fixed** — The build manifest recorded a set of linker flags that was not the
  set used to build the client, so `verify-reproducible-build.sh` reported all
  seven client artifacts as mismatched. The binaries were correct — the flag in
  question set a variable to its own default, changing no code — but linker
  flags feed Go's build ID, so the recorded flags could never reproduce the
  shipped bytes. Releases now record the flags the build actually used, and a
  release aborts if the manifest cannot reproduce its own artifacts. Nothing
  published before 1.8.0 was affected.
- **Fixed** — `-X main.defaultServer` had no effect because the variable was in
  a `const` block, so the previous release's stamped default was silently a
  no-op.
