<p align="center">
  <img src="docs/images/logo.svg" width="120" height="120" alt="Calabi">
</p>

<h1 align="center">Calabi</h1>

<p align="center">
  <img alt="Go" src="https://img.shields.io/badge/Go-1.25+-00ADD8?style=flat-square&logo=go&logoColor=white">
  <img alt="WireGuard" src="https://img.shields.io/badge/WireGuard-mesh-88171A?style=flat-square&logo=wireguard&logoColor=white">
  <img alt="Platforms" src="https://img.shields.io/badge/Linux%20%C2%B7%20macOS%20%C2%B7%20Windows-amd64%20%C2%B7%20arm64%20%C2%B7%20armv7-4c8bf5?style=flat-square">
  <a href="LICENSE"><img alt="License" src="https://img.shields.io/badge/License-Apache%202.0-3da639?style=flat-square"></a>
  <a href="https://github.com/calabinet/calabi/releases"><img alt="Release" src="https://img.shields.io/github/v/release/calabinet/calabi?style=flat-square&color=22d3ee&label=release"></a>
</p>

<p align="center">
  <a href="#releases-and-checking-them-yourself"><img alt="Reproducible builds"
     src="https://img.shields.io/badge/REPRODUCIBLE%20BUILDS-rebuild%20every%20release%20yourself-22d3ee?style=for-the-badge&labelColor=0e1630"></a>
</p>

<p align="center"><b>Self-hosted endpoints for local development, and a private WireGuard mesh</b></p>

<p align="center">
  English | <a href="README.zh-CN.md">中文</a>
</p>

---

## What is Calabi?

Calabi does two things, on servers you run yourself:

- **Endpoints** — give a service you are developing an HTTPS (or TCP/UDP)
  address, for webhooks, OAuth callbacks, previews and demos. Put `calabi-edge`
  on a host of yours. The `calabi` client opens one outbound TLS + yamux
  connection to it, and the edge passes requests back down that connection to
  the service on your laptop. **Anyone who has the address can call it**, until
  you add access control.
- **Mesh** — join your own machines into one private WireGuard network with
  stable `100.64.0.0/10` addresses. Devices connect directly when they can, and
  through a relay you run yourself when they can't.
  **Only your machines can reach it.**

```
  ENDPOINTS — requests to local code         MESH — private machine-to-machine

  callers                                      laptop ─────────────┐
     │                                            │  direct (UDP)  │
     ▼                                            │  when it can   │
 ┌──────────────┐                                 ▼                │
 │  calabi-edge │  your edge host              ┌────────┐          │
 └──────┬───────┘                              │ no path│          │
        │ TLS + yamux                          └────────┘          ▼
        │ (client dialed OUT)                      │            server
        ▼                                          ▼         (another network)
 ┌──────────────┐                          ┌───────────────┐
 │    calabi    │ ──► 127.0.0.1:8080       │  calabi-edge  │  relay: ciphertext
 └──────────────┘                          │  role: mesh   │  only, never decrypts
   your laptop                             └───────────────┘

              calabi-coord — every device's identity: who has joined, where
              the edge is, each device's mesh address, who may talk to whom
```

Nothing here opens an inbound port on your laptop. In both modes the client
dials out.

`calabi-coord` and `calabi-edge` together are your server. A device joins it
once, with an invite, and has endpoints and the mesh from then on; the mesh can
be off on a device while its endpoints run.

### What is in this repository

The data plane: the `calabi` client, the `calabi-edge` data node, and the
`calabi-coord` coordinator, plus the optional `calabi-manager` web interface. Everything needed to run endpoints and a mesh on
your own machines is here. Self-hosted, it needs no account and connects to no
service of ours.

<p align="center">
  <img src="docs/images/manager-mesh.en.png" width="800" alt="Calabi Manager — Mesh network overview">
  <br>
  <sub><code>calabi-manager</code> — optional web UI for your self-hosted server: mesh overview, subnet &amp; service approvals, devices, endpoints, and invites.</sub>
</p>

Desktop, Android, and OpenWrt clients are maintained in [calabi-desktop](https://github.com/calabinet/calabi-desktop), [calabi-android](https://github.com/calabinet/calabi-android), and [calabi-openwrt](https://github.com/calabinet/calabi-openwrt), each with independently versioned releases.

---

## Core components

| component | what it is | where it runs |
|---|---|---|
| `calabi` | the client — opens endpoints, joins the mesh, serves the local web console | your laptop, a server, a Pi |
| `calabi-edge` | the data plane. `role: tunnel` receives the requests for endpoints; `role: mesh` is a mesh relay + STUN responder; `role: both` does both | a host your devices and callers can reach |
| `calabi-coord` | the coordinator — every device's identity: invites, device registry and IP allocation; names the edge and signs the grants it accepts | one host, reachable by your devices |
| `calabi-manager` | optional browser administration for devices, route approvals, services, endpoints and invitations | alongside your coordinator |

The four binaries are pure Go, `CGO_ENABLED=0`, no runtime dependencies.
`calabi-coord` and `calabi-edge` together are your server; the client runs on
each device.

---

## Your server

- **Invites** — `calabi-coord invite` (or the **Invites** page in `calabi-manager`) creates a `calabi://join` link, a QR code,
  and the same as a `calabi join` command line. By default an invite admits one
  device, for 24 hours.
- **Joining is the sign-in** — the coordinator tells a device where the edge is
  and signs the grant the edge lets it in with. A grant lasts an hour, and the
  device renews it.
- **Devices** — manage devices from `calabi-coord device list | approve | disable | enable |
  delete` or in `calabi-manager`. A device you disable or delete is refused by the coordinator at once,
  and by the edge when its grant runs out, within the hour.
- **Endpoints and traffic in one place** — every joined daemon reports its
  endpoints to the coordinator, which, with a database, keeps their traffic by
  the hour for 92 days. The phone, the local console, and `calabi-manager` show them.

## Web administration (`calabi-manager`)

`calabi-manager` is an optional single-binary web UI that runs alongside `calabi-coord` for day-to-day server administration from a browser:

- **Mesh overview & live status** — see online devices, approved subnets, confirmed services with reachability checks, pending approval alerts, and monthly endpoint traffic in one view.
- **Devices** — approve newly joined devices, rename them, edit `tag:*` labels, disable or re-enable mesh access or the whole device, review exit-device authorization, and delete devices.
- **Subnets & host aliases** — with `CALABI_COORD_SELFHOST_ROUTE_POLICY=managed`, approve or revoke advertised LAN subnet routes individually, and approve per-host `/32` stand-in addresses when LAN ranges overlap.
- **Services** — confirm or unconfirm services declared by devices, check their mesh reachability, and add or remove admin-managed service entries.
- **Endpoints** — inspect all reported endpoints and 30-day traffic, purge stale offline records, toggle global endpoint publishing, set a per-device endpoint cap, or block endpoint publishing per device.
- **Invites** — issue single-use, multi-use, or reusable invites with expiry and preset tags, copy the `calabi://join` URL or `calabi join` command, scan the QR code on mobile, and revoke invites at any time.
- **Policies & account security** — configure device-approval and subnet auto-approval policies, set the alias pool budget, change the administrator password, and sign out other browser sessions.

## Endpoints

- **HTTP, HTTPS, TCP and UDP** — web apps and APIs, webhook receivers, a
  database or a message broker: anything that speaks TCP/UDP.
- **One multiplexed connection** — a single outbound TLS + yamux session per
  client, so there is nothing to open on your side.
- **Custom domains + HTTPS** — point DNS at your edge and map an endpoint to
  `app.example.com`; the edge can terminate HTTPS.
- **Per-endpoint access control** — IP allow/deny lists on any endpoint, HTTP
  Basic auth and OAuth (Google/GitHub) on HTTP endpoints, header
  injection/removal, and per-endpoint rate limits. Basic-auth passwords are bcrypt-hashed locally before
  they ever leave your machine.
- **One daemon** — every endpoint of a device in one process, with
  auto-reconnect, created in the console or read from a YAML file, installable
  as a boot-start OS service (Windows service / systemd / launchd).

## Mesh

- **WireGuard** — each device makes its own keys. `calabi-coord` never has a
  private key and never sees your traffic.
- **Direct when possible** — devices find each other's addresses and connect
  directly. When that fails, traffic goes through a relay.
- **Your own relay** — `calabi-edge` with `role: mesh` (or `both`, as
  `deploy/server` runs it). It forwards encrypted packets between devices and has
  no code that could decrypt them. Run one relay or several, in different
  regions.
- **Stable addresses** — every device gets a `100.64.0.0/10` address that
  follows it across networks, on every platform.
- **A switch on each device** — `calabi mesh down`, or the console, takes a
  device out of the mesh and leaves its endpoints running; `calabi mesh up` puts
  it back.
- **Self-hosted mesh access** — enrolled devices can reach each other. Route approvals are managed separately; mesh ACLs and connection auditing are hosted-platform features.
- **Subnet routers and exit devices** — share a LAN behind one device with the
  whole mesh, or keep a device behind a network you run by sending its traffic
  through one of your own machines there. A Linux device can share a subnet or
  be an exit device, with forwarding set up for it; devices on every
  platform can use them.
- **Per-day usage split** — the local console books mesh traffic as *direct* vs
  *relayed*, so you can see how much actually needed a relay.

### File transfers and remote access

- **Send files between mesh devices** from **Mesh → File transfers**. The receiving device enables file reception and confirms incoming requests.
- **Help another mesh member** from the device's **Offer assistance** menu. The person at the Windows PC approves screen viewing and can separately allow keyboard and mouse control.
- **Connect to your own Windows desktop** from the device's **Remote login** menu. The Windows and macOS desktop apps support copying files in either direction during an RDP session.
- **Open a Linux SSH terminal** from the same device menu. Use the session's **Files** panel to manage files over SFTP.

See the [file transfer and remote access guide](docs/mesh-file-and-remote-access.md) for setup, supported platforms, and availability on self-hosted and calabi.net networks.

## The local console

While the daemon runs it serves a web console on **`http://127.0.0.1:7400`** —
live endpoint list with traffic counters, a request inspector with one-click
replay, mesh peers and their transport, daemon logs, and create / edit / delete
endpoints straight from the browser. It talks only to the local daemon over
loopback. It is also where a machine joins your server: paste an invite — no
config file to write. Joined, it shows every endpoint on your server and this
month's traffic. Available in 10 languages.

---

## Calabi repositories

<!-- &nbsp; prevents GitHub from wrapping short column values across lines. -->
| Repository | What&nbsp;it&nbsp;provides |
|---|---|
| **[calabi](https://github.com/calabinet/calabi)** | Core CLI/daemon (`calabi`), edge node (`calabi-edge`), coordinator (`calabi-coord`), self-hosted administration (`calabi-manager`), and local web console (this repository) |
| **[calabi-desktop](https://github.com/calabinet/calabi-desktop)** | Native Windows and macOS desktop app (tray, system service, RDP, SSH/SFTP, file transfers) |
| **[calabi-android](https://github.com/calabinet/calabi-android)** | Native Android app (mesh, file transfers, mobile RDP) |
| **[calabi-openwrt](https://github.com/calabinet/calabi-openwrt)** | OpenWrt packages and LuCI web interface (mesh, subnet routing, local services) |

Each client repository pins its shared core dependency to a complete public commit and publishes independent releases.

### [Calabi Desktop](https://github.com/calabinet/calabi-desktop)

Native desktop app for Windows (x64) and macOS (Universal). Installs the daemon as a background system service with a tray icon, embeds the local web console, and adds native Windows RDP, Linux SSH/SFTP workspaces, and mesh file transfers.

<p align="center">
  <a href="https://github.com/calabinet/calabi-desktop"><img src="https://raw.githubusercontent.com/calabinet/calabi-desktop/main/apps/client-desktop/docs/images/self-hosted-mesh-dark.png" width="760" alt="Calabi Desktop — self-hosted mesh interface in dark theme"></a>
  <br>
  <sub>Calabi Desktop — dark-theme self-hosted mesh view with remote access actions.</sub>
</p>

### [Calabi for Android](https://github.com/calabinet/calabi-android)

Native Android 8.0+ (`arm64-v8a`) app with no Google Play Services dependency. Joins your server by scanning an invite QR code, connects to your WireGuard mesh with subnet routes and exit devices, transfers files between devices, and includes a native mobile Windows RDP client.

<p align="center">
  <a href="https://github.com/calabinet/calabi-android"><img src="https://raw.githubusercontent.com/calabinet/calabi-android/main/apps/client-android/docs/images/android-showcase.png" width="760" alt="Calabi for Android — mesh devices, mobile RDP, and file transfers"></a>
  <br>
  <sub>Calabi for Android — WireGuard mesh devices, native mobile RDP, and mesh file transfers.</sub>
</p>

### [Calabi for OpenWrt](https://github.com/calabinet/calabi-openwrt)

OpenWrt packages (`calabi` and `luci-app-calabi`) for OpenWrt 23.05, 24.10, and 25.12 (`x86_64`) with `procd` and `fw4` integration. Turns your router into a mesh gateway with subnet routing, local service access, and on-demand network diagnostics from LuCI.

<p align="center">
  <a href="https://github.com/calabinet/calabi-openwrt"><img src="https://raw.githubusercontent.com/calabinet/calabi-openwrt/main/docs/images/openwrt-argon-overview.png" width="760" alt="Calabi for OpenWrt — LuCI overview page"></a>
  <br>
  <sub>Calabi for OpenWrt — native LuCI overview page in the Argon theme.</sub>
</p>

---

## Build

Requires Go 1.25+.

```bash
make build          # → bin/calabi, bin/calabi-edge, bin/calabi-coord, bin/calabi-manager
```

Or directly on Linux/macOS:

```bash
( cd apps/client       && go build -o calabi       ./cmd/calabi )
( cd apps/calabi-edge  && go build -o calabi-edge  ./cmd/calabi-edge )
( cd apps/calabi-coord && go build -o calabi-coord ./cmd/calabi-coord )
( cd apps/calabi-manager && go build -o calabi-manager ./cmd/calabi-manager )
```

`make build` adds the `.exe` suffix automatically on Windows. To cross-compile:
`GOOS=windows GOARCH=amd64 go build -o bin/calabi-edge.exe ./apps/calabi-edge/cmd/calabi-edge`.

On Windows, use the guarded PowerShell 7 build entry point from the repository root:

```powershell
pwsh -NoProfile -File scripts/dev/build.ps1 go build -o bin/calabi.exe ./apps/client/cmd/calabi
pwsh -NoProfile -File scripts/dev/build.ps1 go build -o bin/calabi-edge.exe ./apps/calabi-edge/cmd/calabi-edge
pwsh -NoProfile -File scripts/dev/build.ps1 go build -o bin/calabi-coord.exe ./apps/calabi-coord/cmd/calabi-coord
pwsh -NoProfile -File scripts/dev/build.ps1 go build -o bin/calabi-manager.exe ./apps/calabi-manager/cmd/calabi-manager
```

Releases provide all four programs prebuilt for 7 platforms each, including `calabi-manager` from 2.13.0, and as Docker images: `calabinet/calabi`,
`calabinet/calabi-edge`, `calabinet/calabi-coord` and `calabinet/calabi-manager`. They are built from this
repository; see [below](#releases-and-checking-them-yourself).

---

## Quick start — your own server

`calabi-coord` and `calabi-edge` together are your server. On a Linux machine
with an external IP address and Docker Compose (or `podman compose`), [`deploy/server`](deploy/server)
runs both from one `.env`:

```bash
cd deploy/server
cp .env.example .env     # CALABI_PUBLIC_HOST, CALABI_ADMIN_TOKEN, and CALABI_TUNNEL_DOMAIN for HTTP endpoints
docker compose up -d

# an invite for each device: a calabi://join link and a QR code
docker compose exec coord calabi-coord invite --note laptop
```

Open 7012 and 7443 (devices), 80 and 443 (HTTP endpoints), 20000–20999 tcp/udp
(TCP and UDP endpoints), 3340 and 3478/udp (the mesh relay).

Then on each device — the Android app scans the QR code instead:

```bash
calabi join "calabi://join?…"    # joining is the sign-in: endpoints and the mesh both work now
calabi http 8080                 # → https://u000001.<your CALABI_TUNNEL_DOMAIN>
ping 100.64.0.2                  # another device, over WireGuard
```

After joining, the client's daemon is running. Its console at
`http://127.0.0.1:7400` creates endpoints and switches the mesh on and off;
endpoints keep working with the mesh off. There is no token to copy and no edge
certificate to confirm: the coordinator provides both.

To enable the `calabi-manager` web UI alongside your server, add `COMPOSE_PROFILES=manager` and `CALABI_COORD_SELFHOST_ROUTE_POLICY=managed` to `.env`, then initialize the administrator password:

```bash
docker compose up -d
docker compose exec manager calabi-manager init-admin
```

By default `calabi-manager` listens on `127.0.0.1:9510` (reach it via SSH port forwarding, an HTTPS reverse proxy, or bind it to a trusted LAN interface).

**Full guide** — running the binaries without Docker, every coordinator, edge
and manager setting, per-endpoint security policy, servers and fleets that join from a config
file, the `:7400` console, subnet routers and exit devices:
see **[docs/self-hosting.md](docs/self-hosting.md)**.

---

## Releases, and checking them yourself

Every release is published on the
[GitHub Releases](https://github.com/calabinet/calabi/releases) page and on
`download.calabi.net`. Both have the same files.

**The binaries are built from this repository.** Each release has a
`build-manifest.json` with the commit, the Go toolchain, the build flags, and the
one input from outside this repository: the platform's edge-CA root, a public
certificate included in the manifest. To rebuild every released binary and
compare:

```bash
curl -fsSLO https://download.calabi.net/latest/build-manifest.json
bash scripts/verify-reproducible-build.sh build-manifest.json
```

The script clones this repository at the manifest's commit, rebuilds each binary
and compares hashes. It needs the Go version the manifest names, and checks that
first.

It compares binaries, not archives
([why](#why-compare-binaries-and-not-the-archives)). To check a downloaded
archive, use `SHA256SUMS`.

**Not covered by the manifest**: Docker image layers and the local console bundle and `wintun.dll` committed to this repository. The public source commit still fixes the corresponding binaries and source.

Desktop installers and Android APKs are released independently in their product repositories, with separate versions, checksums and provenance. See [Calabi for Android](https://github.com/calabinet/calabi-android) for APK certificate verification.

---

## Common uses

- Test webhooks and OAuth/redirect callbacks against a service on your laptop.
- Share a work-in-progress dev server with a teammate or a client.
- Reach a homelab, NAS, or Raspberry Pi of yours privately, over the mesh.
- SSH or a database port on one of your own machines, over the mesh.
- Join machines across several clouds into one flat private network without
  peering VPCs.
- Reach your machines from an Android phone, over your own mesh or a calabi.net
  one.

## Questions

### Why compare binaries and not the archives?

Archives are not reproducible: tar, gzip and zip record file times, so the same
binary packaged twice gives two different archive hashes. `SHA256SUMS` tells you
a download arrived intact; the manifest tells you the binary inside was built
from this source.

### Why is the Android APK not reproducible?

Its Go core records the directory it was built in, so the same commit built in
another directory gives a different library.

## Contributing

Issues and patches to the edge, the client, the coordinator, `calabi-manager` and the local console
are welcome. Desktop, Android, and OpenWrt changes belong in their respective
repositories. Every commit needs a **DCO** sign-off (Developer
Certificate of Origin); there is no CLA:

```bash
git commit -s -m "your message"
```

- **[CONTRIBUTING.md](CONTRIBUTING.md)** — what belongs here, and how a pull
  request reaches the released binaries.
- **[DEVELOPMENT.md](DEVELOPMENT.md)** — build the programs and run them
  against each other on one machine, with no account and no external address.
- **[SECURITY.md](SECURITY.md)** — reporting a vulnerability. Privately, never
  as an issue.

CI builds, vets and tests every module on Linux, macOS and Windows, and checks
the sign-off, on every pull request.

## Acknowledgments

Calabi is built on top of many open-source projects, including:

- **[WireGuard](https://www.wireguard.com/)** ([wireguard-go](https://git.zx2c4.com/wireguard-go) & [Wintun](https://www.wintun.net/)) — end-to-end encrypted mesh networking and the Windows TUN driver
- **[HashiCorp yamux](https://github.com/hashicorp/yamux)** — stream multiplexing over a single outbound TLS connection
- **[gRPC](https://grpc.io/)** & **[Protocol Buffers](https://protobuf.dev/)** — RPC transport and wire contracts
- **[SQLite](https://www.sqlite.org/)** (via [modernc.org/sqlite](https://gitlab.com/cznic/sqlite)) — pure-Go embedded storage for `calabi-coord`
- **[Prometheus](https://prometheus.io/)** ([client_golang](https://github.com/prometheus/client_golang)) — metrics instrumentation
- **[React](https://react.dev/)**, **[Ant Design](https://ant.design/)**, **[Vite](https://vite.dev/)**, **[Recharts](https://recharts.org/)**, and **[xterm.js](https://xtermjs.org/)** — the local web console UI

## License

Open source under the terms in [LICENSE](LICENSE) (Apache-2.0).
