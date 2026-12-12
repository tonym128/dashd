# dashd — roadmap (`PLAN.md`)

Status of the full project review (2026-11-18), updated 2026-12-12. Shipped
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

## Done since (v0.17.3 to v0.18, and the open PRs below)

- The website and guide on GitHub Pages, with a CLI reference and an agent
  skill (`skills/dashd`).
- `-default-developer`, so the server's own user appears on the
  leaderboard.
- Claude plan limits on macOS (Keychain) and logs in moved config
  directories (v0.18.0).
- In review, and these close their items in this file:
  - #35: ES modules, and no `style-src 'unsafe-inline'`. Styles come from
    `data-*` attributes applied through CSSOM.
  - #36: the fallback price table is dated, the date is logged, and there's
    one row per model.
  - #38: the tray self-updates.
  - #39: the push agent has an on-disk outbox.
  - #40: Homebrew cask and Scoop bucket, with `goreleaser check` passing;
    winget is wired up.

## Still open

### Backlog (only if asked for)
- **More agents:** the proposal's tier 2 agents, and tier 3 agents plus API
  platforms' usage exports.

### Plan limits
- **Codex and Gemini CLI provider readings**, if their providers expose one.

### Tray app
- **macOS notarization** (today: ad-hoc signed, so the first launch needs
  right-click → Open).
- **Windows toast** has been compiled but not yet seen on a real desktop.

### UI / UX
- **Machine-vs-machine comparison.** The comparison is period-over-period
  only; the Machines table covers side-by-side totals.

### Agent
- **Outbox for `dashd proxy`'s remote sink.** Only `dashd push` queues
  today.
- **Rate limits beyond Claude Code.** Only its logs were seen to record them.
- **macOS Keychain** for the token (today: a 0600 file).

### Installation
- **winget: switch on.** Fork `microsoft/winget-pkgs` as
  `tonym128/winget-pkgs` and add a `WINGET_GITHUB_TOKEN` secret that can open
  a pull request there. The first submission is reviewed by Microsoft's
  moderators.
- **Watch the first release with Homebrew and Scoop.** Check that the cask and
  manifest land in `tonym128/homebrew-tap` and `tonym128/scoop-bucket`, and
  that `brew install --cask` and `scoop install` work.
- **A native Windows service** (today: a hidden, auto-restarting scheduled
  task).
- **Homebrew and Scoop for the tray app.** It's built with cgo on macOS, so
  it would need its own cask from the tray workflow.
