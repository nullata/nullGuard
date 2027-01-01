# Release notes

All notable changes to nullGuard are documented here.

## [1.6.9] - 2027-01-01

Headline: one dark-mode fix — the preshared-key status on the client page is legible again.

### Fixed
- **Preshared-key status was dark-on-dark** ([#49](../../issues/49)): the `Off` / `Enabled` line and its padlock icon on the client edit page were nearly invisible in dark mode. The line uses Bootstrap's `form-control-plaintext`, which pins the light theme's body text colour (`#212529`); nullGuard's dark theme sets its own colour variables and never touches Bootstrap's, so this one element kept its light-theme colour on a dark panel. It now carries Bootstrap's `text-reset` class and inherits the theme text colour instead. Both states — open padlock `Off` and closed padlock `Enabled` — were affected, and both are fixed; verified in a browser at both themes (dark now resolves to the theme's light text, light mode is byte-identical to before). Web UI styling only — no icon, wording or layout change.

## [1.6.8] - 2026-12-19

Headline: housekeeping — the bundled icon library no longer ships 37 MB of dead weight, the server config section gets an edit icon, and GitHub releases are now cut automatically.

### Added
- **Automatic GitHub releases** ([#48](../../issues/48)): when a VERSION change publishes a new Docker image, CI now also tags the commit and creates the GitHub release — body is that version's section of `docs/RELEASE-NOTES.md`, plus the image tags and a changelog compare link. Skipped on the weekly image rebuild, and a no-op if the release already exists, so re-runs are safe. If the notes have no section for the version, the job fails instead of publishing an empty release.

### Changed
- **Slimmed the bundled Font Awesome package** ([#46](../../issues/46)): the app only uses the CSS webfont path (`css/all.min.css` + the four `webfonts/*.woff2` files), but the full package (~38 MB, 5,685 files) shipped alongside it — `js/`, `metadata/`, `scss/`, `sprites/`, `svgs/` and the unused css variants. Those are now deleted; the bundle is ~320 KB / 6 files. No visual or functional change.
- **Server page**: the "Edit Configuration" header now has a pencil icon in front of it, matching the icon style used on the rest of the UI.

## [1.6.7] - 2026-12-16

Headline: polish — the PSK lock button now hovers like its neighbors, and the README has a screenshot gallery.

### Fixed
- **PSK lock button missed its hover color** on the clients page: every client action button (download, delete, QR, rotate, disable) gets a colored icon and border on hover, but the preshared-key button kept the neutral base styling — it was the only one without a hover rule. It now hovers purple, distinct from the existing gray/green/red/cyan/yellow set. Web UI styling only.

### Changed
- **README**: new screenshots section with a gallery of nine UI screenshots (servers, clients, QR codes, create forms, dark mode), and a rewritten intro covering multi-instance operation, config drift detection and one-click key rotation.

## [1.6.6] - 2026-12-10

Headline: clients can get an optional preshared key and an optional MTU.

### Added
- **Per-client preshared keys (PSK)** ([#44](../../issues/44)): each client card gains a lock button with a three-way choice — **enable**, **regenerate**, or **disable**. A PSK is a 32-byte secret generated server-side (never user-supplied) mixed into every handshake (Noise IKpsk2), so a peer without it never completes a handshake and its port looks closed to a scanner. The same value lands in the server's `[Peer]` block and in that client's own `.conf`/QR code, which nullGuard renders as before — no other file format changes. It is **opt-in per client**: servers and clients that never touch the button behave exactly as they did.
  - The API endpoint is `POST /api/v1/client-psk` with `{clientId, serverId, action}`, where `action` is `"generate"` or `"off"`. Like key rotation (#39) and enable/disable (1.6.1), the change applies **live even with auto-apply off**, via `wg syncconf`, without disturbing other clients' tunnels; on a stopped server the on-disk `<iface>.conf` is rewritten so a later `wg-quick up` cannot come up without the key.
  - **The device needs its new config.** Enable or regenerate means the device's existing config no longer handshakes — it keeps retrying silently, and existing sessions keep passing traffic for roughly 2–3 minutes (until the next rekey) before dropping. Disable breaks the device just as much, in the other direction. The UI shows a **Redistribute config** badge for 24 hours after any PSK change, and offers the new QR code straight after a generate.
  - `wg syncconf` cannot *remove* a PSK (an omitted line means "keep the old value"), so clearing a key runs an explicit `wg set <iface> peer <pub> preshared-key /dev/null`. The PSK value never appears on the command line — only the public key does — and never in the logs, the drift summary, or any API response: the client list carries a boolean (`presharedKeyEnabled`) and a timestamp (`pskChangedAt`), never the key. Clearing a key on a client that never had one is a no-op: nothing is written and no "redistribute config" warning appears.
  - The client edit page shows whether a PSK is set, with an info tooltip explaining that every PSK change needs the new config on the device.
  - Tool output is scrubbed before it reaches the logs or an API error. `wg` echoes back the config token it choked on, quoting it as `` `value' ``, so a malformed key in a tampered database row could otherwise land in a log line. Redaction is value-agnostic (it covers anything a future message shape might echo), and it keeps multi-line output from being blanked, so the failure reason stays readable.
  - Schema: two new nullable columns, `client.preshared_key` and `client.psk_changed_at`, added automatically at startup (AutoMigrate). Additive only.
- **Optional per-client MTU** ([#44](../../issues/44)): a new MTU field on the client create/edit pages (and `mtu` on `create-client`/`update-client`, 1280–9000). Leave it empty and nothing changes: no `MTU =` line goes into the config, same as an empty DNS field. Set it (e.g. 1412 for PPPoE, 1280 for mobile data or nested VPNs) and the client's `.conf`/QR carries `MTU = <value>` in `[Interface]`, so it survives re-downloads instead of being a hand edit. Like `dnsServers`, an `update-client` call that omits `mtu` clears it. Schema: one new nullable column, `client.mtu` (AutoMigrate).
- **Downgrade note:** nullGuard 1.6.5 and older do not know how to clear a live PSK. If you disable a PSK on 1.6.6 and later roll back, the running interface keeps the stale key until the next server restart. Restart the server (or redeploy it) before downgrading if you have cleared any PSKs.

## [1.6.5] - 2026-12-09

Headline: when a server's config on disk or the running interface drifts away from the database, the server page says so.

### Added
- **Config drift detection** ([#42](../../issues/42)): the database is nullGuard's single source of intent — the `<iface>.conf` on disk and the running interface are derived artifacts. Until now divergence was invisible: a client edited with auto-apply off sat unapplied, and an out-of-band `wg set` or hand-edit could leave the live server serving a different config with no sign in the UI. The server page now shows a badge on the Deploy/Stop/Restart row, refreshed by the existing 30-second status poll:
  - **Pending changes** (amber): the config file on disk no longer matches what the database would render — a client edited while auto-apply is off, a hand-edited conf, or a conf whose permissions are looser than `0600`. The tooltip says whether the running interface already matches, so a cosmetic file-only difference never baits you into a tunnel-dropping restart.
  - **Drifted** (red): the running interface itself differs from the database — a peer missing or added out-of-band, changed routed addresses (an in-subnet `/32` hand-move included), keepalive mismatch, a **preshared key nullGuard never set**, a different private key, or a different listen port. All of this comes from one `wg show <iface> dump` snapshot.
  - No badge for never-deployed servers or servers owned by another instance (#37); a read failure shows **Unknown** rather than claiming all is clean.
  - The tooltip describes findings by client name and count — it never shows config contents, private keys, or preshared key values. The fix is always the existing **Deploy/Restart** button: reconciliation stays one-directional (push the database outward), nullGuard never imports hand-edits back in, and there is no new endpoint to invoke.
  - API: `POST /api/v1/fetch-server` responses gain `DriftState` (`ok`/`pending`/`drifted`/`never-deployed`/`unknown`/`remote`) and `DriftDetail`. Additive only. No schema changes.
- **Server config files are now written atomically**: each `<iface>.conf` write goes to a temp file and is renamed into place, so a deploy never leaves a half-written config that an out-of-band `wg-quick up` could load. The write also tightens a pre-existing file's mode to `0600` — a config holding a private key can no longer linger world-readable because someone created it by hand first.

## [1.6.4] - 2026-12-08

Headline: rotate a client's or a server's WireGuard keys with one click.

### Added
- **Client key rotation** ([#39](../../issues/39)): each client card has a key button; the API endpoint is `POST /api/v1/rotate-client-keys` with `{clientId, serverId}`. The client gets a new keypair **in place**: same client, same IP, same settings (DNS, keepalive, full-tunnel, exposed LANs). Only the keys change, so scripts and firewall rules that refer to the client keep working. The old key stops working right away: like disable (1.6.1), rotation applies live even with auto-apply off, via `wg syncconf` without disturbing anyone else's tunnel, and on a stopped server the on-disk `<iface>.conf` is rewritten so an out-of-band `wg-quick up` cannot re-admit the old key. After rotating, the UI offers the new QR code; the device needs the new config. Downloads and QR codes always reflect the current keys, so there is nothing else to invalidate. A disabled client gets new keys and stays disabled. This is the answer to a lost or compromised device: unlike disable, a previously downloaded config never works again.
- **Server key rotation** ([#39](../../issues/39)): **Rotate server keys** on the server page; the API endpoint is `POST /api/v1/rotate-server-keys` with `{serverId, interfaceName}` (both must match, like deploy/stop/restart). This gives the server a new keypair, and **every client of that server needs its new config**, because client configs contain the server's public key. The UI therefore asks you to type the interface name to confirm, and the response says how many clients are affected. A running server is restarted with the new key (all of its tunnels drop until the clients have their new configs); a stopped server uses the new key at its next start. If the new keys were saved but the restart failed, the response is a `500` that says the keys **were** rotated. Hidden for servers hosted on another instance (#37).
- Schema: new nullable `key_rotated_at` column on `client` and `server`, added automatically at startup (AutoMigrate). The client list JSON carries it as `keyRotatedAt`, shown on hover over the key button. Additive only.

### Fixed
- The page could no longer scroll after a dialog that opens another dialog (a confirmation followed by its result or an error), e.g. after deleting a client failed. The second dialog now releases the scroll lock left by the first.

## [1.6.3] - 2026-12-07

Headline: several nullGuard instances can now share one database — each server belongs to one host. (1.6.2 was never published separately, so this release ships both: the searchable server picker below under 1.6.2, and multi-host ownership here.)

### Added
- **Server host ownership** ([#37](../../issues/37)) — **opt-in, off by default**: when SEVERAL nullGuard instances share ONE database, each server row records the instance that deploys it (`server.hosted_on`), and only that instance may deploy / start / stop / edit / delete it — from the UI, the API, auto-start, and the client mutations that push peers to it. Try to manage a server hosted elsewhere and every path answers `409` naming the owning instance instead of building a second, silently-diverging keypair for the same tunnel. A single-instance install sees **no behavior change**: set `INSTANCE_NAME` (`.env`) on each instance to activate ownership; unset (the default) keeps everything exactly as before. `INSTANCE_NAME=auto` uses the OS hostname — in Docker prefer a stable name, as the container hostname is a container ID that changes on every recreate. On startup an instance adopts the servers whose interfaces are genuinely live on it: an unclaimed row is claimed atomically (the first instance to boot wins the race, the others skip), and a foreign-owned row is re-adopted only when the running interface provably matches that row's keypair (`wg show <iface> private-key` compared to the stored key) — a leftover or hand-made `wg0` can never steal another host's row. Auto-start gained the same rule, closing the two-host boot race where both hosts `wg-quick up` the same keypair. The claim is a column-scoped, owner-conditioned write, so a host holding a stale copy of the row can never un-claim or clobber another host's ownership. Deploying an unclaimed server claims it for the deploying instance; if that deploy then fails before the interface comes up, the fresh claim is released so another host can try.
- **`POST /api/v1/reassign-server`** ([#37](../../issues/37)): the sanctioned way to move a server between hosts — `{"serverId": 4, "hostedOn": "edge-router"}`, or `"hostedOn": ""` to release ownership for the next deploy to claim. It rewrites the owner column only and never touches WireGuard: if the interface is still running on THIS instance it answers `409` ("stop it before reassigning"), and when the previous owner is a remote host it warns that the old host must be stopped there, since both hosts running the same keypair breaks the tunnel. Requires `INSTANCE_NAME`.
- **UI for hosted servers**: servers owned by another instance show a red **Remote** badge on the server page, are labelled `wg1(10.1.0.1/24) — hosted on host-b` in every server picker, and their deploy / stop / restart / delete / edit controls are hidden (client create/edit still works, and a mutation there explains the `409`). `fetch-server` responses carry `IsLocal`, and server lists carry `hostedOn` — additive fields, nothing existing changes.

## [1.6.2] - 2026-12-06

Headline: the server picker filters as you type. (Never released separately — folded into 1.6.3 below.)

### Added
- **Searchable server select** ([#36](../../issues/36)): on the Server, Clients and Create Client pages, the **Select Server** dropdown is now type-to-filter — focus it and type anywhere in the name or the address (case-insensitive substring: `chalet` or `10.13` both narrow to `wg-chalet(10.13.0.1/24)`), Arrow keys move the highlight, Enter picks, Escape restores the previous choice. The underlying `<select>` is kept as the source of truth rather than replaced, so every page's existing behavior is unchanged; the Update Client page still shows its server read-only, as before. Keyboard-only usable, screen readers see a standard combobox pattern (ARIA listbox, re-pointed label), touch-friendly, styled for both themes. Web UI only — no API or schema changes.

## [1.6.1] - 2026-12-06

Headline: enable or disable a client without deleting it.

### Added
- **Enable/disable clients** ([#22](../../issues/22)): each client card in the web UI has a toggle; the API endpoint is `POST /api/v1/toggle-client-enabled` with `{serverId, clientId, enabled}` (a set, not a flip — safe to retry; a missing `enabled` field is rejected with `400`, never a silent disable). A disabled client is removed from the server's generated config, and — via the live peer apply (1.6.0) — from the running interface immediately, without disturbing anyone else's tunnel; its config/QR/zip download endpoints answer `409` until it is re-enabled. The row, keys and IP allocation are kept: re-enabling restores access without re-issuing anything (note this means a previously downloaded config works again the moment you re-enable — rotate keys instead if the device itself is compromised). Unlike create/update/delete, **disabling applies live even with auto-apply off**: revoking access never waits for a restart, and on a stopped server the on-disk `<iface>.conf` is rewritten immediately so an out-of-band `wg-quick up` cannot re-admit the revoked peer. A disabled client with an exposed LAN falls back to the full restart path (removing those routes needs `wg-quick`). Note: disable revokes tunnel access and blocks downloads, but the client list and edit page still show the key material to authenticated admins — for a compromised device, rotate keys rather than only disabling. Schema: new nullable `client.disabled_at` column, added automatically at startup (AutoMigrate); a `Disabled` badge shows on disabled rows in the client list.

## [1.6.0] - 2026-12-03

Headline: client changes apply to a running server without dropping anyone's tunnel.

### Added
- **Live peer apply via `wg syncconf`** ([#23](../../issues/23)): with a server's auto-apply toggle on (the existing `autoRestart` flag, now labelled "Auto-apply client changes" in the UI) and the server running, client create/update/delete is pushed to the live interface with `wg syncconf`. Peers are added, updated and removed atomically; existing handshakes, addresses and iptables state are untouched, so other users' tunnels stay up. Previously auto-restart ran a full `wg-quick down`/`up` on every client change, dropping every tunnel on the server. The whole apply runs under the per-interface lock (#14/#18) and re-checks the server row and its running state inside it. It falls back to the full restart when (a) out-of-subnet AllowedIPs change (a client's `exposedLans` added/removed — those need kernel routes only `wg-quick` manages), (b) the live peer state can't be read, or (c) `wg syncconf` itself fails ([#27](../../issues/27)). With auto-apply off, or the server stopped, changes take effect at the next restart as before.
- **Release notes in the web UI** ([#30](../../issues/30)): after an upgrade, each admin sees the new version's notes once in a modal; the **Release notes** link in the footer reopens them any time. The notes ship in the image (`docs/RELEASE-NOTES.md`). Backed by `GET /api/v1/release-notes` and the session-only `POST /api/v1/release-notes/seen`.

### Changed
- **API behaviour of `create-client`, `update-client` and `delete-client`** (status codes and response shape unchanged):
  - The request now **waits for the apply**: milliseconds for a live sync, seconds when it falls back to a full restart (including `PostUp`). Previously the restart ran in the background and the response returned at once.
  - The `message` now describes the outcome (applied live / applied via a full restart / applied at next restart / apply failed). **`delete-client` no longer returns `"Success"`** — scripts that match on message text must be updated.
  - An apply failure is reported in `message` while `status` stays `success` / HTTP 200: the database change is committed either way.
- **`toggle-auto-restart` semantics**: same endpoint and field, but "on" now means "sync live, restart only when routes change" rather than "restart on every client change".
- **The database is the source of truth for live peers**: peers added out-of-band with `wg set` (and out-of-band listen-port changes) are reverted by the next apply.
- **Schema:** new nullable `admin.last_seen_release_notes` column, added automatically at startup (AutoMigrate). Existing admins see the 1.6.0 notes once after upgrading.
- Non-Docker hosts need `wg syncconf` (wireguard-tools from mid-2019 or later). The Docker image build now fails if the bundled `wg` lacks it.

### Fixed
- **Servers with an exposed-LAN client restarted on every client change** ([#24](../../issues/24)): `wg show dump` separates a peer's allowed IPs with commas, but the route check split them on whitespace, so any multi-CIDR peer looked like a changed route and every apply took the full-restart path. Allowed IPs are now split on commas; test fixtures use the real dump format.
- **Duplicated "Client created" in the create-client response** ([#25](../../issues/25)) when the change was not applied live.
- **Misleading apply-failure message** ([#26](../../issues/26)): it suggested the server might be stopped, which can't cause that error; it now points to the server logs.
- **Opening Create Server could shut nullGuard down** ([#31](../../issues/31)): with `WG_SERVER_DEFAULT_PORT` or `WG_SERVER_DEFAULT_KEEPALIVE` unset or not a number, the page made the whole process exit, taking the UI and API down for everyone until a restart. Both are optional: an unset or invalid value now logs a warning and uses the default (`51820` and `30`, as in `docker-compose.yml`).
- Corrected comments/test fixtures that described `wg show dump` header rows wireguard-tools doesn't emit, and dropped an unneeded `wg-quick strip` check from the Docker build ([#28](../../issues/28)).

## [1.5.0] - 2026-10-02

Bug-fix release: nine fixes from the security/robustness review plus a first real test suite. No new features, no schema changes.

### Fixed
- **Deleting or updating a server raced a concurrent deploy (TOCTOU)** ([#18](../../issues/18)): `delete-server` and `update-server` checked whether the interface was inactive, then cascaded the client/row deletion and removed `<iface>.conf` — all outside the per-interface lock added for #14. A deploy landing inside that window started the interface while the delete/update proceeded, leaving a live `wg-quick` interface with its config file deleted underneath it, or (on delete) a running kernel interface whose database row is gone, so stop/restart via the UI no longer works. Both operations now run check + mutation as one locked critical section (`DeleteServerIfInactiveLocked` / `UpdateServerIfInactiveLocked`), and a concurrent deploy/update against a running interface is refused. **API behavior change:** the "please stop the server first" rejection on these two endpoints now answers `400` instead of `500` (consistent with stop/restart's existing 400; response message unchanged).
- **Newline injection into generated WireGuard configs** ([#19](../../issues/19)): `GenerateServerConfig` writes the server `Comment` and key fields verbatim into `<iface>.conf`, which `wg-quick` executes as root — a `Comment` (or key) containing a newline injected live directive lines such as `PostUp = <cmd>`. `Validate` now rejects CR/LF in `Comment` and in server/client key pairs (client names were already restricted). `PostUp`/`PostDown` intentionally keep multi-line support: commands are their purpose, and the built-in default template is itself multi-line. Config-integrity hardening — anyone who could set `Comment` could already set `PostUp`.
- **Missing `serverId` in destructive request bodies panicked the server** ([#21](../../issues/21)): `ValidateDeployData` returned `(nil, nil)` when `serverId` was omitted or non-positive, and the deploy/restart/stop/delete handlers dereferenced it unconditionally — any bearer-token holder could panic a request with e.g. `{"interfaceName":"wg0"}` and no id. A missing/zero/negative id is now a clean `400 Server id is required`.
- **`GetSubnetBaseCIDR` panicked on malformed CIDRs** ([#22](../../issues/22)): its own error branch dereferenced the `nil` `*ipNet` that `net.ParseCIDR` returns on failure — crashing on the path meant to report the error. Now returns the zero `net.IPNet{}`; all callers already handled the error.
- **Revoked API tokens could be silently revived** ([#16](../../issues/16)): every authenticated API call finished with a full-row `DB.Save` of the token record to write `last_used_at`/`last_used_ip`. If a revoke landed between the token load and that save, the stale struct wrote `revoked_at` back to `NULL` — the token was alive again while the UI still showed it revoked. The last-used write is now a scoped `UpdateColumns` of the two columns, guarded with `WHERE revoked_at IS NULL`, so it can neither touch `revoked_at` nor write anything at all to a revoked row. Note: tokens that were already revived by the old bug stay valid after this fix — re-revoke them after upgrading.
- **Token revoke returned success when nothing was revoked** ([#13](../../issues/13)): `RevokeApiToken` returned `database.DB.Error` on the no-rows path — which GORM leaves `nil` after `RowsAffected == 0` — so revoking a nonexistent token id, or another admin's token, answered `200` with nothing revoked. It now returns `gorm.ErrRecordNotFound`, and the revoke endpoint answers `404 Token not found`.
- **Concurrent server restarts raced on `wg-quick` down/up** ([#14](../../issues/14)): `AutoRestartIfEnabled` ran as an unguarded goroutine off every client create/update/delete, with a check-then-act gap, while manual deploy/stop/restart did the same from HTTP handlers. Rapid client mutations (or an admin restart colliding with auto-restart) could interleave `wg-quick down`/`up` on one interface: "already exists" start failures, `PostUp`/`PostDown` iptables rules applied twice, and raced writes to `<iface>.conf`. All interface lifecycle operations — deploy, stop, restart, auto-restart, auto-start — now run under a per-interface mutex, with the active-state check inside the lock. The HTTP contract is unchanged ("Server is not currently active" still answers 400). Related follow-up filed as [#18](../../issues/18).
- **Generated server configs no longer set `SaveConfig = true`** ([#15](../../issues/15)): with `SaveConfig` on, `wg-quick down` persisted runtime interface state — including peers added out-of-band with `wg set`, and any PSKs — back into `<iface>.conf` on disk, quietly diverging from the database. **Behavior change:** manually-added `wg set` peers no longer survive a `wg-quick down`. The database is the single source of truth; persistent peers belong in nullGuard as clients. All app-driven flows are unaffected (they regenerate the conf before every start).
- **Client-IP audit fields were spoofable; IPv6 addresses were mangled** ([#17](../../issues/17)): `GetClientIP` trusted `X-Forwarded-For`/`X-Real-IP` unconditionally, so anyone who could reach the port directly could set arbitrary `CreatedByIP`/`LastUsedIP` values on API tokens. Forwarded headers are now honored only when the TCP peer matches the new `TRUSTED_PROXIES` env var (comma-separated CIDRs/IPs; default empty = never trust, the real connection IP is always recorded). Behind a reverse proxy, set `TRUSTED_PROXIES` (e.g. `127.0.0.1/32`) after upgrading or recorded IPs become the proxy's address. In the same function, port stripping on `RemoteAddr` switched to `net.SplitHostPort`, fixing IPv6 (`[::1]:1234` previously yielded `[::1]` with brackets).

### Added
- **`TRUSTED_PROXIES` environment variable**: comma-separated CIDRs or bare IPs of reverse proxies allowed to set `X-Forwarded-For`/`X-Real-IP`. Empty (the default) ignores forwarded headers entirely. Documented in the README env table and `.env.example`.
- **Go test suite** (first one): reusable in-memory-SQLite test infrastructure (`internal/testutil`, mirroring the production single-connection SQLite config) plus regression tests for every fix in this release. Coverage spans the auth gate end-to-end: the real router rejects unauthenticated traffic on all protected routes (and the session-only token self-management endpoints reject bearer auth), middleware 401-vs-redirect behavior and cookie flags, admin/token lifecycle, server/client validation tables (15-char interface limit, CIDR/IP/CSV parsing, keepalive bounds, uniqueness), the 1 MB request-body cap, `wg show dump` peer parsing behind a stubbable exec seam (3-minute freshness threshold), subnet address allocation, client config/zip/QR golden output, and the update field contract (empty/omitted optional fields clear). `go vet ./...` and `go test -race ./...` run on every push/PR via GitHub Actions. Key invariants were mutation-checked: the fix deliberately reverted, the corresponding test observed to fail. Test-only note: bcrypt cost is a package var (production 14; tests run at `MinCost`).

## [1.4.2] - 2026-09-18

### Fixed
- **Client search filter wiped by the 5s background refresh**: typing a query in the "Search clients" box filtered the list correctly, but each 5-second poll of `/api/v1/load-clients` rebuilt `#clientList` from scratch and only re-applied the sort — the search lived solely in the input event handler, so within seconds the full, unfiltered list was back despite the query still being in the box. The filter logic is now extracted into an `applyClientSearch()` function that `loadServerClients()` calls after `sortClientList()` on every (re)load, so the active query survives the refresh cycle. Two side effects, both improvements: switching servers now keeps the current query and filters the newly loaded list, and an empty response while searching shows "No clients found." instead of the static "No clients configured." message. ([#12](../../issues/12))

## [1.4.1] - 2026-08-30

### Fixed
- **"Server is running" but stop/restart failed with `/etc/wireguard/<iface>.conf' does not exist`**: after a container recreation (e.g. `docker compose up -d` picking up an image or config change), `/etc/wireguard/` — which lived only in the container's writable layer — was wiped, while the kernel WireGuard interface could remain up and continue serving handshakes. `StopServer` now regenerates the missing `.conf` from the database before invoking `wg-quick down`, and if `wg-quick` still fails while the kernel interface is up, falls back to `ip link delete <iface>` so the operator is no longer stuck with a phantom-running server. The fallback path skips PostDown iptables cleanup, which will linger until the next Start.
- **`wg-quick down` looking in the wrong directory**: `StopServer` invoked `wg-quick down <iface>`, and with only an interface name `wg-quick` always resolves to its compiled-in default `/etc/wireguard/<iface>.conf` — regardless of `WG_SERVER_CONF_PATH`. Deployments that write configs elsewhere (e.g. the default `./`) hit this on the first stop after startup, until `StartServer` — which already passes the full path — rewrote state to match. `StopServer` now passes the full config path too, so both up and down sides stay symmetric.
- **`IsServerActive` false positives**: server status was computed by running `wg show` and doing a `strings.Contains` on the full output, so a peer comment/public key or a sibling interface name (`wg0` matching inside `wg01`) could report the wrong server as running. It now shells out to `wg show interfaces` and does an exact whitespace-field match against the interface name.

### Changed
- `docker-compose.yml` mounts a named `wg_conf` volume at `/etc/wireguard` so WireGuard server configs survive container recreation. The SQLite alternative is now a single `- sqlite_data:/data` line under the existing `volumes:` block (plus uncommenting `sqlite_data:` at the top level) instead of a separate `volumes:` section.

### Removed
- **`WG_SERVER_DEFAULT_CONF_PATH` environment variable**: dropped from `docker-compose.yml`, `.env.example`, and the Docker Hub README. It was never read by the application — no `config.GetEnv` call referenced it — so setting it had no effect. `WG_SERVER_CONF_PATH` remains the single knob for where server `.conf` files are written.

## [1.4.0] - 2026-08-27

### Added
- **PostgreSQL support**: setting `DB_TYPE=postgres` runs nullGuard against a PostgreSQL server, using the same `DB_HOST`, `DB_PORT`, `DB_NAME`, `DB_USER`, and `DB_PASS` variables as MySQL. TLS behavior is controlled by a new `DB_SSLMODE` variable (default `disable`). Backed by `gorm.io/driver/postgres`, so the `CGO_ENABLED=0` container build is unaffected.
- **`DB_SSLMODE` environment variable** (PostgreSQL only): selects the Postgres TLS mode (e.g. `disable`, `require`); defaults to `disable`, so existing MySQL/SQLite deployments are unaffected.
- **Version in the page footer**: every page footer now shows the current version (e.g. `nullata/nullGuard v1.4.0`), read at startup from the `VERSION` file at the working directory — the same file the image builder tags the container with. If the file is missing, the version is omitted rather than shown as a placeholder. The `Dockerfile` copies `VERSION` into the image so the footer is populated in container deployments.

### Changed
- `Client.FullTunnel` no longer carries the MySQL-specific `tinyint(1)` column type override — GORM now maps the `bool` field per-dialect (`TINYINT(1)` on MySQL, `BOOLEAN` on PostgreSQL/SQLite), which is required for `AutoMigrate` to succeed on PostgreSQL. Stored values are unchanged on MySQL (`tinyint(1)`) and SQLite.
- `.env.example` now documents `DB_TYPE` (explicit `mysql` default) and the new `DB_SSLMODE` variable.
- `docker-compose.yml` gains a commented `postgres:16-alpine` service example with a `postgres_data` named volume, mirroring the existing SQLite alternative block.

## [1.3.1] - 2026-08-26

### Added
- **Persistent client-list sort**: the "Sort by" selection on the client list is now remembered per browser via `localStorage` (`clientSort` key) and restored on page load. Only the four known sort values (`address`, `name`, `active`, `traffic`) are honored, so a tampered or stale value silently falls back to the default. ([#11](../../issues/11))

### Changed
- The Address CIDR option in the `#sortClient` `<select>` no longer carries a hard-coded `selected` attribute — the initial value now comes from `localStorage`, falling back to Address CIDR when nothing is stored.
- `.dockerignore` excludes local agent working directories (`.claude`, `.codex`) so they never end up in the build context.

## [1.3.0] - 2026-07-16

### Added
- **SQLite support**: setting `DB_TYPE=sqlite` runs nullGuard against a file-based database, with no MySQL/MariaDB server to install or maintain. The file path comes from `DATABASE_URL` (default `nullguard.db` in the working directory) and both the file and its tables are created automatically on first run. Backed by the pure-Go `glebarez/sqlite` driver, so the `CGO_ENABLED=0` container build is unaffected.
- **`DB_TYPE` environment variable**: selects the database backend, `mysql` (default) or `sqlite`. Existing deployments need no changes — omitting it preserves the previous MySQL behavior, where `DB_HOST`, `DB_PORT`, `DB_NAME`, `DB_USER`, and `DB_PASS` remain required and are validated at startup.
- **SQLite deployment example in `docker-compose.yml`**: commented-out `DB_TYPE`/`DATABASE_URL` settings and a `sqlite_data:/data` named volume, so the database file survives container restarts and removals. Switching backends is a matter of swapping which block is commented.

### Changed
- Connection pooling is now chosen per backend. SQLite is capped at a single open connection, since it permits only one writer and additional connections surface as "database is locked" errors. MySQL keeps the existing pool unchanged (10 idle, 100 open, 5 minute idle timeout, 30 minute lifetime).
- The startup log line now names the active backend: `Database connection established using mysql|sqlite`.
- Upgraded GORM to v1.30.0 (from v1.25.12). `gorm.io/driver/mysql` stays at v1.5.7, and `go-sql-driver/mysql` and `joho/godotenv` are now direct dependencies. Existing MySQL schemas migrate unchanged.
- The README and the Docker Hub README now document both database backends, each with its own Docker Compose example.
- `.gitignore` and `.dockerignore` exclude local SQLite database files (`*.db`) and agent working directories.

### Fixed
- The Docker Hub README listed the web port variable as `NULLGUARD_PORT`; the variable the application actually reads is `SERVER_PORT`.

## [1.2.2] - 2026-05-03

### Added
- **Last handshake age per client**: each client card now shows "last handshake Ns ago" (auto-scaling to s/m/h/d, or "never") immediately before the upload/download counters, refreshed on the existing 5s poll. ([#10](../../issues/10))
- **Client list sort options**: a "Sort by" select next to the search input lets users order clients by Address CIDR (default, IPv4-numeric so `10.0.0.2` precedes `10.0.0.10`), Name (locale-aware ascending), Active first (connected peers first, tie-broken by most-recent handshake), or Most traffic (descending by `transferRx + transferTx`). Sort is reapplied after each background poll. ([#11](../../issues/11))

### Changed
- The `/api/v1/load-clients` JSON response now includes a `lastHandshake` field (unix seconds, `0` if no handshake has occurred), parsed from the existing `wg show … dump` output and surfaced through `PeerStatus`. ([#10](../../issues/10))

### Fixed
- Corrected the `for` attribute on the "Search clients" label, which previously pointed at `serverSelect` instead of `searchClient`. ([#11](../../issues/11))

