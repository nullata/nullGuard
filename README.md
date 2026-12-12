<h1 align="center"><img src="static/images/logo.png" alt="logo" width="24"> nullGuard</h1>

<p align="center">
  <a href="https://github.com/nullata/nullGuard/releases"><img src="https://img.shields.io/github/v/release/nullata/nullGuard?style=flat-square&color=c82333&label=release" alt="Release"></a>
  <a href="https://hub.docker.com/r/nullata/nullguard"><img src="https://img.shields.io/docker/pulls/nullata/nullguard?style=flat-square&color=c82333&logo=docker&logoColor=white" alt="Docker pulls"></a>
  <a href="https://github.com/nullata/nullGuard/pkgs/container/nullguard"><img src="https://img.shields.io/badge/ghcr.io-nullata%2Fnullguard-c82333?style=flat-square&logo=github" alt="GHCR"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Elastic%202.0-c82333?style=flat-square" alt="License"></a>
</p>

<p align="center">
  <a href="#quick-start-example"><b>Quick start</b></a> ·
  <a href="#setup"><b>Setup</b></a> ·
  <a href="#api"><b>API</b></a> ·
  <a href="#troubleshooting"><b>Troubleshooting</b></a>
</p>

<p align="center">WireGuard VPN management application for creating and managing VPN servers and clients. <br>Run multiple instances across environments against one shared database, with configuration drift detection and one-click key rotation.</p>

<p align="center">
  <img src="docs/images/clients-wg0.jpg" alt="nullGuard clients page: four WireGuard servers, live client status, handshake times and traffic" width="900">
</p>

## 📸 Screenshots

<table>
<tr>
<td width="50%"><img src="docs/images/server-active.jpg" alt="Server page with wg-work selected and Active status"><p align="center"><sub><b>Servers</b>: pick an interface, see live status, deploy &amp; start</sub></p></td>
<td width="50%"><img src="docs/images/server-edit.jpg" alt="Expanded server edit form with keys and PostUp/PostDown"><p align="center"><sub><b>Server config</b>: auto-generated keys, ports, PostUp/PostDown, live edits</sub></p></td>
</tr>
<tr>
<td><img src="docs/images/clients-psk.jpg" alt="Clients of wg-work with PSK badge, Redistribute config badge and handshake times"><p align="center"><sub><b>Clients</b>: preshared-key badges, full-tunnel peers, live handshake and traffic</sub></p></td>
<td><img src="docs/images/qr-code.jpg" alt="QR code modal for the travel-phone client"><p align="center"><sub><b>QR codes</b>: scan into the WireGuard mobile app, PSK included</sub></p></td>
</tr>
<tr>
<td><img src="docs/images/create-server.jpg" alt="Create server form with generated keypair and iptables PostUp template"><p align="center"><sub><b>Create server</b>: keys and iptables rules generated for you</sub></p></td>
<td><img src="docs/images/admin-tokens.jpg" alt="Admin settings with API token creation and token table"><p align="center"><sub><b>Admin settings</b>: password management and API tokens with expiry</sub></p></td>
</tr>
<tr>
<td><img src="docs/images/clients-dark.jpg" alt="Clients page in dark mode"><p align="center"><sub><b>Dark mode</b>: every page, one toggle</sub></p></td>
<td><img src="docs/images/create-client-dark.jpg" alt="Create client form in dark mode"><p align="center"><sub><b>Create client</b>: IP, AllowedIPs, full tunnel, exposed LANs, DNS</sub></p></td>
</tr>
</table>

## Setup

### Requirements

The host or container must have:
- **wireguard-tools** installed (`wg`, `wg-quick`)
- **NET_ADMIN** capability (for managing WireGuard interfaces)
- **net.ipv4.ip_forward=1** sysctl (for routing VPN traffic)

### Database Setup

nullGuard supports MySQL/MariaDB (default), PostgreSQL, and SQLite, selected with the `DB_TYPE` environment variable. Tables are created automatically on first run.

**MySQL/MariaDB** (`DB_TYPE=mysql`, the default) — create a database and user for nullguard:

```sql
CREATE DATABASE nullguard;
CREATE USER 'nullguard'@'%' IDENTIFIED BY 'your_password';
GRANT ALL PRIVILEGES ON nullguard.* TO 'nullguard'@'%';
FLUSH PRIVILEGES;
```

**PostgreSQL** (`DB_TYPE=postgres`) — point `DB_HOST`, `DB_PORT`, `DB_NAME`, `DB_USER`, and `DB_PASS` at your Postgres server. TLS is controlled by `DB_SSLMODE` (default `disable`, a dev default — set `require` or `verify-full` for remote servers). One behavioral difference from MySQL: Postgres unique indexes are **case-sensitive**, so e.g. two admin usernames differing only by case are allowed on Postgres but not on MySQL's default collation.

**SQLite** (`DB_TYPE=sqlite`) — no database server needed. The database file is created automatically at the path given by `DATABASE_URL` (default `nullguard.db` in the working directory).

### Environment Variables

| Variable | Description | Default |
|----------|-------------|---------|
| `SERVER_PORT` | Port the app listens on | `8080` |
| `DB_TYPE` | Database backend (`mysql`, `postgres`, or `sqlite`) | `mysql` |
| `DATABASE_URL` | Path to the SQLite database file (only for `sqlite`) | `nullguard.db` |
| `DB_SSLMODE` | Postgres TLS mode (only for `postgres`). `disable` is only a dev default — use `require` (or `verify-full`) for any non-local Postgres server | `disable` |
| `DB_HOST` | Database host | _(required for `mysql`/`postgres`)_ |
| `DB_PORT` | Database port | _(required for `mysql`/`postgres`)_ |
| `DB_NAME` | Database name | _(required for `mysql`/`postgres`)_ |
| `DB_USER` | Database user | _(required for `mysql`/`postgres`)_ |
| `DB_PASS` | Database password | _(required for `mysql`/`postgres`)_ |
| `SESSION_SECRET_KEY` | Secret key for session encryption. Auto-generated if not set. | _(auto)_ |
| `TRUSTED_PROXIES` | Comma-separated CIDRs/IPs of reverse proxies allowed to set `X-Forwarded-For`/`X-Real-IP`. Empty = never trust forwarded headers; the direct connection IP is always recorded. Set when running behind a proxy, e.g. `127.0.0.1/32,::1/128` | _(empty)_ |
| `WG_SERVER_CONF_PATH` | Path to store WireGuard config files | `./` |
| `AUTO_START_SERVERS` | Automatically start all WireGuard servers on application startup | `false` |
| `INSTANCE_NAME` | **Opt-in** server ownership for several instances sharing one database: set a stable unique-per-host name and each instance owns the servers it deploys (`server.hosted_on`); only the owner may start/stop/edit them. `auto` uses the OS hostname (in Docker the hostname is the container ID, which changes on every recreate — set a real name). **Unset = ownership off**, behavior identical to single-instance | _(off)_ |
| `ENV` | Set to `production` for secure session cookies (HTTPS) | _(empty)_ |
| `WG_SERVER_DEFAULT_NAME` | Default name for new servers | _(empty)_ |
| `WG_SERVER_DEFAULT_ADDR` | Default address for new servers | _(empty)_ |
| `WG_SERVER_DEFAULT_PORT` | Default port for new servers. Unset or invalid: logs a warning and uses the default | `51820` |
| `WG_SERVER_DEFAULT_KEEPALIVE` | Default client keepalive for new servers (0-600 seconds). Unset or invalid: logs a warning and uses the default | `30` |
| `WG_SERVER_DEFAULT_COMMENT` | Default comment for new servers | _(empty)_ |
| `WG_SERVER_DEFAULT_SUPERNET` | Default supernet CIDR for new servers | _(empty)_ |
| `WG_CLIENT_DEFAULT_NAME` | Default name for new clients | _(empty)_ |

### Docker

nullGuard is available as a pre-built Docker image on [Docker Hub](https://hub.docker.com/r/nullata/nullguard):

```bash
docker pull nullata/nullguard
```

#### Docker Compose (Recommended)

Create a `docker-compose.yml` or use the one included in the repository. It builds locally (`build: .`) by default — to use the pre-built image from Docker Hub, replace that line with `image: nullata/nullguard:latest`.

**MySQL/MariaDB** (default) — point the `DB_*` variables at your database server:

```yaml
services:
  nullguard:
    image: nullata/nullguard:latest  # Or: build: .
    ports:
      - "8080:8080"
      # WireGuard UDP ports (add udp ports for each WireGuard server instance)
      - "51820:51820/udp"
    environment:
      SERVER_PORT: "8080"
      DB_TYPE: mysql
      DB_HOST: ${DB_HOST:-localhost}
      DB_PORT: ${DB_PORT:-3306}
      DB_NAME: ${DB_NAME:-nullguard}
      DB_USER: ${DB_USER:-nullguard}
      DB_PASS: ${DB_PASS:-changeme}
      # ... rest of configuration
    restart: unless-stopped
    cap_add:
      - NET_ADMIN
    sysctls:
      - net.ipv4.ip_forward=1
```

**PostgreSQL** — same shape as the MySQL block, plus `DB_SSLMODE`:

```yaml
services:
  nullguard:
    image: nullata/nullguard:latest  # Or: build: .
    ports:
      - "8080:8080"
      - "51820:51820/udp"
    environment:
      SERVER_PORT: "8080"
      DB_TYPE: postgres
      DB_HOST: postgres
      DB_PORT: "5432"
      DB_NAME: ${DB_NAME:-nullguard}
      DB_USER: ${DB_USER:-nullguard}
      DB_PASS: ${DB_PASS:-changeme}
      DB_SSLMODE: ${DB_SSLMODE:-disable}
      # ... rest of configuration
    restart: unless-stopped
    cap_add:
      - NET_ADMIN
    sysctls:
      - net.ipv4.ip_forward=1
```

**SQLite** — no database server needed. Drop the `DB_*` variables, set `DB_TYPE` and `DATABASE_URL`, and mount a named volume so the database file persists across container restarts and removals:

```yaml
services:
  nullguard:
    image: nullata/nullguard:latest  # Or: build: .
    ports:
      - "8080:8080"
      - "51820:51820/udp"
    environment:
      SERVER_PORT: "8080"
      DB_TYPE: sqlite
      DATABASE_URL: /data/nullguard.db
      # ... rest of configuration
    restart: unless-stopped
    cap_add:
      - NET_ADMIN
    sysctls:
      - net.ipv4.ip_forward=1
    volumes:
      - sqlite_data:/data

volumes:
  sqlite_data:
```

The `docker-compose.yml` in the repository ships with the MySQL variables active and the SQLite lines commented out, so switching backends is a matter of swapping which block is commented. Switching an existing deployment between backends is not an in-app migration — copy the data separately (e.g. `pg_dump`/`pg_restore` or `pg_loader`), while `AutoMigrate` handles fresh schemas only.

Then run:

```bash
docker compose up -d
```

The app will be available at `http://localhost:8080`. On first visit you'll be prompted to set up an admin password.

**⚠️ Important:** Remember to configure port forwarding on your router to forward UDP port 51820 (or whichever ports you're using for WireGuard) to your Docker host's IP address. Without proper port forwarding, external clients won't be able to connect to your VPN.

### Web UI

nullGuard provides a web interface for managing WireGuard servers and clients:

- **Dashboard** - Overview of servers and clients
- **Server Management** - Create, update, delete, start/stop WireGuard servers
- **Client Management** - Create, update, delete clients with automatic configuration
- **QR Code Generation** - Scan QR codes to quickly set up mobile clients
- **Config Downloads** - Download client configuration files directly
- **Admin Settings** - Change password, manage API tokens, view password hints
- **Real-time Status** - Monitor server and client connection status

Access the web UI at `http://localhost:8080` after starting the application.

---

## Quick Start Example

1. Start the application and create an admin password at `http://localhost:8080/setup`
2. Create an API token from the web UI at **Admin Settings > API Token Management**
3. Create a WireGuard server (keys auto-generated):

```bash
curl -X POST http://localhost:8080/api/v1/create-server \
  -H "Authorization: Bearer <your-token>" \
  -H "Content-Type: application/json" \
  -d '{
    "interfaceName": "wg0",
    "address": "10.0.0.1/24",
    "port": 51820,
    "wanAddress": "vpn.example.com"
  }'
```

4. Start the server:

```bash
curl -X POST http://localhost:8080/api/v1/deploy-server \
  -H "Authorization: Bearer <your-token>" \
  -H "Content-Type: application/json" \
  -d '{
    "serverId": 1,
    "interfaceName": "wg0"
  }'
```

5. Create a client (keys and IP auto-assigned):

```bash
curl -X POST http://localhost:8080/api/v1/create-client \
  -H "Authorization: Bearer <your-token>" \
  -H "Content-Type: application/json" \
  -d '{
    "serverId": 1,
    "name": "my-laptop"
  }'
```

The response includes a ready-to-use WireGuard configuration in the `data.config` field.

6. If the server is running and **Auto-apply** is enabled for it (the `autoRestart` toggle, via the web UI or `toggle-auto-restart`), the new peer is applied to the live interface immediately with `wg syncconf` — no restart, and nobody else's tunnel drops. Otherwise, restart the server to apply the new client configuration:

```bash
curl -X POST http://localhost:8080/api/v1/restart-server \
  -H "Authorization: Bearer <your-token>" \
  -H "Content-Type: application/json" \
  -d '{
    "serverId": 1,
    "interfaceName": "wg0"
  }'
```

---

## How It Works

### Architecture

nullGuard manages WireGuard configurations through a server-client model:

- **Servers** represent WireGuard interfaces (e.g., `wg0`) with their own network, keys, and settings
- **Clients** are peers that connect to a server, each with their own keys and IP addresses
- All WireGuard keys and client IPs can be auto-generated if not provided
- Server configurations are stored in the database and generated as `.conf` files when deployed

### Key Concepts

**Auto-generation**: When creating servers or clients, you can omit keys, IPs, and other fields - the app will generate them automatically based on the server's configuration.

**Server state requirements**:
- Servers must be **stopped** before updating or deleting
- Servers must be **running** to restart them

**Client changes apply live (auto-apply)**: When you add, update, or delete a client, the server's WireGuard configuration file is regenerated from the database. If the server is running and the **Auto-apply** toggle is on for it, the change is pushed to the live interface with `wg syncconf` — peers are added/updated/removed atomically without dropping existing handshakes, so other users' tunnels are untouched. Changes to a client's `exposedLans` fall back to a full restart, because those CIDRs need kernel routes that only `wg-quick` manages. With auto-apply off (or the server stopped), changes take effect at the next restart (via `restart-server` endpoint or the web UI). The database is the source of truth: out-of-band changes made with `wg set` (peers, listen port) are reverted by the next apply.

**Configuration drift detection**: The database is nullGuard's single source of intent. The `<iface>.conf` file on disk and the running interface are *derived* artifacts, so nullGuard never reads hand-edits back in — it only reports divergence and lets you reconcile by pushing the database state outward. The server page shows a badge when reality drifts from the database: **Pending changes** (the config file on disk no longer matches what the database would render — e.g. a client edited with auto-apply off, or a hand-edited conf; Deploy/start applies it) and **Drifted** (the running interface differs from the database — out-of-band `wg set`, `wg-quick up` from a stale file, or a half-failed apply). The badge tooltip names what differs (missing/extra peers, changed routed addresses, keepalive, listen port, key mismatch, a preshared key that is missing, stale or was never set by nullGuard, config-file permissions looser than `0600`). The fix is always the existing Deploy/Restart button — there is no import-from-disk. Note that `wg` cannot observe wg-quick-managed settings (Address, DNS, iptables); those changes are caught as *pending* (the file differs) rather than live drift. A hand-tuned `<iface>.conf` or manual `wg set` tweak is therefore intentionally overwritten on the next apply — keep such peers in nullGuard as clients instead.

**Preshared keys (PSK)**: Each client can optionally get a WireGuard preshared key: an extra 32-byte secret mixed into every handshake on top of the normal key exchange, so a peer without it never completes a handshake. It is off by default and managed per client with the lock button on the client card (or `POST /api/v1/client-psk`). The key is always generated by nullGuard, never typed in, and is written into both the server's `[Peer]` block and the client's own config/QR code. Both sides must match, so **enabling, regenerating or disabling a PSK breaks the device's current config**: existing sessions keep working for roughly 2-3 minutes (until the next rekey), then the device stops connecting until it imports its new config. The client card shows a "Redistribute config" badge for 24 hours after a change. The key value never appears in API responses, logs or drift details.

**Authentication for destructive operations**: Endpoints that deploy, stop, restart, or delete servers require both `serverId` and the server's `interfaceName` for verification. This prevents accidental operations on the wrong server.

**Bridge networks**: Each server can declare a list of reachable server-side LANs (the `bridgeNetworks` field). When creating or editing a client, those CIDRs render as checkboxes in the web UI - ticking one appends it to that client's `AllowedIPs`, unticking removes it. Use this to grant individual clients access to LANs behind the server (e.g. a home subnet at `192.168.50.0/24`) without hand-editing the WireGuard config. Watch out for clients whose own local network overlaps a checked CIDR - that LAN gets routed through the VPN and the client loses local access while connected.

**LAN-to-LAN (peer-exposed networks)**: A client can declare CIDRs of LANs reachable *through itself* (the `exposedLans` field). On server-config generation those CIDRs are added to that client's `[Peer]` `AllowedIPs`, so the server routes inbound traffic for those subnets to that peer's tunnel. Other clients then see the exposed LANs as a "Reachable Peer LANs" checkbox group - ticking one appends the CIDR to that client's own `AllowedIPs` so it routes traffic for that subnet into the tunnel. The exposing client's host must have `net.ipv4.ip_forward=1` and either NAT/masquerade or LAN-side static routes configured - that is OS-level setup, not handled by nullguard. After any change to `exposedLans`, restart the server (or rely on auto-restart) so the new server config is loaded; other clients' downloadable `.conf` files also need to be re-fetched.

#### Setting up a LAN-to-LAN client on Ubuntu

Suppose a client host sits on `192.168.10.0/24` via its `eth0` interface and you want other VPN peers to reach that subnet. After setting `exposedLans: 192.168.10.0/24` in nullguard and restarting the server, do the following on that Ubuntu host:

**1. Enable IP forwarding**

```bash
# Apply immediately
sudo sysctl -w net.ipv4.ip_forward=1

# Persist across reboots
echo "net.ipv4.ip_forward=1" | sudo tee /etc/sysctl.d/99-ip-forward.conf
sudo sysctl -p /etc/sysctl.d/99-ip-forward.conf
```

**2. Masquerade outbound traffic toward the LAN**

This NATes the source IP of incoming VPN packets to the host's own LAN IP, so devices on `192.168.10.0/24` don't need a static route back to the VPN subnet.

```bash
# Replace eth0 with the interface facing your local LAN (check with: ip -br a)
sudo iptables -t nat -A POSTROUTING -o eth0 -j MASQUERADE

# Persist the rule across reboots
sudo apt install -y iptables-persistent
sudo netfilter-persistent save
```

After these two steps, any VPN peer that has ticked `192.168.10.0/24` in its "Reachable Peer LANs" checkboxes (and re-downloaded its config) will be able to reach hosts on that subnet. The exposing client doesn't need to do anything special in WireGuard itself  the `AllowedIPs` expansion on the server side and the kernel forwarding + masquerade on the client side handle everything.

> **Note:** Masquerade hides the VPN peer's real address behind the exposing client's LAN IP. If you need the original VPN addresses visible on the LAN (e.g. for firewall rules), add a static route on your LAN gateway pointing the VPN subnet (`10.240.0.0/24`) via the exposing client's LAN IP instead of using masquerade.

---

## API

nullGuard exposes a REST API for programmatic management of servers and clients. All API endpoints require authentication via a Bearer token.

### Authentication

API tokens are created from the web UI at **Admin Settings > API Token Management**. Include the token in the `Authorization` header:

```
Authorization: Bearer <your-api-token>
```

All responses follow a standard format:

```json
{
  "timestamp": "2025-01-01T12:00:00Z",
  "status": "success",
  "message": "Description",
  "data": null
}
```

### Endpoints

#### List Servers

Returns all WireGuard servers with basic details.

```
GET /api/v1/list-servers
```

**Response:**

```json
{
  "timestamp": "2025-01-01T12:00:00Z",
  "status": "success",
  "message": "Server list",
  "data": [
    {
      "id": 1,
      "interfaceName": "wg0",
      "address": "10.0.0.1/24"
    }
  ]
}
```

---

#### Create Server

Creates a new WireGuard server configuration.

```
POST /api/v1/create-server
Content-Type: application/json
```

**Request body:**

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `interfaceName` | string | yes | Server interface name (e.g., "wg0") |
| `address` | string | yes | Server address in CIDR notation (e.g., "10.0.0.1/24") |
| `port` | number | yes | WireGuard listen port (e.g., 51820) |
| `publicKey` | string | no | Server public key. Auto-generated if omitted. |
| `privateKey` | string | no | Server private key. Auto-generated if omitted. |
| `postUp` | string | no | PostUp iptables rules |
| `postDown` | string | no | PostDown iptables rules |
| `wanAddress` | string | yes | Public IP or domain for clients to connect to |
| `supernetCidr` | string | no | Supernet CIDR for routing |
| `bridgeNetworks` | string | no | Comma-separated CIDRs for server-side LANs that clients may bridge into. Each entry becomes a checkbox on the client form (e.g. `"192.168.50.0/24, 10.10.0.0/16"`). |
| `defaultKeepAlive` | number | no | Default keepalive for clients (0-600 seconds, default: 30) |
| `comment` | string | no | Server description/comment |

**Response:**

```json
{
  "timestamp": "2025-01-01T12:00:00Z",
  "status": "success",
  "message": "Server created",
  "data": null
}
```

---

#### Fetch Server

Retrieves complete details for a specific server including status.

```
POST /api/v1/fetch-server
Content-Type: application/json
```

**Request body:**

```json
{
  "serverId": 1
}
```

**Response:**

```json
{
  "timestamp": "2025-01-01T12:00:00Z",
  "status": "success",
  "message": "Server data",
  "data": {
    "ID": 1,
    "InterfaceName": "wg0",
    "Comment": "Production VPN",
    "Address": "10.0.0.1/24",
    "Port": 51820,
    "PublicKey": "...",
    "PrivateKey": "...",
    "PostUp": "...",
    "PostDown": "...",
    "WANAddress": "vpn.example.com",
    "SupernetCidr": null,
    "DefaultKeepalive": 30,
    "AutoRestart": false,
    "IsActive": true,
    "DriftState": "ok",
    "DriftDetail": ""
  }
}
```

> `DriftState` classifies how far this host's config file and running interface are from the database: `ok`, `pending` (the file on disk differs — Deploy/start applies it), `drifted` (the running interface differs — Restart to reconcile), `never-deployed`, `unknown` (a read failed; check again), or `remote` (owned by another instance, #37). `DriftDetail` is a human-readable summary of what differs — names and counts only, never config contents or key material.

---

#### Update Server

Updates an existing WireGuard server configuration. Server must be stopped before updating.

```
PUT /api/v1/update-server
Content-Type: application/json
```

**Request body:** Same fields as Create Server, plus `serverId` field.

> **Note:** Submitting an optional field as an empty string (or omitting it from the body) will **clear** the stored value. This applies to `postUp`, `postDown`, `supernetCidr`, `bridgeNetworks`, and `defaultKeepAlive`. Always include the fields you want preserved.

**Response:**

```json
{
  "timestamp": "2025-01-01T12:00:00Z",
  "status": "success",
  "message": "Server updated",
  "data": null
}
```

---

#### Delete Server

Deletes a WireGuard server and its configuration. Server must be stopped before deletion.

```
DELETE /api/v1/delete-server
Content-Type: application/json
```

**Request body:**

```json
{
  "serverId": 1,
  "interfaceName": "wg0"
}
```

**Response:**

```json
{
  "timestamp": "2025-01-01T12:00:00Z",
  "status": "success",
  "message": "Server configuration deleted",
  "data": null
}
```

---

#### Deploy (Start) Server

Starts a WireGuard server.

```
POST /api/v1/deploy-server
Content-Type: application/json
```

**Request body:**

```json
{
  "serverId": 1,
  "interfaceName": "wg0"
}
```

**Response:**

```json
{
  "timestamp": "2025-01-01T12:00:00Z",
  "status": "success",
  "message": "Server deployed and started: wg0",
  "data": null
}
```

---

#### Stop Server

Stops a running WireGuard server.

```
POST /api/v1/stop-server
Content-Type: application/json
```

**Request body:**

```json
{
  "serverId": 1,
  "interfaceName": "wg0"
}
```

**Response:**

```json
{
  "timestamp": "2025-01-01T12:00:00Z",
  "status": "success",
  "message": "Server stopped: wg0",
  "data": null
}
```

---

#### List Clients

Returns all clients for a given server with basic details.

```
GET /api/v1/list-clients/{serverId}
```

**Response:**

```json
{
  "timestamp": "2025-01-01T12:00:00Z",
  "status": "success",
  "message": "Client list",
  "data": [
    {
      "id": 1,
      "name": "my-laptop"
    },
    {
      "id": 2,
      "name": "my-phone"
    }
  ]
}
```

---

#### Create Client

Creates a new WireGuard client on a server.

```
POST /api/v1/create-client
Content-Type: application/json
```

**Request body:**

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `serverId` | number | yes | ID of the server to create the client on |
| `name` | string | yes | Client name (alphanumeric, dots, dashes, underscores) |
| `address` | string | no | Client IP address in CIDR notation. Auto-assigned if omitted. |
| `allowedIps` | string | no | Allowed IPs for the client. Derived from server subnet if omitted. |
| `dnsServers` | string | no | DNS servers for the client, comma-delimited (max 2). Omit for no DNS. Example: `"8.8.8.8, 1.1.1.1"` |
| `fullTunnel` | boolean | no | Route all traffic through the VPN (default: `false`) |
| `keepalive` | number | no | Persistent keepalive interval in seconds (0-600). Uses server default (30) if omitted. |
| `mtu` | number | no | Tunnel MTU written to the client config (1280-9000). Omit for no `MTU` line (WireGuard default, 1420). |
| `exposedLans` | string | no | Comma-separated CIDRs of LANs reachable through this client. Added to the server's route to this peer so other clients can reach them. Requires IP forwarding + masquerade on the client host. |

**Validation:**
- Keepalive must be between 0-600 seconds (WireGuard specification)
- Client names must be alphanumeric with dots, dashes, or underscores
- Addresses must be valid CIDR notation
- Each entry in `exposedLans` must be a valid CIDR

WireGuard keys, client address, and allowed IPs are all derived automatically from the server configuration when not provided.

**Minimal example:**

```json
{
  "serverId": 1,
  "name": "my-laptop"
}
```

**Response:**

```json
{
  "timestamp": "2025-01-01T12:00:00Z",
  "status": "success",
  "message": "Client created",
  "data": {
    "config": "[Interface]\nPrivateKey = ...\nAddress = 10.0.0.2/32\n\n[Peer]\nPublicKey = ...\nEndpoint = vpn.example.com:51820\nAllowedIPs = 10.0.0.0/24\nPersistentKeepalive = 30\n"
  }
}
```

The `config` field contains the ready-to-use WireGuard client configuration file content.

---

#### Delete Client

Deletes a WireGuard client by client ID and server ID.

```
DELETE /api/v1/delete-client
Content-Type: application/json
```

**Request body:**

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `clientId` | number | yes | ID of the client to delete |
| `serverId` | number | yes | ID of the server the client belongs to |

**Example:**

```json
{
  "clientId": 5,
  "serverId": 1
}
```

**Response:**

```json
{
  "timestamp": "2025-01-01T12:00:00Z",
  "status": "success",
  "message": "Success",
  "data": null
}
```

---

#### Update Client

Updates an existing WireGuard client configuration. Changes are applied after the server is restarted.

```
PUT /api/v1/update-client
Content-Type: application/json
```

**Request body:**

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `clientId` | number | yes | Client ID |
| `serverId` | number | yes | Server ID the client belongs to |
| `name` | string | yes | Client name |
| `address` | string | yes | Client IP address in CIDR notation |
| `allowedIps` | string | yes | Allowed IPs for the client |
| `dnsServers` | string | no | DNS servers, comma-delimited |
| `fullTunnel` | boolean | no | Route all traffic through VPN |
| `keepalive` | number | no | Keepalive interval (0-600 seconds) |
| `mtu` | number | no | Client MTU (1280-9000). Omit to clear (no `MTU` line in the config). |
| `exposedLans` | string | no | Comma-separated CIDRs of LANs reachable through this client. Submit `""` to clear. |
| `publicKey` | string | yes | Client public key |
| `privateKey` | string | yes | Client private key |

**Response:**

```json
{
  "timestamp": "2025-01-01T12:00:00Z",
  "status": "success",
  "message": "Client updated. Changes will be applied after the server is restarted",
  "data": null
}
```

---

#### Get Client Config

Retrieves the WireGuard configuration file content for a client.

```
GET /api/v1/client/{serverId}/{clientId}/config
```

**Response:**

Plain text WireGuard configuration:

```
[Interface]
PrivateKey = ...
Address = 10.0.0.2/32
DNS = 8.8.8.8, 1.1.1.1

[Peer]
PublicKey = ...
Endpoint = vpn.example.com:51820
AllowedIPs = 10.0.0.0/24
PersistentKeepalive = 30
```

---

#### Get Client QR Code

Generates a QR code image for the client configuration (useful for mobile devices).

```
GET /api/v1/client/{serverId}/{clientId}/qrcode
```

**Response:**

PNG image of QR code containing the client configuration.

---

#### Download Client Config

Downloads the client configuration as a `.conf` file.

```
GET /api/v1/client/{serverId}/{clientId}/download
```

**Response:**

File download with `Content-Disposition: attachment; filename="client-name.conf"`

---

#### Restart Server

Restarts a running WireGuard server (stop, regenerate config, start). The server must be currently active.

```
POST /api/v1/restart-server
Content-Type: application/json
```

**Request body:**

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `serverId` | number | yes | ID of the server to restart |
| `interfaceName` | string | yes | Interface name of the server |

**Example:**

```json
{
  "serverId": 1,
  "interfaceName": "wg0"
}
```

**Response:**

```json
{
  "timestamp": "2025-01-01T12:00:00Z",
  "status": "success",
  "message": "Server restarted: wg0",
  "data": null
}
```

---

#### Rotate Server Keys

Gives a server a new keypair. **Every client of the server stops connecting** until it gets its new config or QR code, because client configs pin the server's public key (disabled clients included). Configs and QR codes are rendered from the database, so the next download already carries the new server key. A running server is restarted with the new key, which drops all of its tunnels; a stopped server has its on-disk config rewritten and uses the new key when it is next started. This is a separate action from client key rotation on purpose. Requiring both `serverId` and `interfaceName` to match is the API-side confirmation; the web UI additionally asks you to type the interface name.

```
POST /api/v1/rotate-server-keys
Content-Type: application/json
```

**Request body:**

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `serverId` | number | yes | ID of the server |
| `interfaceName` | string | yes | Interface name of the server (must match `serverId`) |

**Response:**

```json
{
  "timestamp": "2025-01-01T12:00:00Z",
  "status": "success",
  "message": "Server keys rotated for wg0. The server was restarted with the new key. All 12 clients of this server need their new config or QR code: their current configs no longer connect.",
  "data": null
}
```

Answers `409` when the server is owned by another instance. If the new keys were saved but the restart failed, the response is a `500` whose message says the keys **were** rotated; start the server again once the cause is fixed.

---

#### Toggle Client Enabled

Enables or disables a client without deleting it. A disabled client is removed from the server's generated config and from the running interface immediately (even when the server's auto-apply is off — disabling is treated as an access revoke; on a stopped server the on-disk config is rewritten so the peer cannot come back via an out-of-band `wg-quick up`), and its config/QR/zip download endpoints answer `409 Client is disabled` until it is re-enabled. The client row, keys and IP allocation are kept, so re-enabling restores access without re-issuing anything. Disable is not key rotation: authenticated admins still see the key material in the UI, and a previously downloaded config works again once re-enabled — rotate keys (`POST /api/v1/rotate-client-keys`) for a genuine compromise.

```
POST /api/v1/toggle-client-enabled
Content-Type: application/json
```

**Request body:**

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `clientId` | number | yes | Client ID |
| `serverId` | number | yes | Server ID the client belongs to |
| `enabled` | boolean | yes | `true` re-enables, `false` disables (a set, not a flip — safe to retry) |

**Response:**

```json
{
  "timestamp": "2025-01-01T12:00:00Z",
  "status": "success",
  "message": "Client disabled. Applied to the running server without restarting it",
  "data": null
}
```

The `message` reports the apply outcome like create/update/delete-client: applied live, applied via a full restart, or applied at the next restart (interface stopped).

---

#### Rotate Client Keys

Replaces a client's keypair in place: the client keeps its ID, IP allocation and settings, and only the keys change. The old public key is removed from the server's generated config and from the running interface immediately (even when the server's auto-apply is off — like disabling, rotation is an access revoke; on a stopped server the on-disk config is rewritten). That removal is what revokes a leaked config, so there is no config version: configs and QR codes are rendered from the database on every request, and the next download already carries the new key. Other clients' tunnels are not disturbed. The device must be given the new config or QR code. A disabled client stays disabled and simply has new keys when it is re-enabled.

```
POST /api/v1/rotate-client-keys
Content-Type: application/json
```

**Request body:**

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `clientId` | number | yes | Client ID |
| `serverId` | number | yes | Server ID the client belongs to |

**Response:**

```json
{
  "timestamp": "2025-01-01T12:00:00Z",
  "status": "success",
  "message": "Client keys rotated. The old key no longer works; other clients were not disturbed. Distribute the new config",
  "data": null
}
```

The `message` reports the apply outcome (applied live, applied via a full restart, or applied when the server is next started). If the live apply fails the response is still `200` (the new keys are saved) and the message says the old key may still be accepted. Answers `404` for an unknown client and `409` when the server is owned by another instance.

---

#### Set Client Preshared Key

Enables, regenerates or removes a client's preshared key. The key is always generated server-side; the request never carries a key value. Like key rotation, the change is applied to the running interface immediately (even when the server's auto-apply is off; on a stopped server the on-disk config is rewritten), without disturbing other clients' tunnels. The device's current config stops working within ~2-3 minutes in every case (enable, regenerate and remove), so it must be given the new config or QR code. Removing the key from a client that has none is a no-op.

```
POST /api/v1/client-psk
Content-Type: application/json
```

**Request body:**

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `clientId` | number | yes | Client ID |
| `serverId` | number | yes | Server ID the client belongs to |
| `action` | string | yes | `"generate"` (enable, or regenerate when one is set) or `"off"` (remove) |

**Response:**

```json
{
  "timestamp": "2025-01-01T12:00:00Z",
  "status": "success",
  "message": "Client preshared key set. Distribute the new config to the device: the device's current config no longer handshakes. Other clients were not disturbed",
  "data": null
}
```

The client list reports the state as `presharedKeyEnabled` (boolean) and `pskChangedAt` (RFC3339, `""` if never changed), never the key itself. If the live apply fails the response is still `200` (the change is saved) and the message says so. Answers `400` for an unknown `action`, `404` for an unknown client and `409` when the server is owned by another instance.

---

#### Toggle Auto-Restart

Enables or disables auto-apply of client changes. When enabled and the server is running, client create/update/delete is applied to the live interface with `wg syncconf` without dropping other peers' tunnels; changes to a client's `exposedLans` (which need kernel routes) fall back to a full restart. When disabled, client changes take effect at the next restart.

```
POST /api/v1/toggle-auto-restart
Content-Type: application/json
```

**Request body:**

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `serverId` | number | yes | ID of the server |
| `autoRestart` | boolean | yes | Enable or disable auto-restart |

**Example:**

```json
{
  "serverId": 1,
  "autoRestart": true
}
```

**Response:**

```json
{
  "timestamp": "2025-01-01T12:00:00Z",
  "status": "success",
  "message": "Auto-restart updated",
  "data": null
}
```

---

#### Reassign Server Ownership

Only relevant when several nullGuard instances share one database (`INSTANCE_NAME` set). Moves a server's ownership (`hosted_on`) to another instance, or clears it with `""` (the next deploy claims it). The endpoint is database-only: it never touches WireGuard on any host, so stopping the old host's live interface is a separate action taken there. Available on any instance regardless of who currently owns the row — it is the sanctioned fix for an orphaned claim (e.g. a container recreated with a different instance name).

```
POST /api/v1/reassign-server
Content-Type: application/json
```

**Request body:**

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `serverId` | number | yes | ID of the server |
| `hostedOn` | string | yes | Instance name to assign, or `""` to release ownership |

**Example:**

```json
{
  "serverId": 1,
  "hostedOn": "host-b"
}
```

---

#### Release Notes

Returns the release notes of the running version as HTML (escaped server-side), as shown in the web UI's release notes modal. For a patch release, the earlier releases of the same minor version are included. `html` is empty when the notes have no section for the running version.

```
GET /api/v1/release-notes
```

**Response:**

```json
{
  "timestamp": "2025-01-01T12:00:00Z",
  "status": "success",
  "message": "Release notes",
  "data": {
    "version": "1.6.5",
    "html": "<h4>Added</h4><ul><li>...</li></ul>",
    "unseen": false
  }
}
```

`unseen` is only ever `true` for a browser session whose admin hasn't dismissed this version's notes yet; the web UI opens the modal by itself then. Dismissing it calls `POST /api/v1/release-notes/seen`, which is session-only (bearer tokens get `401`).

---

### Error Responses

On failure, the `status` field will be `"error"` with a descriptive message:

```json
{
  "timestamp": "2025-01-01T12:00:00Z",
  "status": "error",
  "message": "Invalid data format",
  "data": null
}
```

Common HTTP status codes:
- `400` - Bad request (invalid input)
- `401` - Unauthorized (missing or invalid token)
- `405` - Method not allowed
- `500` - Internal server error

---

## Testing

Run the integration test suite against a live nullGuard instance:

```bash
cd integration-tests
./run.sh --host localhost --port 8080 --api-key <your-api-token>
```

**Options:**
- `--host` - Hostname or IP where nullGuard is running (default: `localhost`)
- `--port` - Port number (default: `8080`)
- `--api-key` - API token (required)
- `--server-name` - Custom server name for tests (default: `integration-test-<pid>`)

**Requirements:**
- `curl` and `jq` must be installed
- A running nullGuard instance with database access
- A valid API token

The test suite covers:
- Server CRUD operations (create, list, fetch, update, delete)
- Server lifecycle (deploy/start, restart, stop)
- Client CRUD operations (create, list, config/QR/download, delete)
- Bridge networks set/round-trip/clear and CIDR validation
- Client `exposedLans` accept/reject/clear
- Error cases (authentication, validation, not found)

See [integration-tests/run.sh](integration-tests/run.sh) for implementation details.

---

## Troubleshooting

### Common Issues

**"Could not find requested server" (HTTP 500)**

This error occurs when the `serverId` and `interfaceName` combination doesn't match a server in the database. Causes:
- Wrong `serverId`
- Wrong `interfaceName` (typo or case mismatch)
- Server was deleted

**Solution**: Verify the server ID and interface name using `GET /api/v1/list-servers` or `POST /api/v1/fetch-server`.

---

**"Server is active. Please stop the server before updating/deleting" (HTTP 500)**

Servers must be stopped before you can update or delete them.

**Solution**: Stop the server first using `POST /api/v1/stop-server`, then perform the update/delete operation.

---

**"server is hosted on another instance: <name>" (HTTP 409)**

Only when several nullGuard instances share one database. A WireGuard interface is a per-host kernel object, so only the instance recorded as the server's owner (`server.hosted_on`, claimed at first deploy) may deploy, start, stop, edit it or change its clients — otherwise two hosts would end up running the same keypair, or a "deleted/disabled" client would keep serving traffic on the owning host.

**Solution**: Manage the server on its owning instance (its name is in the error and shown in the server/client pickers as `name(address) — hosted on <name>`). If the owning host is gone, moved, or a container was recreated under a different name, move ownership: `POST /api/v1/reassign-server` with `{"serverId": <id>, "hostedOn": "<new-instance>"}` (or `"hostedOn": ""` to release and let the next deploy claim). This error can also appear on an instance where `INSTANCE_NAME` is unset while the rows it reads carry owners set by another instance — that mix is unsupported: set `INSTANCE_NAME` here too, or point each instance at its own database.

---

**My servers show as "hosted on …" but I never set up multi-instance**

Ownership only turns on when `INSTANCE_NAME` is set (it is unset by default). If rows in your database carry a `hosted_on` value from an earlier experiment, either set the same `INSTANCE_NAME` the claims name, or clear the claims with `POST /api/v1/reassign-server` (`"hostedOn": ""`) for each server.

---

**"Server is not currently active" (HTTP 400)**

The `restart-server` endpoint requires the server to be running.

**Solution**: If the server is stopped, use `deploy-server` instead to start it.

---

**Client changes not taking effect**

When you create, update, or delete a client, the change is saved to the database. It reaches the running interface right away only if the server's **Auto-apply** toggle is on; otherwise it takes effect at the next restart.

**Solution**: Turn on Auto-apply for the server (web UI or `POST /api/v1/toggle-auto-restart`), or restart the server using `POST /api/v1/restart-server`.

---

**After updating nullGuard, clients connect but no traffic gets through**

This happens when the nullGuard container is attached to more than one Docker network. Each time the container is created (for example after pulling a new image), Docker can assign the interface names `eth0` and `eth1` in a different order. The server's PostUp/PostDown rules store the interface name from when the server was created, e.g. `-o eth0`. When the main network comes up under the other name, the masquerade rule no longer matches: clients still connect, but traffic through the server gets no replies. A cold start only changes the order again, so it may or may not help.

**Solution**: Masquerade by the VPN subnet instead of an interface name, so the rule works whatever the interfaces are called:

1. Stop the server.
2. In the server's PostUp and PostDown, replace `-o eth0` in the `MASQUERADE` lines with `-s <VPN subnet>`, for example:
   ```
   PostUp = iptables -t nat -A POSTROUTING -s 10.252.0.0/24 -j MASQUERADE
   PostDown = iptables -t nat -D POSTROUTING -s 10.252.0.0/24 -j MASQUERADE
   ```
3. Start the server again.

Containers on a single network are not affected.

---

**"Public and Private keys cannot be empty" (HTTP 400)**

This occurs when creating/updating a server and the keys are missing or whitespace-only.

**Solution**: Either provide valid keys or omit them entirely to use auto-generation (for creation only).

---

## Development

### Building from Source

**Requirements:**
- Go 1.21 or later
- MySQL/MariaDB database
- WireGuard tools (`wg`, `wg-quick`)

**Build:**

```bash
git clone https://github.com/nullata/nullguard.git
cd nullguard
go build -o nullguard cmd/nullguard/main.go
```

**Run:**

```bash
./nullguard
```

Make sure to configure environment variables (see [Environment Variables](#environment-variables)) before running.

### Running Tests

Integration tests require a running instance:

```bash
# Start nullGuard
docker compose up -d

# Create an API token via the web UI
# Then run tests
cd integration-tests
./run.sh --host localhost --port 8080 --api-key <token>
```

---

## License

This project is licensed under the **Elastic License 2.0** - see the [LICENSE](LICENSE) file for details.

Copyright 2026 nullata

Included 3rd party licenses: [FontAwesome](static/fontawesome-free-7.1.0-web/LICENSE.txt)
