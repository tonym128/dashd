# dashd — roadmap (`PLAN.md`)

Status of the full project review (2026-11-18), updated 2026-12-11. Shipped
items are described in [CHANGELOG.md](CHANGELOG.md); this file tracks what is
left.

## Done in this round

Security (Host/Origin/CSRF guards, refusal to expose without a token, cookie
login, roles and admin token, machine-bound ingest tokens, token files, TLS,
throttled auth logging, checksum-verified installs and self-update, cosign
signing), push agent (batching, resync on server change, redaction, failure
heartbeats, `status`, auto-update), server (SQL paging, exports, admin
endpoints, payload cache, metrics as gauges), data (server-side pricing and
day bucketing, uid namespacing, prune floor and recompute, chunked reprice,
pre-migration backups, `backup`/`export`), reporting (forecast, cache savings,
comparison, tags, per-unit costs, webhook alerts and digests, filtered CLI
insights), UI (session page, saved views, auto-refresh, shortcuts, onboarding,
ARIA tabs, maintenance panel), installation (non-interactive installers,
`--server`, Windows arm64, packages, CI checks), Antigravity unknown-model
naming.

## Done since (v0.12 to v0.17, December 2026)

Plan-limit tracking with the provider's own reading and webhook alerts,
fifteen more agents (unverified), budget enforcement in the proxy, session
analytics, team features (developer attribution, private-by-default
sharing, issued tokens, projects by git remote), the Admin view and OpenID
Connect sign-in, the tray and menu bar app with desktop notifications, a
configurable status line, the leaderboard, and the logo. See
[CHANGELOG.md](CHANGELOG.md).

## Still open

### Backlog (only if asked for)
- **More agents:** the proposal's tier 2 agents, and tier 3 agents plus API
  platforms' usage exports.

### Plan limits
- **Antigravity's own reading.** agy keeps no quota on disk. Its running app
  reports remaining quota locally; reading that safely would give agy what
  `-provider-usage` gives Claude. Until then agy windows are estimates.
- **Codex and Gemini CLI provider readings**, if their providers expose one.

### Tray app
- **Self-update**, as `dashd self-update` does for the CLI.
- **macOS notarization** (today: ad-hoc signed, so the first launch needs
  right-click → Open).
- **Windows toast** has been compiled but not yet seen on a real desktop.

### UI / UX
- **Machine-vs-machine comparison.** The comparison is period-over-period
  only; the Machines table covers side-by-side totals.
- **Dynamic inline styles.** Bar widths and chart colours are still `style`
  attributes, so `style-src 'unsafe-inline'` stays. Moving them to CSS custom
  properties set from JS would allow dropping it.

### Frontend structure
- **ES modules.** The scripts remain classic: the node `vm` harness
  (`jsdom_test.go`) reads top-level bindings, which modules would hide. Layout
  and interaction are covered by `browser_test.go` (headless Chrome).

### Agent
- **On-disk outbound queue.** Unsent batches are re-read from the logs on the
  next pass (cursors only advance after the server accepts a batch), which is
  durable as long as the logs exist. A queue would cover logs rotated while a
  laptop is offline.
- **Rate limits beyond Claude Code.** Only its logs were seen to record them.
- **macOS Keychain** for the token (today: a 0600 file).

### Installation
- **winget** manifest and a native Windows service (today: a hidden,
  auto-restarting scheduled task).
- Run `goreleaser check` after these `.goreleaser.yml` changes (signs, nfpms,
  brews, scoops); it could not be run when they were written. The first
  tagged release should be watched, and the `homebrew-tap` / `scoop-bucket`
  repositories and their tokens created if those channels are wanted.

### Data
- **Fallback price table.** Record the date `manual_pricing.json` was
  generated and log it with the fallback warning; trim it to an emergency
  floor.
