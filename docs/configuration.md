# Commands and settings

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
| `restore FILE` | Check a backup and put it back in place of the database, saving the current one first (`-validate`, `-list`, `-yes`); see [Restoring a backup](install.md#restoring-a-backup) |
| `export` | Write calls as CSV or JSON (`-format`, `-out`, filter flags; supports `-remote`) |
| `digest` | Print a Markdown usage digest, or send it to `-webhook-url`, `-ntfy-url` and `-email-to` (supports `-remote`) |
| `otel` | Send calls and tool calls not yet exported to an [OpenTelemetry](api.md#opentelemetry-export) collector as traces and metrics (filter flags; `-out` prints instead of sending) |
| `insights` | Print usage insights (`-json`, filter flags; supports `-remote`); `-analytics` prints [session analytics](dashboard.md#session-analytics) instead |
| `optimize` | Print [cost-saving recommendations](dashboard.md#cost-saving-recommendations) with the savings each could bring, for the last 30 days unless filter flags say otherwise (`-json`; supports `-remote`) |
| `plans` | Compare what the last whole months would have cost per token with your subscription and the provider's others (`-months`, `-json`; supports `-remote`); see [Plan advisor](limits.md#plan-advisor) |
| `top` | Full-screen terminal view of spend: periods, models, projects, agents, sessions, tools, machines and plan limits (local DB or `-remote`); see [Terminal view](status-line.md#terminal-view) |
| `query` | Run a read-only SQL query (`-sql`) or inspect `-schema` (local DB or `-remote`) |
| `mcp` | Run a read-only Model Context Protocol (MCP) server over stdio (local DB or `-remote`) |
| `proxy` | Transparent HTTP proxy for `ollama`, `llama-server`, OpenAI and Anthropic APIs (local DB or `-remote`) |
| `update-models` | Download the latest OpenRouter model pricing to `-models` |
| `self-update` | Install the latest release (checksum-verified, never downgrades) |
| `doctor` | Check agent logs, pricing, the database and the remote server; `-probe <agent>` dry-runs one agent's parser |
| `config` | Print the settings in effect and where each came from, secrets hidden (`config push` for another command's); see [Config file](#config-file) |
| `stats` | Print a summary of the database and the last scan of each source (supports `-remote`) |
| `line` | Print one status line for Claude Code, tmux or a prompt: spend, tokens, speed, top model, plan limit (`-fields`, `-template`; supports `-remote`); see [Status line](status-line.md#status-line) |
| `wait` | Block until plan-limit windows are at or below `-until-limit` percent, then exit 0, for scripts and batch jobs (local DB or `-remote`); see [Waiting for room](limits.md#waiting-for-room) |
| `token` | `create`, `list` or `revoke` issued tokens (`-role ingest\|read\|admin`, `-developer`, `-machine`, `-label`); see [Team features](team.md#team-features) |
| `developer` | `list` developers, `share` / `unshare` one's usage with the team, or `assign` usage that names nobody to `-developer` |
| `user` | `list`, `add`, `remove` or `signout` single sign-on users (`-email`, `-role`, `-developer`, `-disabled`); see [Single sign-on](team.md#single-sign-on-openid-connect) |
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
| `-currency`, `-exchange-rate` | US dollars | Show amounts in another currency (also `DASHD_CURRENCY`, `DASHD_EXCHANGE_RATE`); see [Display currency](how-it-works.md#display-currency) |
| `-interval` | `30s` | How often to scan or push |
| `-home` | `$HOME` | Where to look for agent logs |
| `-unverified-agents` | none | For `serve-and-scan`, `scan` and `push`: also read agents with unverified parsers, `all` or a comma-separated list (also `DASHD_UNVERIFIED_AGENTS`) |
| `-machine` | hostname | Machine name attached to scanned sessions and calls |
| `-remote` | none | Server URL for `push`, `stats`, `insights`, `optimize`, `digest`, `export`, `query`, `mcp`, `top` and `wait` (also `DASHD_REMOTE`) |
| `-redact-paths` | `none` | For `push`: `home`, `basename` or `hash` project paths before sending |
| `-models` | next to the binary, `~/.local/share/dashd`, `/usr/share/dashd` | OpenRouter price dump |
| `-models-refresh` | `0` | Auto-update `models.json` on this interval (e.g. `24h`) and reprice |
| `-backup-every`, `-backup-keep`, `-backup-dir` | off, `7`, beside the database | Rotating automatic backups |
| `-git` | off | Read commit hashes, times, subjects, branches and pull request numbers in the projects agents worked in, and the branch each call was made on, for [cost by commit](dashboard.md#cost-by-commit-branch-and-pull-request); `push` sends them |
| `-daily-budget`, `-monthly-budget` | none | Budget alerts in the UI and by webhook, ntfy or email where set. Overrides the budget set in the [Admin view](proxy.md#editing-budgets-in-the-dashboard) |
| `-webhook-url`, `-digest-every` | none | Budget and plan-limit alerts and periodic digests to Slack/Discord-style webhooks |
| `-ntfy-url`, `-ntfy-token-file` | none | The same to an ntfy topic; see [Alerts](limits.md#alerts) |
| `-email-to`, `-email-from`, `-smtp-server`, `-smtp-tls`, `-smtp-username`, `-smtp-password-file` | none | The same by email; see [Alerts](limits.md#alerts) |
| `-limit-alerts` | `80,95,100` | With `-limits-file` and any of the three channels, the percentages at which a plan-limit window alerts; `off` disables |
| `-tags-file` | none | JSON `{ "tag": ["/project/prefix", ...] }` for cost-centre reporting |
| `-limits-file` | none | Subscription accounts and their usage windows; see [Plan limits](limits.md) |
| `-plans-file` | none | Changes to the built-in table of subscription prices; see [Plan advisor](limits.md#plan-advisor) |
| `-provider-usage` | off | For `push` and `serve-and-scan`, read Claude's and Antigravity's own limit utilization (Claude Code's local OAuth token; `agy usage`) |
| `-developer` | none | Who scanned, pushed or proxied usage belongs to (an issued ingest token's developer overrides it) |
| `-default-developer` | none | For a server: who usage belongs to when nothing names a developer, and who its own tokens sign in as (also `DASHD_DEFAULT_DEVELOPER`); see [Team features](team.md#team-features) |
| `-oidc-issuer`, `-oidc-client-id`, `-oidc-client-secret-file`, `-public-url` | none | Sign-in with OpenID Connect; see [Single sign-on](team.md#single-sign-on-openid-connect) |
| `-otel-every` | `0` | For `serve` and `serve-and-scan`, export new calls to an OpenTelemetry collector on this interval; see [OpenTelemetry export](api.md#opentelemetry-export) |
| `-budgets-file` | none | For `proxy`, budgets to alert on, throttle or block; for a server, the same file, to edit in the Admin view. See [Budget enforcement](proxy.md#budget-enforcement) |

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
