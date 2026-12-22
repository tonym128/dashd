<h1><picture><source media="(prefers-color-scheme: dark)" srcset="docs/brand/dashd-logo-dark.svg"><img src="docs/brand/dashd-logo-light.svg" alt="dashd" width="236" height="64"></picture></h1>

A long-running cost dashboard for coding agents, written in Go.

**Website and documentation: [tonym128.github.io/dashd](https://tonym128.github.io/dashd/)**, with the [guide](https://tonym128.github.io/dashd/guide.html) and the [CLI reference](https://tonym128.github.io/dashd/cli.html).

**Website and documentation: [tonym128.github.io/dashd](https://tonym128.github.io/dashd/)**: the [guide](https://tonym128.github.io/dashd/guide.html) and the [CLI reference](https://tonym128.github.io/dashd/cli.html).

> `dashd` is a ground-up Go rewrite of the previous Python codebase, [agent-cost-dashboard](https://github.com/tonym128/agent-cost-dashboard).

`dashd` reads the session logs that **pi**, **Claude Code**, **Codex CLI**, **Gemini CLI**, **Antigravity**, and **OpenCode** write, stores them in a SQLite database, and serves an interactive web dashboard from that database.

Claude Code's logs are read from `~/.claude/projects`, `~/.config/claude/projects`, and each directory `CLAUDE_CONFIG_DIR` names (comma-separated), so a moved or custom config directory is still found. Directories that are the same tree, through a link, are read once.

It also reads fifteen more agents, marked **unverified** because their parsers were written from public documentation and other trackers' source rather than tested against a real install: **Cursor**, **GitHub Copilot CLI**, **Factory Droid**, **Kiro CLI**, **Goose**, **Roo Code**, **Kilo Code** (extension and CLI), **OpenClaw**, **Hermes Agent**, **Grok Build**, **Kimi Code**, **Qwen Code**, **DeepSeek Harness**, **Cline** (extension and CLI) and **ZCode**. These are read only when you ask, so an unchecked parser can't put wrong figures on your dashboard:

1. `dashd doctor` lists the ones with logs on this machine, and `dashd doctor -probe <agent>` parses one's logs without storing anything and prints what it found. Compare that with the agent's own usage view and open an issue if they disagree.
2. Add `-unverified-agents` to `serve-and-scan`, `scan` or `push`, with `all` or a list: `-unverified-agents cursor,goose` (or `DASHD_UNVERIFIED_AGENTS=cursor,goose`).

The names are `cursor`, `copilot`, `droid`, `kiro`, `goose`, `roo`, `kilo`, `openclaw`, `hermes`, `grok`, `kimi`, `qwen`, `dsh`, `cline` and `zcode`. When logs are found but skipped, dashd says so in its log, in `dashd doctor`, in `dashd status` and in the dashboard's Sources panel (which covers the server's own scans; for a push agent, look at `dashd status` on that machine). Once a database, or a push agent's state, has read an agent's sessions, that agent stays on without the flag, so upgrading from a version that always read them loses nothing.

The scanner and web server are cleanly split: a background scanner owns writes while the HTTP server only reads. SQLite runs in WAL mode, so page loads see a consistent snapshot even while a scan is in progress, and either half can be run independently.

## What it does

- **Costs every call** your coding agents make, priced from OpenRouter's catalogue with a price history, and keeps them after the agents' own logs are gone.
- **Dashboard views:**
  - **Overview:** spend over time, burn rate and forecast.
  - **Insights:** what changed and why.
  - **Sessions,** each with its own page.
  - **Breakdowns:** by model, provider, project, tool, subagent and machine, plus efficiency.
  - **[Leaderboard](#leaderboard).**
  - **[Compare](#compare):** machines, projects or developers side by side.
  - **Planning:** budgets, [plan limits](#plan-limits), a [plan advisor](#plan-advisor) and what-if pricing.
  - **[Team](#team-features).**
  - **[Admin](#admin-view--single-sign-on).**
  - **System:** sources, machines and maintenance.
- **Plan limits** for Claude, Codex, Gemini and Antigravity subscriptions, with Anthropic's own utilization where available and [alerts](#alerts) at 80%, 95% and 100%.
- **Everywhere you look:** a [status line](#status-line) for Claude Code, tmux and shell prompts, a [tray and menu bar app](#tray--menu-bar-app), a [read-only API, SQL and MCP server](#read-only-api-sql-queries--mcp), Prometheus `/metrics`, and alerts and digests by webhook (Slack, Discord), ntfy and email.
- **Many machines, one server:** [push agents](#remote-server--multi-machine-push) for Linux, macOS and Windows, a [proxy](#proxy-for-ollama-llama-server--direct-apis) for local models and direct API calls with budget enforcement, per-developer attribution with private-by-default sharing, and sign-in with tokens or [OpenID Connect](#single-sign-on-openid-connect).

## Quick start

Download a release for your platform from the [releases page](https://github.com/tonym128/dashd/releases) (`.tar.gz`, `.zip`, `.deb`, `.rpm` or Arch package), or use an installer: `install.sh` for Linux and macOS, `install.ps1` for Windows (see [below](#2-install-the-push-agent-on-each-machine)). To build from source, you need Go 1.27.5 or later:

```bash
go build -o dashd ./cmd/dashd

# Run one scan pass, print what was found, and exit
./dashd scan

# Serve the dashboard and scan every 30 seconds in the background
./dashd serve-and-scan
# → http://127.0.0.1:8753
```

Check your setup with `dashd doctor`, and see what was found with `dashd stats`.

## Commands

| Command | What it does |
|---|---|
| `serve-and-scan` | Serve the dashboard and scan on a timer (default) |
| `serve` | Serve only; data arrives from `dashd push` agents (accepts ingest) |
| `scan` | One pass, then exit — for cron or a systemd timer |
| `push` | Scan local logs and push them, in batches, to a remote `dashd` server |
| `status` | Show this machine's push state: last success, last error, server version |
| `reprice` | Recompute every stored cost (and day bucket) at the price in force when each call was made |
| `prune` | Delete calls before `-before YYYY-MM-DD`; pruned history is not re-ingested |
| `backup` | Write a consistent copy of the database to `-out` (safe while serving) |
| `restore FILE` | Check a backup and put it back in place of the database, saving the current one first (`-validate`, `-list`, `-yes`); see [Restoring a backup](#restoring-a-backup) |
| `export` | Write calls as CSV or JSON (`-format`, `-out`, filter flags; supports `-remote`) |
| `digest` | Print a Markdown usage digest, or send it to `-webhook-url`, `-ntfy-url` and `-email-to` (supports `-remote`) |
| `otel` | Send calls and tool calls not yet exported to an [OpenTelemetry](#opentelemetry-export) collector as traces and metrics (filter flags; `-out` prints instead of sending) |
| `insights` | Print usage insights (`-json`, filter flags; supports `-remote`); `-analytics` prints [session analytics](#session-analytics) instead |
| `optimize` | Print [cost-saving recommendations](#cost-saving-recommendations) with the savings each could bring, for the last 30 days unless filter flags say otherwise (`-json`; supports `-remote`) |
| `plans` | Compare what the last whole months would have cost per token with your subscription and the provider's others (`-months`, `-json`; supports `-remote`); see [Plan advisor](#plan-advisor) |
| `top` | Full-screen terminal view of spend: periods, models, projects, agents, sessions, tools, machines and plan limits (local DB or `-remote`); see [Terminal view](#terminal-view) |
| `query` | Run a read-only SQL query (`-sql`) or inspect `-schema` (local DB or `-remote`) |
| `mcp` | Run a read-only Model Context Protocol (MCP) server over stdio (local DB or `-remote`) |
| `proxy` | Transparent HTTP proxy for `ollama`, `llama-server`, OpenAI and Anthropic APIs (local DB or `-remote`) |
| `update-models` | Download the latest OpenRouter model pricing to `-models` |
| `self-update` | Install the latest release (checksum-verified, never downgrades) |
| `doctor` | Check agent logs, pricing, the database and the remote server; `-probe <agent>` dry-runs one agent's parser |
| `config` | Print the settings in effect and where each came from, secrets hidden (`config push` for another command's); see [Config file](#config-file) |
| `stats` | Print a summary of the database and the last scan of each source (supports `-remote`) |
| `line` | Print one status line for Claude Code, tmux or a prompt: spend, tokens, speed, top model, plan limit (`-fields`, `-template`; supports `-remote`); see [Status line](#status-line) |
| `wait` | Block until plan-limit windows are at or below `-until-limit` percent, then exit 0, for scripts and batch jobs (local DB or `-remote`); see [Waiting for room](#waiting-for-room) |
| `token` | `create`, `list` or `revoke` issued tokens (`-role ingest\|read\|admin`, `-developer`, `-machine`, `-label`); see [Team features](#team-features) |
| `developer` | `list` developers, `share` / `unshare` one's usage with the team, or `assign` usage that names nobody to `-developer` |
| `user` | `list`, `add`, `remove` or `signout` single sign-on users (`-email`, `-role`, `-developer`, `-disabled`); see [Single sign-on](#single-sign-on-openid-connect) |
| `completion` | Print a completion script for `bash`, `zsh` or `fish`; see [Shell completion](#shell-completion) |

### Shell completion

`dashd completion bash|zsh|fish` prints a script that completes commands, flags, fixed values such as `-period` and `-role`, and file paths. The deb, rpm and Arch packages and the Homebrew cask install it. Otherwise, add it to your shell:

```bash
# bash: in ~/.bashrc
source <(dashd completion bash)    # macOS's own bash 3.2: eval "$(dashd completion bash)"

# zsh: in ~/.zshrc, after compinit
source <(dashd completion zsh)

# fish
dashd completion fish > ~/.config/fish/completions/dashd.fish
```

## Common flags

`dashd -h` lists every flag. The ones most setups need:

| Flag | Default | Meaning |
|---|---|---|
| `-config` | `dashd/config.json` in the user config directory, if it exists | Read settings from this file (also `DASHD_CONFIG`); see [Config file](#config-file) |
| `-db` | `~/.local/share/dashd/dashboard.db` | Database path |
| `-addr` | `127.0.0.1:8753` | Listen address; a non-loopback address requires a token |
| `-auth-token-file` / `-auth-token` | none | Dashboard token (also `DASHD_AUTH_TOKEN`); browsers sign in at `/login` |
| `-read-token-file` / `-read-token` | none | Read-only token for dashboard, read APIs, `/api/query` and `/mcp` (also `DASHD_READ_TOKEN`); cannot ingest or run admin actions |
| `-ingest-token-file` / `-ingest-token` | none | Write-only token for push agents (also `DASHD_INGEST_TOKEN`) |
| `-admin-token-file` / `-admin-token` | none | Token for reprice/prune/forget/rename (also `DASHD_ADMIN_TOKEN`) |
| `-machine-tokens-file` | none | `machine token` lines; each token may only push as its machine |
| `-accept-ingest` | off (on for `serve`) | Accept pushes on a `serve-and-scan` server |
| `-tls-cert`, `-tls-key` | none | Serve HTTPS directly |
| `-tz` | host zone | Timezone used to bucket calls into days (also `DASHD_TZ`) |
| `-currency`, `-exchange-rate` | US dollars | Show amounts in another currency (also `DASHD_CURRENCY`, `DASHD_EXCHANGE_RATE`); see [Display currency](#display-currency) |
| `-interval` | `30s` | How often to scan or push |
| `-home` | `$HOME` | Where to look for agent logs |
| `-unverified-agents` | none | For `serve-and-scan`, `scan` and `push`: also read agents with unverified parsers, `all` or a comma-separated list (also `DASHD_UNVERIFIED_AGENTS`) |
| `-machine` | hostname | Machine name attached to scanned sessions and calls |
| `-remote` | none | Server URL for `push`, `stats`, `insights`, `optimize`, `digest`, `export`, `query`, `mcp`, `top` and `wait` (also `DASHD_REMOTE`) |
| `-redact-paths` | `none` | For `push`: `home`, `basename` or `hash` project paths before sending |
| `-models` | next to the binary, `~/.local/share/dashd`, `/usr/share/dashd` | OpenRouter price dump |
| `-models-refresh` | `0` | Auto-update `models.json` on this interval (e.g. `24h`) and reprice |
| `-backup-every`, `-backup-keep`, `-backup-dir` | off, `7`, beside the database | Rotating automatic backups |
| `-git` | off | Read commit hashes, times, subjects, branches and pull request numbers in the projects agents worked in, and the branch each call was made on, for [cost by commit](#cost-by-commit-branch-and-pull-request); `push` sends them |
| `-daily-budget`, `-monthly-budget` | none | Budget alerts in the UI and by webhook, ntfy or email where set. Overrides the budget set in the [Admin view](#editing-budgets-in-the-dashboard) |
| `-webhook-url`, `-digest-every` | none | Budget and plan-limit alerts and periodic digests to Slack/Discord-style webhooks |
| `-ntfy-url`, `-ntfy-token-file` | none | The same to an ntfy topic; see [Alerts](#alerts) |
| `-email-to`, `-email-from`, `-smtp-server`, `-smtp-tls`, `-smtp-username`, `-smtp-password-file` | none | The same by email; see [Alerts](#alerts) |
| `-limit-alerts` | `80,95,100` | With `-limits-file` and any of the three channels, the percentages at which a plan-limit window alerts; `off` disables |
| `-tags-file` | none | JSON `{ "tag": ["/project/prefix", ...] }` for cost-centre reporting |
| `-limits-file` | none | Subscription accounts and their usage windows; see [Plan limits](#plan-limits) |
| `-plans-file` | none | Changes to the built-in table of subscription prices; see [Plan advisor](#plan-advisor) |
| `-provider-usage` | off | For `push` and `serve-and-scan`, read Claude's and Antigravity's own limit utilization (Claude Code's local OAuth token; `agy usage`) |
| `-developer` | none | Who scanned, pushed or proxied usage belongs to (an issued ingest token's developer overrides it) |
| `-default-developer` | none | For a server: who usage belongs to when nothing names a developer, and who its own tokens sign in as (also `DASHD_DEFAULT_DEVELOPER`); see [Team features](#team-features) |
| `-oidc-issuer`, `-oidc-client-id`, `-oidc-client-secret-file`, `-public-url` | none | Sign-in with OpenID Connect; see [Single sign-on](#single-sign-on-openid-connect) |
| `-otel-every` | `0` | For `serve` and `serve-and-scan`, export new calls to an OpenTelemetry collector on this interval; see [OpenTelemetry export](#opentelemetry-export) |
| `-budgets-file` | none | For `proxy`, budgets to alert on, throttle or block; for a server, the same file, to edit in the Admin view. See [Budget enforcement](#budget-enforcement) |

### Config file

Any of these settings can live in a JSON file instead of a long command line. The keys are the flag names without the dash. Put settings for a single command under that command's name; they win over the shared ones:

```json
{
  "tz": "Australia/Melbourne",
  "models-refresh": "24h",
  "limits-file": "~/.config/dashd/limits.json",
  "serve-and-scan": {
    "addr": "127.0.0.1:8753",
    "backup-every": "24h",
    "backup-keep": 14
  },
  "push": {
    "remote": "https://dashd.example.com",
    "ingest-token-file": "~/.config/dashd/ingest.token",
    "interval": "1m"
  }
}
```

A service then runs just `dashd push`. dashd reads `-config <path>`, else `DASHD_CONFIG`, else the default file if there is one: `~/.config/dashd/config.json` on Linux, `~/Library/Application Support/dashd/config.json` on macOS, `%AppData%\dashd\config.json` on Windows. A file you name must exist. `-config ""` reads none.

- **Order.** The command line wins, then environment variables, then the file, then the defaults. `dashd config` shows the result and where each value came from; `dashd config push` does so for `push`.
- **Types.** Durations are strings (`"30s"`), numbers and `true`/`false` are plain JSON, and lists are the same comma-separated strings the flags take. A leading `~/` is your home directory. An unknown key or a wrong type stops dashd with an error that names the key.
- **Commands.** `serve` and `serve-and-scan` are separate commands with separate settings. A shared `db` does not apply to `push` and `status`, which keep their own `state-db`.
- **Command line only.** Flags that ask for a single run to do something (`-yes`, `-once`, `-resync`, `-sql`, `-since`, `-out`, everything specific to `prune`, `token` and `user`) and `-insecure-no-auth` are refused in the file. A shared `developer` is not used by `token`, `developer` or `user`.
- **Secrets.** Prefer the `-file` settings, which keep each token in its own file. dashd warns if a config file that holds a token can be read by other users.

## How it works

### Calls are stored, not summaries

The unit of storage is **one row per LLM request**. Every figure the dashboard shows is a rollup of those rows.

Storing individual calls keeps historical windows answerable even after old session logs are rotated away. When a session log disappears, its cost and token history are preserved and the session is marked *orphaned* rather than offering a broken transcript link.

```bash
dashd scan -interval 1h     # hourly, via cron
dashd serve                 # and serve from the same database
```

### Incremental scanning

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

### Live updates

An open dashboard refreshes itself when new data is stored: after a scan that found something, a push, a changed provider reading, a price refresh or an admin change. It redraws in place, at most every 15 seconds, and waits while you type, select text, have a menu open or move the pointer. The **Live updates** list at the top also offers a timed reload or off, which only marks the Refresh button; a choice you made before is kept.

- `GET /api/events` is a server-sent event stream carrying a version number and no usage. It needs the same access as the page, checked again before every message (at least every 25 seconds), so a revoked token or expired session ends it.
- Only visible tabs hold a connection, at most 3 for each browser and 256 in total. Without a stream, the page asks `/healthz` for changes once a minute.
- Through a reverse proxy it works as is with nginx's defaults. A proxy that buffers responses or closes them after less than 25 seconds of silence leaves the page on the one-minute check.
- Data written by another process, such as `dashd scan` from cron beside `dashd serve`, is not announced; it appears with the next change or reload.

### Pricing

[`models.json`](models.json) (refreshed with `dashd update-models`, or automatically with `-models-refresh 24h`) is the source of truth for model rates, backed by an embedded fallback table ([`internal/source/manual_pricing.json`](internal/source/manual_pricing.json)) and provider overrides ([`internal/source/pricing_overrides.json`](internal/source/pricing_overrides.json)).

Models without a known rate are recorded as **unpriced** rather than `$0.00` so unknown costs are never confused with free usage. Prices are kept as a history: a change applies from the day it is seen, and `dashd reprice` recomputes each call at the price in force when it was made. `dashd reprice -current-prices` applies today's prices to everything, and the System tab sets prices by hand.

A central server prices every pushed call itself, with its own table, and buckets days in its own timezone (`-tz`), so totals do not depend on which laptop sent them. Docker Compose defaults to UTC: set `DASHD_TZ` (e.g. `Australia/Melbourne`) so "Today" starts at your midnight, then run `dashd reprice` to move past calls to the right day. The dashboard warns when your browser and the server disagree.

### Display currency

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

## Development

```bash
make check          # fmt-check, go vet, staticcheck, go test -race ./..., coverage >= 80%, and the tray app
```

`make check` runs its steps in parallel, so read its exit status rather than its last lines.

Or run individual checks:

```bash
go test ./...
go test -race ./...
go vet ./...
gofmt -l .
```

See [CONTRIBUTING.md](CONTRIBUTING.md) for architecture notes and how to add a new agent source.

## Container usage

Images are published as `ghcr.io/tonym128/dashd`. Inside the container, `dashd` binds `127.0.0.1` by default.

```bash
# One-off scan without publishing the web UI
docker run --rm \
  -v "$HOME/.pi:/home/dashd/.pi:ro" \
  -v dashd-data:/var/lib/dashd \
  ghcr.io/tonym128/dashd scan
```

To expose the dashboard, bind a non-loopback address and give it a token (dashd refuses to start otherwise):

```bash
docker run -d -p 127.0.0.1:8753:8753 \
  -e DASHD_AUTH_TOKEN="$(openssl rand -hex 32)" \
  -v "$HOME/.claude:/home/dashd/.claude:ro" \
  -v dashd-data:/var/lib/dashd \
  ghcr.io/tonym128/dashd \
  serve-and-scan -addr 0.0.0.0:8753 \
    -models /usr/local/lib/dashd/models.json -db /var/lib/dashd/dashboard.db
```

Note that the container UID must match your local user to read `0700` agent directories, and the named volume must be owned by that UID. The image ships a baked-in price dump at `/usr/local/lib/dashd/models.json`.

### Sidecar push container

If your coding agents run inside another container, you can attach a `dashd push` sidecar sharing the agent's log volume and pointing at your central server:

```yaml
  dashd:
    image: ghcr.io/tonym128/dashd:latest
    restart: unless-stopped
    environment:
      DASHD_REMOTE: "http://dashd-server:8753"
      DASHD_INGEST_TOKEN: "${DASHD_INGEST_TOKEN:?set in .env}"
    command:
      - push
      - -interval=60s
      - -machine=my-service
      - -home=/agent
      - -state-db=/var/lib/dashd/push-state.db
      - -models=/usr/local/lib/dashd/models.json
    volumes:
      - dashd-state:/var/lib/dashd
      - agent-logs:/agent/.claude:ro
```

## Remote server & multi-machine push

Run `dashd serve` as a central server and push incremental logs from your **Linux**, **macOS** and **Windows** machines. Each session and call records its machine (`-machine`, default the hostname); the dashboard filters by machine and shows each one's health on the System tab.

### 1. Start the server

With [docker-compose.yml](docker-compose.yml), which requires both tokens:

```bash
export DASHD_AUTH_TOKEN="$(openssl rand -hex 32)"     # people and the browser
export DASHD_INGEST_TOKEN="$(openssl rand -hex 32)"   # push agents, write-only
docker compose up -d
```

Or natively: `curl -fsSL https://raw.githubusercontent.com/tonym128/dashd/main/packaging/install.sh | bash -s -- --server`.

### 2. Install the push agent on each machine

Give each machine the **ingest** token, not the dashboard token.

- **Linux & macOS**:
  ```bash
  curl -fsSL https://raw.githubusercontent.com/tonym128/dashd/main/packaging/install.sh | bash
  # unattended:
  curl -fsSL .../install.sh | bash -s -- --remote https://dashd.example.com --token-file ./ingest.token --yes
  ```
- **Windows (PowerShell)**:
  ```powershell
  irm https://raw.githubusercontent.com/tonym128/dashd/main/packaging/install.ps1 | iex
  ```

The installers verify the download against the release's signed `checksums.txt`, store the token in a file only you can read, and install a service that restarts itself (systemd user unit, LaunchAgent, or a hidden scheduled task). `dashd status` shows the agent's last push and last error.

When the server can't be reached (no network, a restart, a 5xx or 429, a token being fixed), the push agent keeps each batch in `push-outbox/` beside its state database and moves on, so usage survives even if the agent's own logs are rotated away while a laptop is offline. Queued batches are sent oldest first as soon as the server answers, before anything new. A batch the server refuses outright is set aside as `.rejected` rather than retried forever. The outbox holds at most 2,000 batches or 256 MiB; beyond that the agent waits and re-reads the logs instead. `dashd status` shows how many batches are queued. Options include `--redact-paths`, `--auto-update 24h`, `--version` and `--uninstall`; see `install.sh --help`.

Packages: release pages carry `.deb`, `.rpm` and Arch packages, and there is a source [PKGBUILD](packaging/aur/PKGBUILD). From v0.19.0, Homebrew and Scoop are updated by each release:

```bash
brew install --cask tonym128/tap/dashd                                # macOS and Linux
scoop bucket add tonym128 https://github.com/tonym128/scoop-bucket; scoop install dashd   # Windows
```

These install the binary only, not a service. Run `dashd update-models` once for current prices, then `dashd serve-and-scan`, or `dashd push` against a server.

## Upgrading & keeping up to date

### Central server (Docker)

Back up the database before major/schema-migrating upgrades, pull the latest image, and recreate the container (never run `docker compose down -v`, which deletes the database volume):

```bash
# Optional pre-upgrade backup (safe while serving)
docker exec dashd-server dashd backup -db /var/lib/dashd/dashboard.db -out /var/lib/dashd/pre-upgrade.bak

docker pull ghcr.io/tonym128/dashd:latest
docker compose up -d
```

To pin or roll back to a specific release, set `image: ghcr.io/tonym128/dashd:vX.Y.Z` in `docker-compose.yml`. A release that changes the schema also backs the database up on its own first, to `dashboard.db.bak-v<old version>` beside it. An older build refuses to open a newer schema, so roll back by [restoring the backup](#restoring-a-backup), not by pinning alone.

Upgrade the server before the push agents when a release adds fields that agents send: an older server ignores what it doesn't know.

### Host push agents & CLI binaries

```bash
dashd self-update
# Then restart your service manager:
systemctl --user restart dashd-push.service   # Linux (systemd)
# or pass --auto-update 24h to install.sh so push agents update themselves
```

`dashd-tray` checks for a new release daily and offers **Update to vX.Y.Z** in its menu; choosing it installs the release and restarts the app. With `-auto-update` (saved by `-save`) it installs new releases without asking. `dashd-tray -update` updates from the command line. The download is checked against the release's `dashd-tray_checksums.txt` first, and on macOS the whole app bundle is replaced. Its saved settings are kept.

### Restoring a backup

Stop everything that uses the database first: the server, and any scheduled `dashd scan`.

```bash
dashd restore -list                 # backups beside the database, and in -backup-dir if given
dashd restore -validate FILE        # validate one and compare it with the current database; changes nothing
dashd restore FILE                  # the same, then ask and replace it (-yes skips the question)

# Docker, with the compose file above
docker compose stop dashd
docker compose run --rm dashd restore -db /var/lib/dashd/dashboard.db /var/lib/dashd/pre-upgrade.bak
docker compose up -d
```

The backup must be a dashd database, pass SQLite's integrity check and have a schema version this build supports. The current database is saved beside the restored one as `dashboard.db.before-restore-<time>.bak`, with anything still in its WAL; restore that file to undo. Nothing removes these copies for you. If any step fails, the current database stays in place.

- **Usage since the backup.** The next scan reads what the logs gained since the backup, without counting anything twice. Push agents notice the change and resend their history. Calls whose logs are gone exist only in the saved copy.
- **Everything else goes back too.** Issued tokens and sign-on users are as they were, so check `dashd token list` and `dashd user list` for access you have revoked since. Calls pruned since the backup return, and calls sent to OpenTelemetry since are sent again.
- **Older schemas** are restored as they are. The next command that opens the database migrates it, so to go back to an older release, start that release next.
- **In-use check.** `restore` refuses while any process on the same system has the database open, even an idle server. It relies on file locks, which don't reach across machines on most network filesystems, or between a Docker Desktop container and its host. A server started in the instant the file is swapped can exit with an error; start it again.

### Keeping pricing current & verifying health

Run the server with `-models-refresh 24h` (enabled in [docker-compose.yml](docker-compose.yml)) so `models.json` refreshes daily and pushes updates to clients automatically. For local-only installs, run `dashd update-models && dashd reprice`.

Verify everything after an upgrade:

```bash
dashd -version
dashd status    # shows push agent health and central server version
dashd doctor    # checks logs, pricing, database and remote reachability
```

## Notes on the spending chart

A short dated note, such as "switched to Opus" or "new machine", puts the reason for a change in spend beside it. Days with notes carry a flag on the Overview's spending chart; hover over it or focus it to read them, or see the list below the chart. The weekly and monthly charts flag the week or month each note falls in.

- **Who:** everyone who can open the dashboard reads notes. Adding, editing and deleting them needs an admin, like budgets and the rest of what a server shares; on a server with no tokens, that is a browser on the same machine.
- **Scope:** a note is about everything, or about one project, machine or developer. A scoped note is hidden while a filter leaves out what it is about. A note about a developer is shown only to those who may see [that developer's usage](#team-features).
- **Dates** are days in the server's timezone, like the chart's, and cannot be in the future.
- **Limits:** one line of up to 200 characters, and 500 notes.

Notes are in the database, so every backup has them, and a digest lists those of its period. Notes about a developer are left out of a digest unless it is filtered to them. Through the API, with an admin token:

```bash
curl -H "Authorization: Bearer $ADMIN" -H 'Content-Type: application/json' \
  -d '{"action":"create","day":"2026-03-15","text":"switched to Opus","scope":"project","name":"/work/api"}' \
  http://127.0.0.1:8753/api/admin/notes
```

`update` takes the same fields plus the note's `id` and replaces them all; `delete` takes the `id`. `GET /api/notes` lists them.

## Plan limits

Subscribers to Claude Max or Pro, a ChatGPT plan, or Google AI Pro or Ultra (Gemini CLI, Antigravity) are held to usage windows rather than billed per token. Plan-limit tracking shows how much of each window is used, when it resets, the burn rate, and when the current pace would reach the limit. It appears on the Planning view, at `GET /api/limits`, through the `get_limits` MCP tool and in `dashd status`.

Windows are derived from the calls dashd already stores, combined across every machine that pushes to the server. Providers do not publish their limits in tokens and change them, so the limits are yours to set in a `-limits-file`. The numbers below are placeholders, not published plan limits:

```json
{
  "accounts": [
    {
      "name": "Claude Max",
      "plan": "Max 20x",
      "agents": ["claude"],
      "provider": "claude",
      "windows": [
        {"name": "5-hour", "kind": "block", "hours": 5, "limit_tokens": 220000000, "provider_window": "five_hour"},
        {"name": "weekly", "kind": "fixed", "hours": 168, "anchor": "2026-12-07T09:00:00Z", "limit_usd": 2500, "provider_window": "seven_day"}
      ]
    }
  ]
}
```

| Field | Meaning |
|---|---|
| `agents` | Agents whose calls count (`claude`, `codex`, `gemini`, `agy`, `opencode`, `pi`) |
| `machines` | Optional; only these machines' calls count. Omitted means every machine |
| `models` | Optional; only calls to these models count. A trailing `*` matches by prefix (`"gemini-*"`). For a provider that meters model groups separately |
| `exclude_cache_reads` | Leave cache-read tokens out of the token count |
| `kind: block` | Starts at the hour of the first call after the previous block ended and lasts `hours`, like Claude's 5-hour limit |
| `kind: fixed` | Repeats every `hours` from `anchor`, such as a weekly reset. The anchor is an instant, so a reset tied to local time moves by an hour across daylight-saving changes |
| `kind: rolling` | The last `hours`; it resets as the oldest call drops out |
| `limit_tokens`, `limit_usd` | The allowance in tokens, or in list-price dollars. With both set, the tighter one is used. With neither, usage is shown without a percentage |
| `provider`, `provider_window` | Match the provider's own reading to this window (see below) |

The token and dollar figures are estimates of what you have set. Tune them against the warnings your agent shows. A good way to calibrate is to note the provider's percentage for a window (Claude's `/usage`, or the reading below), then divide the list-price spend dashd shows for that window by it.

Claude and Antigravity report their own readings (below). For Codex and Gemini CLI, dashd's estimate is all there is. A window with no limit set still shows its usage, without a percentage.

### Alerts

With a webhook, ntfy topic or email address set, the server sends an alert when a window reaches each of the `-limit-alerts` thresholds (80%, 95% and 100% by default):

```
⚠️ dashd: Claude Pro 5-hour window is at 95% by the provider's own reading, resets in 1h20m; at this pace it reaches the limit in 40m.
```

- Each threshold alerts once.
- A window re-arms only when it drops 10 points below the first threshold, as it does at a reset. The gap stops a rolling window that hovers near a threshold from alerting again and again.
- Alerts use the provider's own reading wherever there is one.

Budget alerts and digests go the same way. There are three channels, which you can use alone or together:

| Channel | Set |
|---|---|
| Webhook (Slack, Discord, Mattermost) | `-webhook-url` |
| [ntfy](https://ntfy.sh) | `-ntfy-url` with the topic's URL, and `-ntfy-token-file` if the topic needs an access token |
| Email | `-email-to` (comma-separated), `-email-from`, `-smtp-server` and, if the server needs a sign-in, `-smtp-username` and `-smtp-password-file` |

As environment variables, which keep secrets off the command line:

```bash
DASHD_WEBHOOK_URL=https://hooks.slack.com/services/...

DASHD_NTFY_URL=https://ntfy.example.com/dashd-alerts
DASHD_NTFY_TOKEN=tk_...

DASHD_EMAIL_TO=you@example.com,team@example.com
DASHD_EMAIL_FROM=dashd@example.com
DASHD_SMTP_SERVER=smtp.example.com:587
DASHD_SMTP_USERNAME=dashd@example.com
DASHD_SMTP_PASSWORD=...
```

- **Failures:** each channel keeps its own record of what it has sent. One that is down is retried every 5 minutes, and the others are not sent the message again.
- **A new channel** is told about anything already over budget or past a threshold, and with `-digest-every` gets its first digest straight away.
- **ntfy:** digests and forecasts have default priority, a crossed budget or threshold high, and a limit reached or a proxy budget that blocks urgent. If you used the webhook with ntfy's template parameters, it still works; to switch, move the bare topic URL to `-ntfy-url` and unset `-webhook-url`, or you will get both.
- **Email:** messages are plain text. The connection is always encrypted: with TLS from the start on port 465, and with STARTTLS on any other port (587 if you give none). A server that offers no STARTTLS is refused. `-smtp-tls none` allows an unencrypted local relay, but never with a password.
- **Try it:** `dashd digest` with the same settings sends a digest to every channel at once.

The tray app also shows a desktop notification when any of its windows turns amber or red. Turn that off with `-notify=false`.

### Plan advisor

The Planning view, `GET /api/plan-advice` and `dashd plans` compare what your last whole calendar months would have cost per token with the fee of your subscription and of the same provider's other plans, and say which would have been cheapest.

```bash
dashd plans                                        # the last 3 whole months
dashd plans -months 6 -limits-file limits.json
dashd plans -remote https://dashd.example.com -read-token-file ~/.config/dashd/read.token
```

- **Every figure is an estimate.** Pay-per-token is your recorded calls at list prices. Use of a provider's web or phone apps isn't recorded, though it counts against a plan.
- **Prices come from a dated table.** Each fee was read from the provider's own pricing page, and the page and date are shown beside it. They are US dollars, billed monthly, before tax. The table covers Claude, ChatGPT (Codex), Google AI (Antigravity) and GitHub Copilot plans for one person.
- **Whether you would have fitted in a plan is mostly unknown, and dashd says so.** Providers rarely publish allowances in tokens. dashd makes the claim only from your own evidence: a limit in your `-limits-file`, or the provider's reading of your account, scaled by a multiple the provider publishes. Today only Claude publishes multiples that cover the coding agent. An answer near the limit is reported as too close to call.
- **Cheaper plans it can't vouch for are listed apart** and never named as the cheapest.
- Months still running, or in which your history starts, are shown but not compared. Calls to unpriced models are counted, and weaken the verdict. With several people's usage or a project, model or machine filter in view there is no verdict, because a fee covers one person's whole usage.

To tell it which plan you have, add it under Subscription value on the Planning view, or set `plan` on the account in the limits file (`"plan": "Claude Max"`). Your own fee is used where you gave one. Accounts that list separate `machines` are compared separately.

`-plans-file` changes the table, for local prices or a plan it lacks. An entry with a known `id` changes only the fields it gives:

```json
{
  "plans": [
    {"id": "claude-max", "monthly_usd": 110},
    {"id": "copilot-max", "remove": true},
    {"id": "acme-one", "provider": "Acme", "name": "Acme One", "monthly_usd": 15, "agents": ["opencode"], "source": "https://acme.example/pricing", "checked": "2026-12-01"}
  ]
}
```

The built-in entries are in [`internal/plans/plans.json`](internal/plans/plans.json).

### The provider's own reading (optional)

With `-provider-usage`, `dashd push` and `dashd serve-and-scan` read Claude's own utilization every 5 minutes from Anthropic's usage endpoint, using the OAuth token Claude Code keeps: in `~/.claude/.credentials.json` (or under `CLAUDE_CONFIG_DIR`) on Linux and Windows, and in the Keychain on macOS. The provider's figure is the one it enforces, so the Planning view shows it beside the derived one and uses it for warnings.

- It is off by default.
- The token is read for each request and sent only to `api.anthropic.com`. It is never refreshed, stored or pushed. Only the percentage and reset time go to the dashd server.
- An expired token is skipped until Claude Code next refreshes it.
- On macOS, dashd reads Claude Code's `Claude Code-credentials` Keychain item with the system's `security` tool, only when there is no credentials file. The first time, macOS asks whether `security` may read it; choose **Always Allow** so the question doesn't come back. If you choose Deny, or don't answer within a minute, dashd logs it once and doesn't ask again until it restarts.

**Antigravity.** Where Antigravity's CLI (`agy`) is installed, on `PATH` or in `~/.local/bin`, the same flag also runs `agy usage --json` every 5 minutes. agy fetches its quota with its own sign-in, so dashd never handles an Antigravity credential. Antigravity meters two model groups separately, each with a weekly and a 5-hour limit, so describe each group as its own account and match the windows to agy's bucket ids:

```json
{"name": "Antigravity Gemini", "plan": "Google AI Pro", "agents": ["agy"], "models": ["gemini-*"], "provider": "antigravity",
 "windows": [
   {"name": "weekly", "kind": "block", "hours": 168, "provider_window": "gemini-weekly"},
   {"name": "5-hour", "kind": "block", "hours": 5, "provider_window": "gemini-5h"}]},
{"name": "Antigravity Claude & GPT", "plan": "Google AI Pro", "agents": ["agy"], "models": ["claude-*", "gpt-*"], "provider": "antigravity",
 "windows": [
   {"name": "weekly", "kind": "block", "hours": 168, "provider_window": "3p-weekly"},
   {"name": "5-hour", "kind": "block", "hours": 5, "provider_window": "3p-5h"}]}
```

While the weekly limit is spent, agy turns that group's 5-hour limit off, and dashd leaves it out until it applies again. A machine with only one of the two agents reads that one, and logs nothing about the other.

```bash
dashd push -remote https://dashd.example.com -ingest-token-file ~/.config/dashd/ingest.token -provider-usage
dashd status -remote https://dashd.example.com -read-token-file ~/.config/dashd/read.token   # shows the windows
```

### Waiting for room

`dashd wait` holds a script back until a plan has room, so a batch job doesn't spend the allowance you need for the day:

```bash
dashd wait -limits-file ~/.config/dashd/limits.json -until-limit 50 && ./run-my-batch-job
dashd wait -remote https://dashd.example.com -read-token-file ~/.config/dashd/read.token \
  -account "Claude Max" -window 5-hour -until-limit 30 -max-wait 6h && ./run-my-batch-job
```

It exits 0 once every chosen window is at or below `-until-limit` percent. It reads the local database with `-limits-file`, or a server's own limits with `-remote` and a read token.

| Flag | Default | Meaning |
|---|---|---|
| `-until-limit` | `50` | The percentage to wait for, from 0 up to (not including) 100 |
| `-account`, `-agent`, `-window` | all | Which windows count: comma-separated account names, agents and window names from the limits file. A name that picks nothing is an error |
| `-max-wait` | `0` (no limit) | Give up after this long, such as `6h` |
| `-check` | off | Look once and exit with a code, without waiting |
| `-max-age` | `15m` | How old a figure may be and still count |
| `-quiet` | off | Print nothing but errors (and the `-json` result) |
| `-json` | off | Print the result as JSON: `result`, `until_percent`, `waited_seconds`, `error`, and each window's `state`, `percent`, `source`, `reset` and `reason` |

| Exit code | Meaning |
|---|---|
| `0` | There is room |
| `1` | It cannot run: no database or limits, a name that picks no window, or a refused token |
| `2` | Bad command line |
| `4` | `-max-wait` passed first |
| `5` | `-check` only: a window is above the level |
| `6` | `-check` only: a window's usage is unknown, or the server could not be reached |
| `130` | Interrupted by Ctrl-C or SIGTERM |

**Unknown is never room.** A window counts only on a figure that is known and current:

- While the provider's window is running, its own reading decides. If that reading is older than `-max-age`, the window is unknown, even when dashd's estimate is low: the estimate can't see usage outside dashd.
- With no reading, or once the window has reset since the last one, dashd's estimate decides. It needs a `limit_tokens` or `limit_usd`, and a clean scan, a healthy push or a new call within `-max-age`. If you scan from cron, set `-max-age` above the cron interval.
- With several machines pushing, one recent push is enough, because a machine that is switched off is not a fault. Usage on a machine that has stopped reporting is not seen.

It looks every minute, or sleeps towards the reset when that is all that can help, looking at least every 15 minutes. Server outages are retried and never count as room. Progress goes to stderr when the situation changes, and the result to stdout. The wait survives clock changes and suspend, and time spent suspended may not count towards `-max-wait`. A server older than this command does not say how recent its estimates are, so with one only provider readings count.

## Status line

`dashd line` prints one compact line for a status bar or prompt: today's cost, the current session's cost and the plan-limit window closest to its limit.

```
$4.12 today · $0.86 session · 42% 5-hour (resets 1h20m)
```

It reads the local database, or a central server with `-remote` and a read token (`GET /api/line`). A computed line is cached for `-line-ttl` (15s), and when the server cannot be reached the last line stands in for up to 10 minutes. On any failure it prints an empty line and exits 0, so it never puts an error into a prompt; add `-verbose` to see why.

`-template` takes a preset, `default`, `claude-code`, `tmux`, `prompt`, `full`, `tokens` or `json`, or a Go template over `.Today`, `.Session`, `.Week`, `.Month`, `.Tokens`, `.Output`, `.WeekTokens`, `.MonthTokens`, `.TPS`, `.Model`, `.ModelShare`, `.Calls`, `.Sessions`, `.Burn`, `.Limit`, `.LimitName`, `.Account`, `.Reset` (text, empty when unknown or zero) and `.TodayUSD`, `.SessionUSD`, `.WeekUSD`, `.MonthUSD`, `.TPSValue`, `.TokensN`, `.OutputN`, `.WeekTokensN`, `.MonthTokensN`, `.CallsN`, `.SessionsN`, `.LimitPercent` (numbers).

**Pick the segments.** `-fields` builds the line from named segments, in the order given, joined by `-separator` (` · `). A segment with nothing to show is left out.

```
$ dashd line -fields today,tokens,tps,model-share,limit
$4.12 today · 1.8M tok · 62 tok/s · claude-sonnet-4-5 71% · 42% 5-hour
```

| Field | Shows |
|---|---|
| `today`, `week`, `month` | Spend today, since Monday, since the 1st |
| `session` | The current session's spend (`-session`, or Claude Code's stdin) |
| `tokens`, `output` | Tokens today, all and output only |
| `week-tokens`, `month-tokens` | Tokens this week and month |
| `tps` | Output tokens per second of model time today, over calls that recorded their duration |
| `model`, `model-share` | Today's most-used model by calls, and with its share |
| `calls`, `sessions` | Calls and sessions today |
| `burn` | Today's spend per hour so far |
| `limit`, `reset` | The tightest plan-limit window, and when it resets |

The API renders lines too, so a status bar can be one `curl`: `GET /api/line?fields=today,tps&sep=%20|%20&output=text` returns just the text, `?format=<preset>` uses a preset (templates are CLI-only), and without `output=text` the JSON gains a `text` key next to the `today`, `week` and `month` periods.

**Claude Code.** `dashd line -install claude-code` shows the `statusLine` entry it will write into `~/.claude/settings.json`, asks before writing, and keeps a `.dashd-backup` of the old file. It carries over `-remote`, `-read-token-file`, `-db`, `-limits-file` and `-tz`. A token given inline with `-read-token` is refused, so the token is never written into settings. With this template, the session comes from the JSON Claude Code passes on stdin.

**tmux:**

```
set -g status-right '#(dashd line -template tmux)'
set -g status-interval 15
```

**zsh:** `RPROMPT='$(dashd line -template prompt)'` with `setopt PROMPT_SUBST`.

**starship:**

```toml
[custom.dashd]
command = "dashd line -template prompt"
when = true
```

**PowerShell:** inside `function prompt`, add `"$(dashd line -template prompt) "` to the string it returns.

## Terminal view

`dashd top` shows the dashboard's figures full screen in a terminal, for a server you reach over SSH or when you would rather not open a browser.

```
dashd top · Last 7 days · local                                       updated 14:15:11
Today $16.31 +12%   Last 7 days $79.52 +23%   Last 30 days $291.50 -21%
$79.52 spend · 2,518 calls · 67 sessions · 184.6M tokens · cache hit 96%
Daily ▂▇▄█▃▅▇  2026-12-06 to 2026-12-12
Limit max 5h █████████████▌       68% · resets in 1h20m

 1 Models  2 Projects  3 Agents  4 Sessions  5 Tools  6 Machines
Model                Cost  Share  Calls  Tokens  Tok/s
claude-opus-4-6    $35.74  44.9%    428   29.2M     63  █████████
claude-sonnet-4-5  $22.49  28.3%    473   30.6M     64  █████▋
```

- **Keys:** ←/→ (or `h`/`l`) change the period (today, 7 days, 30 days, this month, all time); Tab, Shift-Tab or `1` to `6` pick the table; ↑/↓, Page Up/Down, Home and End scroll it; `r` refreshes; `q` or Esc quits. It also refreshes every 10 seconds.
- **Where it reads:** the local database, or a server with `-remote` and a read token, through the same read API the dashboard uses, so the numbers match the dashboard's. Plan limits come from `-limits-file` locally, or the server's own.
- **Flags:** `-period` picks the starting period (default `7d`). `-project`, `-agent`, `-model` and `-only-machine` narrow every table.
- **Scripts:** with `-once`, or when the output is not a terminal, it prints one frame as plain text, sized by `COLUMNS` and `LINES` (default 100 by 40), and exits. Colour is off when `NO_COLOR` is set.

It needs no extra library: raw mode is a few system calls on Linux, macOS, the BSDs and Windows, and drawing is plain ANSI escape sequences.

## Tray & menu bar app

`dashd-tray` is an optional companion that puts today's spend and your plan-limit windows in the macOS menu bar, the Windows notification area or a Linux system tray. It uses the server's JSON API with a read token, so it works against a local `serve-and-scan` or a central server.

- **What it shows:**
  - The icon is dashd's gauge mark. Its arc fills to the tightest limit's percentage and turns amber at 80%, red at 100%, and grey when the server can't be reached. On macOS the menu bar also shows the amount and percentage.
    - A window that is spent and won't reset for more than a day, such as a weekly quota used up early, stays out of the icon. The icon follows the tightest of the rest, so one spent quota doesn't keep it red for days.
  - The menu lists today, the last 7 and 30 days and the month to date, each with its change against the period before. Below them, every limit window, tightest first, each with a 🟢, 🟡 or 🔴 dot and when it resets. Windows use the provider's own reading where there is one.
  - It also has **Open dashboard**, **Refresh now**, **Start at login** and **Quit**.
  - It shows a desktop notification when any window turns amber (80%) or red (100%), once per rise for each window; `-notify=false` turns this off. Linux uses `notify-send`, macOS `osascript` and Windows a PowerShell toast.
- **Install:** with Homebrew or Scoop, from the first release after v0.22.0:

  ```bash
  brew install --cask tonym128/tap/dashd-tray                               # macOS
  scoop bucket add tonym128 https://github.com/tonym128/scoop-bucket; scoop install dashd-tray   # Windows
  ```

  Or download `dashd-tray_<version>_<os>_<arch>` from the release.
  - On macOS, move **dashd tray.app** to Applications. It isn't notarized yet, so macOS blocks a downloaded copy the first time: open it once, then choose **Open Anyway** in System Settings → Privacy & Security (before macOS 15, right-click it and choose Open). The Homebrew cask takes care of this.
- **Configure once, then start at login:**

  ```bash
  dashd-tray -remote https://dashd.example.com -read-token-file ~/.config/dashd/read.token -save
  dashd-tray -autostart on      # LaunchAgent, XDG autostart entry or the Windows Run key
  dashd-tray -update            # install the latest release now
  ```

  Without `-save`, the flags apply to that run only. `DASHD_READ_TOKEN` works instead of a token file. The default server is `http://127.0.0.1:8753` and the default refresh is every minute (`-interval`).
- **Linux:** needs a desktop with StatusNotifierItem support: KDE, or GNOME with the AppIndicator extension, XFCE, Cinnamon and most others.

## On your phone

`/limits` is a small page with today's spend and every plan-limit window, tightest first, with its percentage and reset time. It follows the same sign-in and shows the same figures as the dashboard, and it refreshes every minute while it is on screen. Planning → Plan limits → **Phone view** links to it.

You can also install dashd as an app that opens on that page: in Chrome on Android, **⋮ → Add to Home screen → Install**; in Safari on iOS, **Share → Add to Home Screen**. The app has its own way to the full dashboard.

- **Installing needs HTTPS or `localhost`.** Browsers don't offer to install a page served over plain HTTP from another machine. Use `-tls-cert` and `-tls-key`, or put dashd behind something that terminates TLS, such as Tailscale Serve or Caddy. Over plain HTTP the page itself still works, and can be bookmarked.
- **Nothing is stored for offline use.** There is no service worker. If dashd can't be reached while the page is open, the last figures stay, marked with their time.
- **The home-screen icon doesn't show usage.** It's a fixed picture, because browsers can fetch it without signing in.

## Session analytics

dashd explains why usage cost what it did, not only how much:

- **Subagents** (Breakdowns → Subagents): cost, calls, tokens, average context and tool uses of the main agent against each subagent type. A session page links a subagent to its parent and lists the subagents a session spawned.
- **Tools** (Breakdowns → Tools): for each tool, the average and the costliest cost of the call that read one of its results, so the tools that feed expensive follow-up turns stand out.
- **Context pressure** (on each session page): prompt size per call (input plus cache read and write), with compactions marked and calls at 80% or more of the model's context window counted. The window comes from the OpenRouter catalogue in `models.json`; a model it does not list gets no limit line rather than a guessed one.
- **Efficiency** (Breakdowns → Efficiency): cache hit rate, cache savings in dollars, cost per thousand output tokens, cost per call and average context per call.

The same figures are at `GET /api/analytics`, through the `get_session_analytics` MCP tool and from `dashd insights -analytics [-session <id>] [-json]`.

Only counts, names and flags are stored: the subagent type, the number of tool calls a response asked for, and whether a call followed a compaction. No prompt or response text is read into the database. Subagents and compactions are recorded for Claude Code, which writes them to its logs; other agents' calls count as the main agent's. Upgrading re-reads Claude Code's logs still on disk once, to fill these in for past sessions.

## Usage by hour and weekday

The Overview has a heatmap of when usage happens: 24 hours by seven weekdays, for the page's range and filters, by cost, calls or tokens. Hours are in the server's timezone (`-tz`), the one days are bucketed in, and follow its clock changes.

A range rarely holds equal numbers of each weekday, so **Average** divides each cell by how many times that hour of that weekday came round in the range, quiet ones included. Days before the first stored call and hours still to come are not counted. Point at a cell, tap it or move with the arrow keys to read its total, its average and how many days it covers. On a narrow screen the hours run down the page.

The same grid is at `GET /api/heatmap?range=30d`. It does not show when plan limits ran high: dashd keeps only the latest provider reading of each limit window, not a history.

## Leaderboard

The Leaderboard view ranks models, agents, projects, repositories, machines or developers by cost, tokens, output tokens, calls or speed (output tokens per second of model time). It follows the page's filters. With a date range such as Last 7 days, each entry shows how many places it moved against the period of the same length just before (▲ 2, ▼ 1, or *new*). The top three get medals, and each row has a bar scaled to the leader.

Ranking by speed counts only entries with at least 30 seconds of timed calls, so one quick call doesn't top the board. Entries with nothing to rank (no cost, say) are left out.

Developers follow the Team view's rule. Those who keep their usage private are folded into one unranked *Private* row, and ranks are counted among the entries the viewer can see, so a gap in the numbering can't give a private developer's place away. Every other dimension still includes private usage.

The same board is at `GET /api/leaderboard?by=model&metric=cost&limit=10&range=7d` and through the `get_leaderboard` MCP tool.

## Cost by commit, branch and pull request

With `-git` on `serve-and-scan` or `push`, the Planning view ranks commits, branches or pull requests by what they cost. It follows the page's filters, sorts by any column, and links each commit and pull request to its page on github.com, gitlab.com, bitbucket.org or codeberg.org.

**It is an estimate.** No log says which commit a call led to. Each call is charged, whole, to at most one commit:

1. Claude Code records the git branch on every call. A call on a feature branch goes to the next commit on that branch within 14 days, and work after the last commit goes to the pull request until it is merged.
2. A call on `main`, `master` or `trunk` goes to the branch the same session went on to create, or else to the next commit made on that branch directly.
3. Other agents' calls, and those from before `-git` was on, go to the project's next commit within 3 days. The *By branch* column shows how much of each figure rests on a recorded branch rather than on time.

What matches nothing (work never committed, or not yet) is listed as *Unattributed*, so the parts add up to the same total as the rest of the dashboard. A rebased or amended commit is counted once. Commits with no recorded usage are counted, not listed. The branch view reports the branch the log recorded, so work started on `main` stays under `main` there.

Pull request numbers come only from the local repository: merge commits (`Merge pull request #12 from ...`), squash merges (`Title (#12)`) and pull request refs you have already fetched. dashd never contacts the host, and runs no git command that writes or fetches. A pull request merged by rebase leaves no number behind, and a commit is only on the host once it is pushed.

Commit subjects and branch names can be sensitive. Nothing of them is recorded without `-git`. With `-redact-titles`, `push` leaves subjects out and sends branch names other than `main`, `master` and `trunk` as hashes; `-redact-paths` covers the project paths. Developers who keep their usage private have their work counted in one unnamed *Private* row, as on the Team view.

The same ranking is at `GET /api/commits?by=commit&sort=cost&limit=100&range=30d`.

## Compare

The Compare view sets up to six machines, projects or developers side by side over the page's range and filters: spend, calls, sessions, tokens, cache hit rate and cost per call, each one's top models, projects and agents, and spend per day on one scale. Figures after the first column show their difference from it. **Compare side by side** on the Machines and Projects tables and in the Team view opens it, and the two with the highest spend are compared until you choose others.

The choice is in the address, so a comparison can be linked, bookmarked or kept as a saved view: `/?range=30d&compare=machine&with=laptop&with=build-box#compare`.

Developers follow the Team view's rule. Only yourself and those who share can be chosen (an admin can choose anyone), the rest are counted without names, and a link naming a private developer is refused.

The same data is at `GET /api/compare?by=machine&with=laptop&with=build-box&range=30d`. Repeat `with` for each one; leave it out for the two with the highest spend.

## Cost-saving recommendations

`dashd optimize` reads the stored calls and suggests changes that would have cost less, each with the spend it applies to and the savings it could bring. It covers the last 30 days unless you pass `-since`/`-until` or other filter flags. Findings come in three groups:

- **Fix now:** a setting to change. Subagents running on a model whose cheaper sibling (from the same provider, at most 70% of the price) would likely do, and models spending a large share of their output on reasoning tokens.
- **Habits:** how you work. Prompt caches rebuilt after a break longer than the cache lasts (5 minutes, or an hour for 1-hour writes), and calls carrying more than 100K tokens of context.
- **Worth knowing:** no change suggested yet. A main agent on a dear model where a cheaper sibling exists, and sessions that cost at least twice their project's average.

Each finding says whether its saving is **measured** (the extra you paid, priced from the stored calls) or **estimated** (the same calls re-priced on another model, which assumes it would have done the same work). Findings can overlap, so the total is an upper bound. Findings under $1 are left out, and the prices are the ones in force when each call was made.

```bash
dashd optimize                                   # last 30 days
dashd optimize -since 2026-11-01 -project dashd  # filtered
dashd optimize -json
dashd optimize -remote https://dashd.example.com -read-token-file ~/.config/dashd/read.token
```

The same report is at `GET /api/optimize` and through the `get_recommendations` MCP tool.

## OpenTelemetry export

`dashd otel` sends calls and tool calls to an OpenTelemetry collector over OTLP/HTTP (JSON), so agent spend can sit beside your other telemetry in Grafana, Honeycomb, Datadog or any backend that takes OTLP. Each call and each tool call is sent once: a ledger in the database records what the collector accepted, so the command can run from cron, and history that arrives late (a push from a laptop that was offline, a re-read log) still goes. A batch is marked as sent only after the collector accepts it, so a collector that is down is caught up on the next run.

```bash
dashd otel                                              # everything not yet sent, to http://localhost:4318
dashd otel -otel-endpoint https://otlp.example.com -otel-headers-file ~/.config/dashd/otel.headers
dashd otel -since 2026-12-01 -project /home/me/src/app  # the usual filter flags narrow what goes
dashd otel -out -                                       # print the first batch's requests; nothing is sent
dashd serve-and-scan -otel-every 1m                     # keep exporting while serving
```

| Flag | Default | Meaning |
|---|---|---|
| `-otel-endpoint` | `http://localhost:4318` | The collector's base URL; `/v1/traces` and `/v1/metrics` are added (also `OTEL_EXPORTER_OTLP_ENDPOINT`) |
| `-otel-headers-file` | none | Headers such as an API key, as `key=value,key=value` (also `OTEL_EXPORTER_OTLP_HEADERS`); there is no inline flag, to keep keys out of `ps` |
| `-otel-service-name` | `dashd` | The resource's `service.name` (also `OTEL_SERVICE_NAME`) |
| `-otel-signals` | `traces,metrics` | What to send |
| `-otel-every` | `0` | For `serve` and `serve-and-scan`: export on this interval |
| `-otel-reset` | off | Forget what was sent and send all matching history again |

**Traces.** Each session is one trace (its id is a hash of the session id). Each call is a `chat {model}` client span that ends when the call completed and starts its model time earlier, and each tool call is an `execute_tool {tool}` span, marked as an error when the tool failed. Spans carry the [GenAI semantic conventions](https://opentelemetry.io/docs/specs/semconv/gen-ai/)' attributes (`gen_ai.request.model`, `gen_ai.provider.name`, `gen_ai.conversation.id`, `gen_ai.usage.input_tokens` counting the whole prompt, `gen_ai.usage.output_tokens`, `gen_ai.usage.cache_read.input_tokens`, `gen_ai.usage.cache_creation.input_tokens`, `gen_ai.tool.name`) and dashd's own (`dashd.cost.usd`, `dashd.priced`, `dashd.agent`, `dashd.project`, `dashd.machine`, `dashd.developer`, `dashd.subagent`, `dashd.usage.reasoning_tokens`). A span's id is stable, so one sent twice after a lost response is the same span.

**Metrics.** Delta points covering the calls first sent since the export before: `gen_ai.client.token.usage` (the conventions' histogram of tokens per call, by model and input or output), and the sums `dashd.cost` (USD), `dashd.tokens` (by `dashd.token.type`: input, output, cache_read, cache_write, reasoning) and `dashd.calls`, each by model, agent, project, machine and developer. A point's interval is when it was exported, not when the calls were made; the spans carry the calls' own times.

No prompt, response, tool argument or file content is sent, because dashd stores none. Calls with no timestamp are not exported. Only OTLP/HTTP with JSON is spoken (not gRPC or protobuf), which collectors and most backends accept. The ledger is per record, not per signal, so a call sent with `-otel-signals metrics` is not sent again later as a span unless you `-otel-reset`. `dashd prune` drops ledger rows along with the calls they stand for.

## Read-only API, SQL queries & MCP

Give LLMs, scripts and external services a `-read-token` (`DASHD_READ_TOKEN` / `-read-token-file`), or an issued `read` token: it grants read-only access to the dashboard, read APIs, `/api/query` and `/mcp`, and refuses `/api/ingest`, `/api/reprice` and `/api/admin/*`. The Admin view's endpoints (`/api/admin/overview`, `/tokens`, `/users`, `/developers`) need an admin.

### Read-only HTTP JSON endpoints

All endpoints accept `Authorization: Bearer <token>` and the standard filter query parameters (`range`, `from`, `to`, `project`, `agent`, `model`, `machine`, `tag`):

| Endpoint | Returns |
|---|---|
| `GET /api/summary` | Full rollup payload (totals, burn windows, daily series, models, providers, projects, machines, tools, tags, facets, insights) |
| `GET /api/insights` | Ordered cost, efficiency, cache, budget and spike insights |
| `GET /api/optimize` | [Cost-saving recommendations](#cost-saving-recommendations), each with its spend, savings and whether the saving is measured or estimated; the last 30 days unless dates or `range` are given (`range=all` for everything) |
| `GET /api/digest?days=7` | Usage digest (`format=markdown` for raw Markdown, JSON by default) |
| `GET /api/stats` | Database totals, machines and per-source scan status |
| `GET /api/limits` | Plan-limit windows: usage, share of the limit, reset, burn rate, projected limit time, provider reading |
| `GET /api/plan-advice?months=3` | [Plan advisor](#plan-advisor): the last whole months per token, on your subscription and on the provider's other plans, with what is known about each |
| `GET /api/line?session=<id>` | The status-line summary: today's, the week's and the month's spend, tokens, speed and top model, a session's cost, the tightest limit window. `fields`, `sep`, `format` and `output=text` render the line |
| `GET /api/leaderboard?by=&metric=&limit=` | Ranks `model`, `agent`, `project`, `repo`, `machine` or `developer` by `cost`, `tokens`, `output`, `calls` or `tps`, with each entry's rank in the previous period; takes the usual filters |
| `GET /api/commits?by=&sort=&limit=` | Spend by `commit`, `branch` or `pr` (an estimate), sorted by `cost`, `tokens`, `calls` or `recent`, with what is unattributed; takes the usual filters |
| `GET /api/compare?by=&with=&with=` | Up to six of a `machine`, `project` or `developer` side by side: totals, cache hit rate, cost per call, top models, projects and agents, and daily spend; takes the usual filters |
| `GET /api/analytics?session=<id>` | Session analytics: main agent vs subagents, tool follow-up costs, efficiency; with `session`, its context pressure and subagent sessions |
| `GET /api/sessions` | Paginated sessions (`limit`, `offset`, `sort`, `q`) |
| `GET /api/activity?range=86400&step=3600` | Activity buckets over the last `range` seconds, at `step`-second resolution |
| `GET /api/heatmap` | Cost, calls and tokens by weekday and hour in the server's timezone: totals, averages, and how often each hour occurred in the range; takes the usual filters |
| `GET /api/whatif?target=<model>` | The filtered calls re-costed as if another model had answered them |
| `GET /api/team` | Developers and repositories, as this viewer may see them |
| `GET /api/notes` | [Notes on the spending chart](#notes-on-the-spending-chart) for the usual filters, as this viewer may see them |
| `GET /api/me` | Who the request is signed in as (token, single sign-on or open) |
| `GET /api/events` | [Live updates](#live-updates): a server-sent event stream of the data's version, no usage |
| `GET /metrics` | Prometheus text format: stored totals as gauges, scan and ingest status |
| `GET /healthz` | Unauthenticated liveness probe: counts and timestamps only |
| `GET /api/export?kind=calls&format=json` | Streaming CSV/JSON export (`kind=calls\|sessions\|projects\|models\|machines\|daily\|tools\|tags`) |
| `GET /api/schema` | SQLite tables, views and columns |
| `POST /api/query` (`{"sql":"...","limit":500}`) | Single read-only SQL query (`SELECT`, `WITH`, `EXPLAIN`) enforced with `PRAGMA query_only = ON`, 10s timeout and row cap (also `GET /api/query?sql=...`) |

### Remote CLI & `query`

`stats`, `insights`, `optimize`, `digest`, `export` and `query` work against a remote server with `-remote` + `-read-token-file` (or `-auth-token-file`) without needing a local database:

```bash
dashd stats    -remote https://dashd.example.com -read-token-file ~/.config/dashd/read.token
dashd insights -remote https://dashd.example.com -read-token-file ~/.config/dashd/read.token
dashd query    -remote https://dashd.example.com -read-token-file ~/.config/dashd/read.token -schema
dashd query    -remote https://dashd.example.com -read-token-file ~/.config/dashd/read.token \
  -sql "SELECT model, COUNT(*) AS calls, ROUND(SUM(cost_usd),2) AS usd FROM call GROUP BY model ORDER BY usd DESC LIMIT 10"
```

### Model Context Protocol (MCP)

An [agent skill](skills/dashd/SKILL.md) in this repository teaches Claude Code and other agents when to use these tools and how. Copy `skills/dashd` into `~/.claude/skills/` (or a project's `.claude/skills/`).

`dashd` exposes eleven read-only MCP tools (`get_summary`, `list_sessions`, `get_insights`, `get_recommendations`, `get_digest`, `get_limits`, `get_session_analytics`, `get_team`, `get_leaderboard`, `get_schema`, `query_sql`) over both **stdio** and **Streamable HTTP** (`POST /mcp`):

```json
{
  "mcpServers": {
    "dashd": {
      "command": "dashd",
      "args": [
        "mcp",
        "-remote", "https://dashd.example.com",
        "-read-token-file", "/home/you/.config/dashd/read.token"
      ]
    }
  }
}
```

Omit `-remote` to run `dashd mcp` directly against the local SQLite database. For clients that support remote **Streamable HTTP MCP**, point directly at `POST https://dashd.example.com/mcp` with `Authorization: Bearer <read-token>` (no local binary required):

```json
{
  "mcpServers": {
    "dashd": {
      "url": "https://dashd.example.com/mcp",
      "headers": {
        "Authorization": "Bearer YOUR_READ_TOKEN"
      }
    }
  }
}
```

## Proxy for Ollama, `llama-server` & direct APIs

Use `dashd proxy` to capture token usage and timing for local inference engines (`ollama`, `llama-server`) and direct OpenAI/Anthropic API clients that do not write session logs to disk:

```bash
# Proxy local Ollama (:11434) on :8754, mark calls $0 (-free), and push to your central server:
dashd proxy \
  -upstream http://127.0.0.1:11434 \
  -listen 127.0.0.1:8754 \
  -free \
  -remote https://dashd.example.com \
  -ingest-token-file ~/.config/dashd/ingest.token
```

- **Streaming & protocols:** transparently passes through SSE (`text/event-stream`), NDJSON (`application/x-ndjson`), and JSON for OpenAI (`/v1/chat/completions`, `/v1/completions`, `/v1/responses`), Ollama (`/api/chat`, `/api/generate`), `llama-server` (`timings`), and Anthropic (`/v1/messages`).
- **No double-counting:** requests carrying `X-Dashd-Skip: 1` or a scanned coding-harness `User-Agent` (`-skip-agents`, default: `opencode,claude-code,claude-cli,codex,gemini-cli,antigravity,pi-agent`) are forwarded without recording.
- **Per-request attribution:** optional headers `X-Dashd-Project`, `X-Dashd-Session`, and `X-Dashd-Agent` tag calls and are stripped before forwarding upstream.
- **Server outages:** with `-remote`, calls the server can't take are kept on disk in `proxy-outbox/`, in the directory of `-db`, and sent oldest first when it's back, so they survive a proxy restart. This is the push agent's outbox in a separate directory. In a container, put that directory on a volume (for example `-db /var/lib/dashd/dashboard.db` with `/var/lib/dashd` mounted) so the queue also survives the container being recreated.

### Response time and time to first token

The proxy times each call it records, and the Models table shows the median and 95th percentile per model. Agent logs carry no such timing, so the **Measured** column says how many of a model's calls the figures cover, and a model with none shows a dash.

- **Response:** from the moment the proxy starts forwarding the request until the last byte of the response arrives. It includes connecting and sending the request body.
- **First token:** from the same moment until the first generated content has arrived: text, reasoning or a tool call, not the events that only open the stream. Only streamed responses have one.
- **Not measured:** calls that failed or were cut off, were cancelled, were retried (by the proxy's connection, or by an SDK that sends `X-Stainless-Retry-Count`), or were delayed by a budget. Their timing is left empty, never zero.
- **Percentiles:** by nearest rank, so each is the time of a real call. With fewer than 20 measured calls, the 95th percentile is the slowest one.
- **Not the same as tokens/s:** that figure divides output tokens by the model time a log or engine reports (for Ollama and `llama-server`, their own timings), and covers scanned agents too.

The proxy forwards each piece as it arrives and looks into it only once the response is over, so measuring does not delay a stream. `GET /api/summary` and the models export carry the figures per model (`response_calls`, `response_p50`, `response_p95` and the same for `first_token_`, in seconds); the calls export and the `call` table have `response_seconds` and `first_token_seconds`, empty when not measured.

**Upgrading:** upgrade the server first, then the proxies. An older proxy keeps working with a newer server, and so do calls it had queued in its outbox; they have no latency. A newer proxy also works with an older server, but that server drops the latency of the calls it receives, and it can't be recovered later.

### Budget enforcement

Budgets on the dashboard only alert. With `-budgets-file`, the proxy can also **stop or slow** requests once a budget is spent. This applies only to traffic routed through `dashd proxy`. Agents that call their vendor directly still count toward a budget, but can only be alerted on.

```json
{"budgets": [
  {"name": "daily cap", "period": "day", "scope": "all", "limit_usd": 20, "action": "block"},
  {"name": "gpt-5 weekly", "period": "week", "scope": "model", "match": "gpt-5*", "limit_usd": 50,
   "action": "throttle", "throttle": {"delay": "2s", "max_per_minute": 10}},
  {"name": "client A", "period": "month", "scope": "tag", "match": "clientA", "limit_usd": 300,
   "soft_percent": 70, "action": "alert"}
]}
```

- **Fields:**
  - `period`: `day`, `week` (from Monday) or `month`, in local time or `-tz`.
  - `scope`: `all`, `agent`, `model` (a trailing `*` matches by prefix), `machine`, `developer`, `project` (a path prefix) or `tag` (from `-tags-file`). For a per-project budget across a team, use `tag` or `project`.
  - Thresholds: `soft_percent` (default 80, `0` turns it off) only alerts. `hard_percent` (default 100) takes the action.
- **Actions:**
  - `alert` only alerts.
  - `throttle` waits `delay` before each request, and/or answers 429 with `Retry-After` beyond `max_per_minute`.
  - `block` answers 429 before the request reaches the provider, with a message in the client's own error format (OpenAI, Anthropic or Ollama) and a `Retry-After` set to the period's reset.
- **Counting:** each recorded call counts the moment it is recorded. A request already streaming when a budget is crossed is allowed to finish.
  - In local mode the ledger also re-reads stored spend every 30 seconds, so scanned agents count too.
  - With `-remote` it counts the proxy's own calls (priced locally for the purpose) and keeps them in `proxy-budgets.json` beside `-state-db`, so a restart does not reset a spent budget.
- **Skipped requests:** they are still subject to budgets, so `X-Dashd-Skip` cannot get around a block. They are still not recorded, so nothing is counted twice.
- **Events:** soft alerts, blocks and throttles are logged, appended to `budget-events.jsonl` (beside the database, or beside `-state-db` with `-remote`) and sent to the webhook, ntfy topic and email addresses that are set (see [Alerts](#alerts)).
- **Overrides:** with `-admin-token`, an admin can lift a budget for a while. The override is logged as an event with its reason:

```bash
curl -H "Authorization: Bearer $ADMIN" http://127.0.0.1:8754/_dashd/budgets          # spend, limit, state
curl -H "Authorization: Bearer $ADMIN" -d '{"budget":"daily cap","for":"2h","reason":"release"}' \
  http://127.0.0.1:8754/_dashd/budgets/override                                      # "*" for all; "for":"0" clears
```

- **Changes:** the proxy re-reads its budgets file every 10 seconds, so an edit needs no restart. A file that is missing or not valid leaves the previous budgets in force and logs a warning. A budget that is new, or whose period, scope or match changed, starts from stored spend, or from zero with `-remote`.

#### Editing budgets in the dashboard

The Admin view adds, edits and deletes budgets, with each one's current use beside it. It needs admin access.

- **Overall budgets** (daily and monthly) only alert. They are kept in the database. `-daily-budget` and `-monthly-budget` override them, and the page says so when they do.
- **Proxy budgets** are edited in the server's own `-budgets-file`. Start the server and a proxy **on the same machine** with the same file:

  ```bash
  dashd serve -budgets-file /var/lib/dashd/budgets.json …
  dashd proxy -budgets-file /var/lib/dashd/budgets.json -upstream …
  ```

  The server never sends budgets to a proxy. One on another machine reads its own file, which you edit there. The spend shown is what the server has recorded; a proxy with `-remote` counts only its own calls, so it can differ.
- **Hand edits are safe:** a change keeps the file's permissions, owner, key order and any fields dashd does not know, and is refused if the file changed since the page read it. The server must be able to write to the file's directory; in a container, mount the directory, not the file alone.

## Team features

Several people can push to one server. Each person's usage is attributed to them, projects are combined across checkouts by git remote, and each developer decides whether the team sees their figures.

- **Issue a token per developer** on the server, instead of hand-editing token files. Each token is shown once; dashd stores only its SHA-256 hash.

  ```bash
  docker exec dashd-server dashd token create -role ingest -developer alice   # for alice's push agent
  docker exec dashd-server dashd token create -role read -developer alice     # alice's dashboard sign-in
  docker exec dashd-server dashd token create -role admin -label ops          # sees everyone
  docker exec dashd-server dashd token list
  docker exec dashd-server dashd token revoke -id tok_…
  ```

  Roles are `ingest` (push only; `-machine` also binds it to one machine), `read` (dashboard and read APIs) and `admin`. Issuing a `read` or `admin` token turns on sign-in for the dashboard; an `ingest` token alone only protects pushing. A server with no tokens of any kind stays open, as before.
- **Attribution:** an ingest token issued to a developer decides the developer of everything it pushes, whatever the payload says, so no one can report as someone else. With a shared `-ingest-token`, the push agent's `-developer alice` names the developer instead.
- **The server's own user:** start the server with `-default-developer admin` (or `DASHD_DEFAULT_DEVELOPER=admin`) and usage that names nobody, from the shared `-ingest-token` without `-developer` or the server's own scans, is `admin`'s. Signing in with the server's own `-auth-token`, `-read-token` or `-admin-token` is signing in as `admin`, so you appear on the Team view and the leaderboard as yourself. Issued tokens and single sign-on users are unaffected. Usage pushed before then names nobody: `dashd developer assign -developer admin` gives it to `admin` (back up first; it can't be undone).
- **Projects by repository:** push agents send each project's `origin` remote (host and path only; credentials are stripped). The Team view combines checkouts of the same repository on different machines and paths.
- **Privacy:** each developer's usage is **private by default**. It counts toward every total, project and repository figure, but their name and per-person figures appear only to them and to admins. On the Team view, private developers are one unnamed "Private (N developers)" row. A developer opts in with the toggle on the Team view (`POST /api/me/sharing`), or an admin runs `dashd developer share -developer alice` (`unshare` reverses it; `developer list` shows who shares).
  - Filtering by a private developer (`?developer=carol`) is refused with 403 for other viewers.
  - Raw SQL (`/api/query`, `/api/schema`, and the MCP `query_sql` and `get_schema` tools) reaches every row, so it needs an admin token while anyone is private.
- **Leaderboards:** the Team view, `GET /api/team` and the MCP `get_team` tool list developers and repositories by cost. The [Leaderboard](#leaderboard) view ranks developers by tokens, calls or speed too, with movement since the previous period.
- **Budgets:** `"scope": "developer"` limits one person's spend. A proxy started with `-developer` attributes its calls.

## Admin view & single sign-on

Admins get an **Admin** tab on the dashboard. On a server with no tokens, it is offered only to browsers on the same machine. From it you can:

- **Tokens:** issue ingest, read and admin tokens (shown once), and revoke them. This is the same as `dashd token`.
- **Single sign-on users:** add people, change their role (`read` or `admin`) and developer, disable them, sign them out of every browser, or remove them.
- **Developers:** share a developer's usage with the team, or make it private again.
- **Server:** version, schema, database size and how sign-in is configured, next to the existing maintenance tools.

dashd refuses any change that would leave no way to sign in as an admin. That covers revoking the last admin token, demoting or disabling the last admin user, and issuing a first `read` token (which turns sign-in on) while no admin credential exists.

### Single sign-on (OpenID Connect)

Any OpenID Connect provider works, for example Google, Microsoft Entra ID, Okta, Authentik, Keycloak or Tailscale's `tsidp`. Register a web application with the redirect URI `https://<your dashd>/auth/sso/callback`, then:

```bash
dashd serve -oidc-issuer https://accounts.google.com -oidc-client-id <id> \
  -oidc-client-secret-file /run/secrets/oidc -public-url https://dashd.example.com \
  -oidc-admins you@example.com -oidc-allowed-domains example.com -oidc-name Google
```

- **Who can sign in:**
  - Users added in the Admin view or with `dashd user add -email alice@example.com [-role admin] [-developer alice]`.
  - `-oidc-admins`, who are always admins. This is how the first admin gets in.
  - With `-oidc-allowed-domains`, anyone with a verified email at those domains, as a read-only user.
  - Everyone else is refused with a message asking them to contact an admin. An email address the provider has not verified is always refused.
- **Developer:** a new user is linked to the developer named by their email address, so their own private usage is visible to them. Set `-developer` (or edit it in the Admin view) to link them to the developer their ingest token pushes as.
- **Accounts:** a user is tied to the first provider account that signs in with their email. If the provider recreates the account, use Reset in the Admin view.
- **Sessions:** last `-oidc-session-ttl` (default 7 days). Only a hash is stored in the database, so signing a user out or disabling them takes effect at once.
- **Other credentials:** tokens keep working alongside single sign-on, for push agents, scripts and the MCP server.
- **Provider requirements:** the provider must use https. The ID token is checked against the provider's published keys (RS, PS, ES and EdDSA algorithms), along with its issuer, audience, expiry and nonce. The sign-in uses the authorization code flow with PKCE.
- **`-public-url`:** sets the redirect URI. Without it, the URI is derived from the request's host, and from `X-Forwarded-Proto` with `-trust-proxy`.

## Security

By default, `dashd` binds to `127.0.0.1` with no authentication, refuses cross-site writes and DNS-rebinding requests, and does not accept pushes. A non-loopback address needs a token: browsers sign in at `/login`, API clients send `Authorization: Bearer <token>`. See [SECURITY.md](SECURITY.md) for the roles, token files and threat model.
