# Tapo Power Alert

A small Go service that watches a Tapo P110 smart plug and sends a push notification when your dryer finishes. Builds to a **fully static `linux/arm64` binary** so it can run on an unrooted Samsung Galaxy S8 (or similar) from Termux — no Bun/glibc required.

## Quick start (Termux on Android)

### What you need

- A **Tapo P110** on the dryer's power, reachable on your LAN (phone on the same Wi‑Fi)
- **[Termux](https://termux.dev)** on the phone
- The **[ntfy](https://ntfy.sh)** app on each phone that should get alerts

### 1. Build on a computer

```bash
git clone <your-repo-url>
cd tapo-power-alert
make build-arm64
# → dist/tapo-power-alert-linux-arm64  (statically linked)
```

Or locally for the machine you're on:

```bash
make build    # → dist/tapo-power-alert
make test
```

### 2. Configure

```bash
cp .env.example .env
# edit .env — same variable names as before
```

```bash
TAPO_EMAIL=you@example.com
TAPO_PASSWORD=your_tapo_password
TAPO_DEVICE_IP=192.168.1.100
NTFY_TOPIC=dryer-finished-xK9m2pQ
```

Optional Android-friendly knobs (safe to omit — defaults work on Termux):

```bash
DNS_SERVER=1.1.1.1:53   # used when the OS has no /etc/resolv.conf
# ENV_FILE=/data/data/com.termux/files/home/tapo/.env
```

### 3. Copy to the phone

From your computer (USB, `scp`, syncthing, etc.):

```bash
# example: scp over Wi‑Fi / USB networking
scp dist/tapo-power-alert-linux-arm64 .env phone:~/tapo-power-alert/
```

In Termux:

```bash
mkdir -p ~/tapo-power-alert
cd ~/tapo-power-alert
chmod +x tapo-power-alert-linux-arm64
```

### 4. Run

```bash
cd ~/tapo-power-alert
./tapo-power-alert-linux-arm64 -env-file .env
```

Flags / env:

| Flag / env | Purpose |
|------------|---------|
| `-env-file` / `ENV_FILE` | Path to `.env` (default: `./.env`) |
| `-dns-server` / `DNS_SERVER` | Fallback DNS `host:port` (default: `1.1.1.1:53`) |

You should see credential validation and then periodic power checks.

### 5. Keep it alive on the phone

Android will suspend apps aggressively. Do all of the following:

**Disable battery optimisation for Termux**

- Settings → Apps → Termux → Battery → **Unrestricted** (wording varies by One UI version)

**Hold a wake lock while monitoring**

```bash
pkg install termux-api
termux-wake-lock
./tapo-power-alert-linux-arm64 -env-file .env
# when done:
termux-wake-unlock
```

**Run under termux-services** (survives terminal close)

```bash
pkg install termux-services
sv-enable            # if prompted / first time
mkdir -p $PREFIX/var/service/tapo-power-alert/log
```

Create `$PREFIX/var/service/tapo-power-alert/run`:

```sh
#!/data/data/com.termux/files/usr/bin/sh
exec 2>&1
cd "$HOME/tapo-power-alert" || exit 1
# Keep CPU awake while the service runs
termux-wake-lock
exec ./tapo-power-alert-linux-arm64 -env-file .env
```

```bash
chmod +x $PREFIX/var/service/tapo-power-alert/run
sv up tapo-power-alert
sv status tapo-power-alert
```

Logs: `svlogtail` / files under `$PREFIX/var/service/tapo-power-alert/log` depending on your log run script.

### 6. Phones for alerts

On **each** phone: install ntfy → subscribe to your `NTFY_TOPIC`.

## Features

- Monitors Tapo P110 power draw over the local network (KLAP protocol, no cloud polling)
- Push notifications via [ntfy](https://ntfy.sh); optional email via Postmark
- Detects real “finished” state (heating → cool tumble → below threshold)
- Validates Tapo credentials on startup
- **Auth-failure ntfy alert** when KLAP credentials are rejected (deduped per outage; see below)
- Optional **1Password Service Account** password refresh on auth failure
- Optional HTTP API (`/status`, `/check`, `/state`, `/reset`, …)
- Single static binary; embedded Mozilla CA bundle + configurable DNS for Android

## Configuration

Copy `.env.example` to `.env`. Variable names match the previous Bun server.

### Required — Tapo

```bash
TAPO_EMAIL=your_tapo_email@example.com
TAPO_PASSWORD=your_tapo_password
TAPO_DEVICE_IP=192.168.1.100
```

### Push / email

```bash
NTFY_TOPIC=dryer-finished-xK9m2pQ
NTFY_SERVER=https://ntfy.sh

EMAIL_FROM=noreply@yourdomain.com
EMAIL_TO=you@example.com,partner@example.com
POSTMARK_API_TOKEN=your_postmark_api_token
```

### Detection tuning

```bash
HEATING_THRESHOLD=1500
COOLING_THRESHOLD=100
OFF_THRESHOLD=50
RUNNING_THRESHOLD=800
COOLDOWN_READINGS=3
REARM_READINGS=3
CHECK_INTERVAL=60
PORT=3000                 # 0 or empty disables the HTTP API
API_KEY=your-secret-key   # optional
DNS_SERVER=1.1.1.1:53     # optional Android DNS fallback
```

### Auth-failure alerts

When the P110 rejects KLAP authentication (wrong password/email, or third-party compatibility disabled), the monitor sends an ntfy alert asking you to update `TAPO_PASSWORD`. Transient network errors (timeout, EOF, connection refused) do **not** trigger this alert.

**Dedup:** one alert per auth outage. The flag resets when authentication succeeds again. If the outage lasts longer than 24 hours, at most one re-alert is sent. Secrets are never included in notifications or logs.

### Optional 1Password password refresh

If both variables below are set, a KLAP credential mismatch triggers a fetch of the latest password from 1Password (via the `op` CLI) before alerting:

```bash
OP_SERVICE_ACCOUNT_TOKEN=ops_...
OP_TAPO_PASSWORD_REF=op://TapoAlerts/Tapo/password
# OP_CLI_PATH=/data/adb/tapo/op   # optional; default "op" on PATH
# OP_REFRESH_COOLDOWN_SECS=900   # default 15 minutes between fetch attempts
```

Leave token+ref unset to disable — existing `.env` setups are unchanged.

**Behaviour**

1. On credential mismatch, if the refresh cooldown has elapsed, run `op read --no-newline <OP_TAPO_PASSWORD_REF>` with `OP_SERVICE_ACCOUNT_TOKEN` in the child environment only (never on the command line / never logged).
2. If the fetched password differs from the in-memory `TAPO_PASSWORD`, retry KLAP auth immediately.
3. On success: update in-memory credentials, persist `TAPO_PASSWORD` to the `.env` file (other keys/comments preserved, `0600` permissions, safe quoting), and **skip** the auth-failure ntfy alert.
4. If `op` is missing, the fetch fails, the password is unchanged, or KLAP still fails → fall back to the deduplicated auth-failure alert.

**Setup (CLI + read-only Service Account)**

1. In 1Password, create a dedicated vault (e.g. `TapoAlerts`) and an item whose password field is your Tapo account password.
2. Create a [Service Account](https://developer.1password.com/docs/service-accounts/get-started/) with **read-only** access to that vault only.
3. Download the **Linux ARM64** [`op` CLI](https://developer.1password.com/docs/cli/get-started/) and place it on the phone (e.g. `/data/adb/tapo/op`), `chmod +x`.
4. Set `OP_SERVICE_ACCOUNT_TOKEN`, `OP_TAPO_PASSWORD_REF=op://<vault>/<item>/password`, and optionally `OP_CLI_PATH=/data/adb/tapo/op` (or put `op` on `PATH`).
5. Ensure the phone can reach `1password.com` (and your ntfy server) over the network.

This build shells out to `op` instead of embedding the 1Password Go SDK / wazero (which SIGILL’d on the Galaxy S8’s older kernel). The Go binary itself stays a small static `linux/arm64` binary.

## How it works

```
Heating (>1500W)  →  Cooling (≥100W)  →  Finished (<100W)  →  Alert
     ↑                    ↑                     ↑
  cycle starts        still running       3 checks in a row
```

1. Poll the P110 every `CHECK_INTERVAL` seconds
2. Wait until power exceeds `HEATING_THRESHOLD`
3. Ignore cooling (≥ `COOLING_THRESHOLD`)
4. When power stays below `COOLING_THRESHOLD` for `COOLDOWN_READINGS` checks, notify
5. After a notification, if power stays at or above `COOLING_THRESHOLD` for `REARM_READINGS` checks (default 3), clear the sent flag and treat the cycle as still running — so a later finish can notify. A one-minute anti-crease tumble does not re-arm; a sustained run does. Heating still re-arms immediately.
6. A new heating cycle also resets the sent flag

## API endpoints

Set `PORT=0` or leave `PORT` empty in `.env` to run monitoring only.

| Endpoint | Auth | Description |
|----------|------|-------------|
| `GET /` | — | Simple health check |
| `GET /health` | — | Health check with timestamp |
| `GET /status` | API key | Current power draw from P110 |
| `GET /state` | API key | In-memory monitoring state |
| `GET /check` | API key | Run one detection cycle now |
| `GET /reset` | API key | Reset monitoring state |

When `API_KEY` is set, protected routes accept `Authorization: Bearer …` or `?key=…`.

## Build

```bash
make test          # unit tests (no plug required)
make build         # native static binary → dist/tapo-power-alert
make build-arm64   # linux/arm64 static → dist/tapo-power-alert-linux-arm64
```

`CGO_ENABLED=0` is required so the arm64 artifact is fully statically linked (`file` should say `statically linked`).

## Project structure

```
tapo-power-alert/
├── cmd/tapo-power-alert/   # main
├── internal/
│   ├── config/             # .env + env vars (+ safe .env password persistence)
│   ├── dryer/              # finished-cycle state machine
│   ├── tapo/               # KLAP local protocol
│   ├── notify/             # ntfy + Postmark (+ auth-failure alerts)
│   ├── monitor/            # glue + reconnect + auth alert / 1Password refresh
│   ├── opsecret/           # optional 1Password resolve via `op` CLI (os/exec)
│   ├── httpserver/         # HTTP API
│   └── netutil/            # DNS fallback + embedded CA bundle
├── legacy/                 # previous Bun server.js
├── Makefile
├── .env.example
├── Dockerfile              # still Bun-based (unchanged)
├── compose.yml             # unchanged
├── compose.server.yml      # unchanged (WireGuard / gluetun)
├── forge/                  # unchanged
└── wireguard/
```

## Docker / Forge

`Dockerfile`, `compose.yml`, `compose.server.yml`, and `forge/` are **unchanged** and still build/run the **legacy Bun** image. They remain useful for a glibc Linux host or Hetzner/Forge + WireGuard deploy. They do **not** package the Go binary; use `make build-arm64` (or a future Dockerfile update) for the phone.

## Legacy Bun server

See [`legacy/`](legacy/) for `server.js` and its `package.json`. Prefer the Go binary everywhere Bun cannot run (including Termux).

## Troubleshooting

| Problem | Fix |
|---------|-----|
| Credential validation failed | Enable Third-Party Compatibility in the Tapo app; confirm IP and account; check auth-failure ntfy / 1Password refresh logs |
| Auth-failure ntfy spam | Should not happen — alerts are once per outage (24h re-alert max). Confirm you are on a build with auth-alert dedup |
| 1Password refresh never runs | Both `OP_SERVICE_ACCOUNT_TOKEN` and `OP_TAPO_PASSWORD_REF` must be set; install linux/arm64 `op` and set `OP_CLI_PATH` if needed; wait for `OP_REFRESH_COOLDOWN_SECS` |
| `op CLI not found` in logs | Install the Linux ARM64 `op` binary; set `OP_CLI_PATH` to its absolute path (e.g. `/data/adb/tapo/op`) |
| SIGILL / illegal instruction at startup | Use a build **without** the 1Password Go SDK/wazero (this `op` CLI approach). Redeploy from current `main`. |
| DNS / ntfy TLS errors on phone | Ensure `DNS_SERVER` is reachable; binary embeds CA roots — update the binary if roots are stale |
| No push | Confirm ntfy subscription to the exact topic; check logs |
| Process dies overnight | Battery unrestricted + `termux-wake-lock` + `termux-services` |
| Alert while still tumbling | Raise `COOLING_THRESHOLD` or `COOLDOWN_READINGS` |
| No alert after a mid-cycle pause | Lower `REARM_READINGS` (default 3) so a sustained run above `COOLING_THRESHOLD` re-arms; a single anti-crease tumble is ignored |

## Security

- Never commit `.env`
- `chmod 600 .env`
- Use a hard-to-guess `NTFY_TOPIC`
- Set `API_KEY` if the HTTP port is reachable beyond localhost

## License

MIT
