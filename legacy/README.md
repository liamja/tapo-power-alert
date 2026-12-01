# Legacy Bun server

The original Bun implementation lives here for reference:

- `server.js` — full monitoring server (KLAP + dryer state machine + ntfy/Postmark)
- `package.json` — `bun run start` / `bun run --watch`

The supported runtime is now the Go binary at the repo root (`cmd/tapo-power-alert`). Use this directory only if you still want to run under Bun on a glibc Linux host.

Docker / Compose / Forge deploy scripts in the repo root still point at the Bun `Dockerfile` and have **not** been switched to the Go binary.
