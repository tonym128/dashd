# dashd — roadmap (`PLAN.md`)

Status of the full project review (2026-11-18), updated 2026-12-23. Shipped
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

## Done since (v0.17.3 to v0.22, December 2026)

- The website and guide on GitHub Pages, with a CLI reference and an agent
  skill (`skills/dashd`).
- `-default-developer`, so the server's own user appears on the
  leaderboard.
- Claude plan limits on macOS (Keychain) and logs in moved config
  directories (v0.18.0).
- ES modules and no `style-src 'unsafe-inline'` (#35), a dated fallback price
  table with one row per model (#36), tray self-update (#38), and on-disk
  outboxes for the push agent (#39) and the proxy (#42).
- Homebrew cask and Scoop bucket (#40), updated by every release since
  v0.19.1.
- Cost-saving recommendations, `dashd optimize` (#33); OpenTelemetry export,
  `dashd otel` (#34); and the terminal view, `dashd top` (#37), in v0.20.0.
- A warning when the browser and server timezones differ (#44, v0.21.0).
- A dashboard and tab icon coloured by plan-limit usage (#45, v0.22.0).

## Done since (v0.23, December 2026)

Compare view, cost by branch and pull request, budgets edited in the
dashboard, plan advisor, ntfy and email alerts, live updates, display
currency, an installable phone page, usage heatmap, chart notes, response
times through the proxy, `dashd wait`, `dashd restore`, a config file, shell
completion, unverified agents off by default, the tray app's cask and
manifest, and the README split into `docs/`. See [CHANGELOG.md](CHANGELOG.md).

## Still open

### Pricing
- **Fast mode.** Claude Code's logs say which calls used it. It costs twice
  the standard rate, and dashd prices it at the standard one.

### Backlog (only if asked for)
- **More agents:** the proposal's tier 2 agents, and tier 3 agents plus API
  platforms' usage exports.

### Plan limits
- **Codex and Gemini CLI provider readings**, if their providers expose one.

### Tray app
- **macOS notarization: switch on.** The release workflow signs, notarizes and
  staples the app once five secrets exist: `MACOS_CERTIFICATE_P12` (base64 of
  a Developer ID Application certificate with its key),
  `MACOS_CERTIFICATE_PASSWORD`, `MACOS_NOTARY_KEY` (the text of an App Store
  Connect API key, `.p8`), `MACOS_NOTARY_KEY_ID` and `MACOS_NOTARY_ISSUER_ID`.
  They need a paid Apple Developer Program membership. Until then the app is
  ad-hoc signed and a downloaded copy is blocked on first launch. Afterwards,
  drop that note from docs/status-line.md and the guide.
- **Windows toast** has been compiled but not yet seen on a real desktop.

### Agent
- **Verify the fifteen newer agents' parsers** against real installs, with
  `dashd doctor -probe <agent>` (`Unverified` in
  `internal/source/tier1_db.go`).
- **Rate limits beyond Claude Code.** Only its logs were seen to record them.
- **macOS Keychain** for the token (today: a 0600 file).

### Installation
- **winget: switch on.** Fork `microsoft/winget-pkgs` as
  `tonym128/winget-pkgs` and add a `WINGET_GITHUB_TOKEN` secret that can open
  a pull request there. The first submission is reviewed by Microsoft's
  moderators.
- **Try the Homebrew cask on macOS and the Scoop install on Windows.** The
  cask's v0.22.0 install was checked on Linux with Homebrew 7.0.
- **A native Windows service** (today: a hidden, auto-restarting scheduled
  task).
- **Watch the first release with the tray app's cask and manifest.** Check
  that `dashd-tray` lands in both repositories and installs.
