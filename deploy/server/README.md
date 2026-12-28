# Your own Calabi server

The coordinator and the edge on one machine, with Docker. Devices join with an
invite; from then on the same device has endpoints and the mesh.

- **coord** (`calabinet/calabi-coord`) — the devices of your network, their
  `100.64.x.x` addresses, ACLs and invites. It signs the grant each device signs
  in to the edge with.
- **edge** (`calabinet/calabi-edge`) — public endpoints for your devices' local
  services, and the relay the mesh falls back on when two devices can't reach
  each other directly.

## Before you start

- A Linux machine with a public address — a small VPS is enough.
- Docker with Compose, or Podman with `podman compose`. Where this README says
  `docker compose`, `podman compose` works the same.
- These ports open to the internet:

  | port | for |
  |---|---|
  | 7012/tcp | devices ↔ the coordinator |
  | 7443/tcp | devices' connections for endpoints |
  | 80/tcp, 443/tcp | visitors to HTTP endpoints |
  | 20000–20999/tcp and /udp | visitors to TCP and UDP endpoints (a port an endpoint asks for with `--remote-port` has to be open too) |
  | 3340/tcp, 3478/udp | the mesh relay, and STUN |

- For HTTP endpoints, a domain with a wildcard record pointing at the machine
  (`*.endpoints.example.com`). The mesh and TCP/UDP endpoints need none.

## Start

```bash
cp .env.example .env    # set CALABI_PUBLIC_HOST and CALABI_ADMIN_TOKEN (and CALABI_TUNNEL_DOMAIN)
docker compose up -d
```

## Add a device

```bash
docker compose exec coord calabi-coord invite --note "my laptop"
```

It prints a `calabi://join` link and a QR code. An invite admits one device
within 24 hours unless you say otherwise: `--uses 5`, `--reusable`,
`--expires 72h`, `--no-expiry`, `--tag tag:server`.

- **A computer:** `calabi join "calabi://join?…"`, or the client's console
  (`http://127.0.0.1:7400`) → **Connect to a self-hosted server** → paste the
  link.
- **A phone:** the Calabi app → **Connect to a self-hosted server** → scan the
  code.

Then, on that computer, `calabi http 8080` gives the service on port 8080 a
public address under your endpoint domain, and the device reaches the others in
the network at their `100.64.x.x` addresses. The mesh can be switched off on a
device; its endpoints keep working.

## Devices

```bash
docker compose exec coord calabi-coord device list
docker compose exec coord calabi-coord device disable 3    # the ID column
docker compose exec coord calabi-coord device enable 3
docker compose exec coord calabi-coord device delete 3     # --release-addresses 3: and free its external addresses
docker compose exec coord calabi-coord device revoke 3     # lost: its key never joins again
docker compose exec coord calabi-coord device approve 3    # when the network requires approval
docker compose exec coord calabi-coord route list
docker compose exec coord calabi-coord route approve 3 192.168.1.0/24
docker compose exec coord calabi-coord route revoke 3 192.168.1.0/24
```

A disabled or deleted device leaves the mesh at once, and so do its endpoints; if
the edge cannot ask the coordinator, they stop when the grant the device holds
runs out, within 10 minutes.

By default an approved device can take the domain or port of another one that is
offline. To have every external address belong to one device, see
[Whose address it is](https://github.com/calabinet/calabi/blob/main/docs/self-hosting.md#address-protection):

```bash
docker compose exec coord calabi-coord endpoint list
docker compose exec coord calabi-coord endpoint enforce
```

```bash
docker compose exec coord calabi-coord authkey list
docker compose exec coord calabi-coord authkey revoke 2    # stops new devices joining with it
```

## Web administration (Calabi Manager)

For browser-based management — viewing the mesh network overview and live status,
approving subnet routes, exit devices, and host stand-in addresses, managing
devices (approve, rename, tags, disable mesh or the whole device, delete),
confirming or adding mesh services, inspecting reported endpoints and per-device
endpoint permissions, issuing QR invites, configuring approval policies, and
changing the admin password — enable the `manager` profile and `managed` route
policy in `.env`:

```bash
# In .env:
#   COMPOSE_PROFILES=manager
#   CALABI_COORD_SELFHOST_ROUTE_POLICY=managed
docker compose up -d
docker compose exec manager calabi-manager init-admin
```

- **Podman note (`podman-compose`):** Unlike Docker Compose v2, `podman-compose`
  does not always honor `COMPOSE_PROFILES=manager` from `.env` on `pull` (so
  `podman compose --env-file .env pull manager` can exit silently without
  pulling). Pass `--profile manager` explicitly (`podman compose --profile
  manager pull manager && podman compose --profile manager up -d`), or pull the
  image directly with `podman pull`.
- By default Calabi Manager listens on `127.0.0.1:9510`. Reach it over SSH port
  forwarding (`ssh -L 9510:127.0.0.1:9510 user@your-server`), behind an HTTPS
  reverse proxy (set `CALABI_MANAGER_ALLOWED_ORIGINS=https://manager.example.com`
  and `CALABI_MANAGER_COOKIE_SECURE=true` in `.env`), or directly on a trusted
  LAN by setting `CALABI_MANAGER_ADDR=<LAN_IP>:9510` (or `0.0.0.0:9510`) with
  `CALABI_MANAGER_COOKIE_SECURE=false` and restricting port `9510/tcp` to the
  LAN.
- You can change the administrator password or sign out other browser sessions
  from the user menu (**Account & Security**). To reset a forgotten password from
  the host (which also signs out all active browser sessions immediately):
  ```bash
  docker compose exec manager calabi-manager reset-password
  ```
- Existing upgrades default to `CALABI_COORD_SELFHOST_ROUTE_POLICY=legacy`,
  preserving historical route auto-approval until you opt in to `managed`.

## Keeping it

- **Update:** `docker compose pull && docker compose up -d` (includes `manager` automatically when `COMPOSE_PROFILES=manager` is set in `.env`). Pin a release with
  `CALABI_VERSION` in `.env`. Coming from 2.14.0 or earlier, take the new
  `docker-compose.yml` as well: with the old one everything keeps working, but a
  device you disable or delete keeps its endpoints for up to 10 minutes instead of
  losing them at once.
- **Back up the `calabi_coord-data` volume.** It holds the device registry
  (`coord.db`), the key the coordinator signs grants with, and its certificate,
  whose fingerprint every device has pinned. Without it, every device joins
  again with a new invite.
- **Back up `calabi_manager-data`** if you use Calabi Manager (it holds the
  administrator password hash and active sessions; losing it only requires
  running `calabi-manager init-admin` again).
- Back up `calabi_edge-state` too: the edge's certificate and the counter behind
  endpoint names (`u000001`, …). A new edge certificate reaches the devices through
  the coordinator, with nothing for you to do.

## HTTPS

The edge serves HTTPS for your endpoint domain with a self-signed wildcard
certificate, so browsers warn. Automatic Let's Encrypt certificates are not
there yet.

## More

Running the coordinator and the edge on different machines, ACLs, subnet
routes, exit devices, and every setting:
[docs/self-hosting.md](../../docs/self-hosting.md).
