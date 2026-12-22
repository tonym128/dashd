# How it works

The scanner and web server are cleanly split: a background scanner owns writes while the HTTP server only reads. SQLite runs in WAL mode, so page loads see a consistent snapshot even while a scan is in progress, and either half can be run independently.

## Calls are stored, not summaries

The unit of storage is **one row per LLM request**. Every figure the dashboard shows is a rollup of those rows.

Storing individual calls keeps historical windows answerable even after old session logs are rotated away. When a session log disappears, its cost and token history are preserved and the session is marked *orphaned* rather than offering a broken transcript link.

```bash
dashd scan -interval 1h     # hourly, via cron
dashd serve                 # and serve from the same database
```

## Incremental scanning

Each scan pass stats every known file and skips unchanged ones. For modified files, the parser reads only what lies beyond the previous pass's cursor:

| Source | Cursor | Incremental by |
|---|---|---|
| pi, Claude, Codex, Gemini | byte offset | seeking to the end of the last complete line |
| Antigravity | row id | `WHERE idx > ?` on its `steps` table |
| OpenCode, Kilo CLI | max update time | `WHERE time_updated > ?` on messages and parts |
| Copilot CLI, OpenClaw, Grok, Kimi, Qwen, DeepSeek Harness | byte offset | as for pi |
| Cline, Roo Code, Kilo Code, Factory Droid, Kiro | whole file | the file is rewritten whole, so a change re-reads it and replaces the session |
| Cursor, Goose, Hermes, ZCode | per session | a changed database is re-read and only sessions whose contents differ are rewritten; Cursor's is read at most every 5 minutes |

Goose, Hermes and Factory Droid record running totals per session rather than per request, so each of their sessions is one call that grows. Cursor records token counts for only some messages, so its figures can understate use. For the unverified agents the dashboard's resume button offers only `cd <project>`.

Three details keep incremental scans accurate:

* **Half-written final lines are skipped** until complete (the cursor stops at the last newline).
* **Rewrites are detected** via leading-byte fingerprints so a replaced log is re-parsed rather than treated as an append.
* **Idle passes make no writes** so unchanged sessions are never overwritten.

## Live updates

An open dashboard refreshes itself when new data is stored: after a scan that found something, a push, a changed provider reading, a price refresh or an admin change. It redraws in place, at most every 15 seconds, and waits while you type, select text, have a menu open or move the pointer. The **Live updates** list at the top also offers a timed reload or off, which only marks the Refresh button; a choice you made before is kept.

- `GET /api/events` is a server-sent event stream carrying a version number and no usage. It needs the same access as the page, checked again before every message (at least every 25 seconds), so a revoked token or expired session ends it.
- Only visible tabs hold a connection, at most 3 for each browser and 256 in total. Without a stream, the page asks `/healthz` for changes once a minute.
- Through a reverse proxy it works as is with nginx's defaults. A proxy that buffers responses or closes them after less than 25 seconds of silence leaves the page on the one-minute check.
- Data written by another process, such as `dashd scan` from cron beside `dashd serve`, is not announced; it appears with the next change or reload.

## Pricing

[`models.json`](../models.json) (refreshed with `dashd update-models`, or automatically with `-models-refresh 24h`) is the source of truth for model rates, backed by an embedded fallback table ([`internal/source/manual_pricing.json`](../internal/source/manual_pricing.json)) and provider overrides ([`internal/source/pricing_overrides.json`](../internal/source/pricing_overrides.json)).

Models without a known rate are recorded as **unpriced** rather than `$0.00` so unknown costs are never confused with free usage. Prices are kept as a history: a change applies from the day it is seen, and `dashd reprice` recomputes each call at the price in force when it was made. `dashd reprice -current-prices` applies today's prices to everything, and the System tab sets prices by hand.

A central server prices every pushed call itself, with its own table, and buckets days in its own timezone (`-tz`), so totals do not depend on which laptop sent them. Docker Compose defaults to UTC: set `DASHD_TZ` (e.g. `Australia/Melbourne`) so "Today" starts at your midnight, then run `dashd reprice` to move past calls to the right day. The dashboard warns when your browser and the server disagree.

## Display currency

`-currency AUD -exchange-rate 1.52` shows every amount in Australian dollars at 1.52 to the US dollar: the dashboard, the limits page, alerts, the commands and the status line. The tray app and `dashd line` follow the server they read from.

- **The rate is yours to set.** dashd never looks one up, and one rate applies to all of history, so changing it changes how past costs read. Use the rate your card charges to match a bill.
- **Only what you read changes.** Costs are stored in US dollars, and the CSV export, the metrics and the `_usd` fields of the API stay in US dollars. So do price lists, and every budget, plan fee and limit you type in.

## Layout

```
cmd/dashd/           entry point: flags, wiring, supervision, CLI commands
internal/model/      shared types across packages
internal/source/     per-agent parsers, pricing, protobuf reader
internal/store/      SQLite schema and migrations, idempotent writes, queries
internal/scan/       source discovery, incremental cursors, scan loop
internal/web/        HTTP handlers, auth and SSO, alerts, templates, assets
internal/limits/     plan-limit windows and the provider's own readings
internal/line/       the status line's figures and formatting
internal/tui/        dashd top, the terminal view (raw mode per platform, no library)
internal/budget/     budgets for the proxy
internal/proxy/      the recording proxy
internal/oidc/       OpenID Connect client (standard library only)
internal/gitlog/     commits and git remotes for cost per commit and repo
internal/otel/       OpenTelemetry export over OTLP/HTTP JSON (standard library only)
tray/                dashd-tray, its own Go module (needs a GUI library)
packaging/           installers, service files, AUR, tray build script
docs/brand/          logo and icon
```
