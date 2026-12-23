# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.23.0] - 2026-12-23

**Upgrade the server before the machines that push to it.** Databases move to schema version 21 the first time this version opens them. dashd saves a copy beside the database first, and older versions cannot open the new one.

### Added

- **Compare view:** machines, projects or developers side by side over the current range and filters, with spend, tokens, cache hit rate, cost per call, top models, projects and agents, and daily spend. Linkable, and at `GET /api/compare`. Developers stay private unless they share.
- **Cost by commit, branch and pull request:** the Planning view and `GET /api/commits` rank them by estimated cost, with unattributed spend shown and links to known hosts. `-git` now also records branches, pull request numbers and the branch of each Claude Code call.
- **Budgets in the dashboard:** the Admin view adds, edits and deletes the overall daily and monthly budgets and, on a server started with `-budgets-file`, the proxy's alert, throttle and block budgets, showing each one's current use. `-daily-budget` and `-monthly-budget` override the ones set there.
- **Plan advisor** on the Planning view, at `GET /api/plan-advice` and as `dashd plans`: compares what the last whole months would have cost per token with your subscription and the provider's other plans. Prices are dated and sourced, `-plans-file` overrides them, and whether usage would have fitted in a plan is claimed only where your own limits or readings support it.
- **ntfy and email alerts:** budget and plan-limit alerts, proxy budget events and digests can go to an ntfy topic (`-ntfy-url`) and by email (`-email-to`, `-email-from`, `-smtp-server`), alongside or instead of `-webhook-url`. Each channel is retried on its own, so one that is down does not repeat messages on the others.
- **Live updates:** an open dashboard refreshes in place when new data is stored, and waits while you are using it. This is the default unless you had chosen an auto-refresh setting. `GET /api/events` is the stream behind it; it carries no usage.
- **Display currency:** `-currency AUD -exchange-rate 1.52` shows amounts in another currency at a rate you set, in the dashboard, alerts, commands, status line and tray app. Stored costs, exports, metrics and the API's figures stay in US dollars.
- **On your phone:** `/limits` is a small page with today's spend and every plan-limit window, tightest first, and dashd can be installed as an app that opens on it. Installing needs HTTPS or `localhost`.
- **Usage by hour and weekday:** a heatmap on the Overview by cost, calls or tokens, as totals or averages, in the server's timezone. Also at `GET /api/heatmap`.
- **Notes on the spending chart:** a short dated note, such as "switched to Opus", flags its day, week or month on the chart. A note can be about one project, machine or developer; one about a private developer is shown only to those who may see them. Admins write them; `GET /api/notes` lists them, and digests include them.
- **Response time and time to first token** for calls through `dashd proxy`: the Models table, `/api/summary` and exports show the median and 95th percentile per model, with how many calls were measured.
- **`dashd wait`:** `dashd wait -until-limit 50 && ./job` holds a script until your plan limits have room, locally or with `-remote`. Unknown or stale readings never count as room. `/api/limits` windows report `agents`, `data_at` and `stale_provider`.
- **`dashd restore FILE`** checks a backup, compares it with the current database, and puts it back after saving the current one beside it. It refuses while dashd has the database open.
- **Config file:** any setting, shared or per command, in JSON (`-config`, `DASHD_CONFIG`, or `dashd/config.json` in the user config directory). The command line and environment still win. `dashd config` prints the settings in effect and where each came from, with secrets hidden.
- **Shell completion:** `dashd completion bash`, `zsh` or `fish`.
- **Homebrew and Scoop for the tray app.** Each release updates a `dashd-tray` cask (`brew install --cask tonym128/tap/dashd-tray`, macOS) and Scoop manifest (`scoop install dashd-tray`, Windows) beside dashd's own. The app still updates itself.
- The release workflow can sign the macOS tray app with a Developer ID certificate, notarize it and staple the ticket. It does so once the signing secrets are configured; until then the app stays ad-hoc signed.

### Changed

- **Agents with unverified parsers are read only when asked for:** Cursor, GitHub Copilot CLI, Factory Droid, Kiro CLI, Goose, Roo Code, Kilo Code, OpenClaw, Hermes Agent, Grok Build, Kimi Code, Qwen Code, DeepSeek Harness, Cline and ZCode need `-unverified-agents` with `all` or a list (also `DASHD_UNVERIFIED_AGENTS`). Any that your database or push agent has already read stay on, so upgrading loses nothing. Logs that are found but skipped are named in the log, `dashd doctor`, `dashd status` and the Sources panel.
- **Prices refreshed on 23 December 2026,** with Claude Opus 5.6 and Sonnet 5.6, GPT-6.3 Astra and Gemini Helium. Antigravity's short names for Gemini 4 models (Gemini Neon, Hydrogen, Carbon and Argon) have a price, and the built-in table covers Meta's Muse models and GPT-5.4 mini, nano and pro. Run `dashd reprice` for calls recorded without one.
- Long counts and rates carry thousands separators everywhere, including chart tooltips, the session page and the commands. Scripts that read figures out of `dashd stats` should use the API or `dashd export`.
- Cost per commit follows the recorded branch where there is one. `-redact-titles` also hashes branch names.
- `dashd proxy` re-reads `-budgets-file` while running, so budget changes need no restart. A file that is missing or not valid leaves the previous budgets in force.
- The container image holds the same binary as the release archives, instead of a second build of the same source.
- The README is short; its detail moved to pages under [`docs/`](docs/).

### Fixed

- `dashd proxy` no longer cuts short a streamed response when the upstream answers very quickly; those calls also went unrecorded.
- `dashd proxy` records gzipped responses, and non-streamed ones longer than 64 KB.
- Models with no fixed price are unpriced instead of free. Without `models.json`, an unknown Claude version is unpriced instead of charged as an older one.
- Commit subjects of developers who keep their usage private are no longer shown to other viewers.
- Webhook delivery errors no longer write the webhook URL, which often carries a secret, to the log.
- On small screens, the search box above tables was 240 pixels tall.

## [0.22.0] - 2026-12-22

### Added

- The dashboard's favicon and topbar brand icon now reflect detected plan-limit usage like the tray app: the gauge fills to the tightest active window (ignoring spent windows that reset more than a day away) and changes colour from green to amber at 80%, red at 100%, and grey when limits cannot be read. The icon updates live while the tab stays open; unauthenticated requests to a protected server still receive the static brand mark so usage is not disclosed on the sign-in page.

## [0.21.0] - 2026-12-16

### Added

- The dashboard warns when the browser's UTC offset differs from the server's. Days are counted in the server's timezone, so a server left on UTC (the Docker Compose default) starts "Today" at the wrong hour and calls seem to be missing. The warning says when the server's day starts in your time and which `DASHD_TZ` to set. Dismissing it lasts until either timezone changes.

## [0.20.0] - 2026-12-12

### Added

- **`dashd top`, a terminal view.** A full-screen view of spend for a terminal or an SSH session: the period's total and change, a daily sparkline, plan-limit windows, and tables of models, projects, agents, sessions, tools and machines with each row's share. ←/→ change the period, Tab or 1 to 6 pick the table, ↑/↓ scroll, `r` refreshes and `q` quits; it refreshes itself every 10 seconds. It reads the local database or a server with `-remote` and a read token, through the same read API as the dashboard. `-period` sets the starting period and the usual filter flags narrow it. With `-once`, or when the output is not a terminal, it prints one plain frame and exits. No new dependency: raw mode is a few system calls per platform.
- **OpenTelemetry export.** `dashd otel` sends calls and tool calls to an OpenTelemetry collector over OTLP/HTTP (JSON): each session as a trace, each call as a `chat` span and each tool call as an `execute_tool` span with the GenAI semantic conventions' attributes plus cost, project, machine and developer, and token, cost and call totals as delta metrics. A ledger in the database records what the collector accepted, so each record is sent once, late history still goes, and a failed batch is retried on the next run. `-otel-every` keeps exporting from `serve` and `serve-and-scan`. The endpoint, headers and service name also come from the standard `OTEL_*` variables; headers are read from a file or the environment only. No prompt or response text is sent, because none is stored. The database migrates to schema version 18 on first start (a copy is written first); older binaries refuse the migrated database.
- **Cost-saving recommendations.** `dashd optimize` reads the stored calls and suggests changes that would have cost less, each with the spend it covers and the savings it could bring, marked measured or estimated: subagents on a model whose cheaper sibling would likely do, heavy reasoning, prompt caches rebuilt after a break, long context, and sessions far above their project's average. It covers the last 30 days by default, takes the usual filter flags and `-json`, and works with `-remote`. The same report is at `GET /api/optimize` and through the new `get_recommendations` MCP tool.

## [0.19.1] - 2026-12-12

### Added

- `dashd proxy -remote` keeps calls the server can't take in an on-disk outbox (`proxy-outbox/` in the directory of `-db`) and sends them, oldest first, when the server answers again. Before, they were held in memory only, so a proxy restart during an outage lost them. Past 2,000 calls the oldest were also dropped.

### Fixed

- `dashd proxy -remote` no longer retries a batch the server refuses outright (a 400, say) on every flush, which held back every call after it. The batch is dropped and the error logged. The proxy also sends gzipped batches now, as the push agent does.

## [0.19.0] - 2026-12-12

### Added

- `dashd-tray` updates itself. It checks for a new release a minute after starting and then daily, and offers **Update to vX.Y.Z** in its menu, which installs the release and restarts the app. `-auto-update` (saved by `-save`) installs releases without asking, and `dashd-tray -update` updates from the command line. Each download is checked against the release's `dashd-tray_checksums.txt` before anything is replaced. On macOS the whole app bundle is swapped, so its signature stays valid, and on Windows the running copy is moved aside and removed on the next start. Development builds never update in the background.
- The push agent keeps batches the server can't take in an on-disk outbox (`push-outbox/` beside its state database) and sends them, oldest first, when the server answers again. Before this, unsent usage lived only in the agents' logs, so logs rotated or deleted while a laptop was offline were lost. Failures that can pass are queued: no connection, 5xx, 408, 429, 401 and 403. A batch refused outright is not queued, and a queued batch later refused is set aside as `.rejected`. The outbox is capped at 2,000 batches or 256 MiB, after which the agent goes back to re-reading the logs. `dashd status` shows how many batches are queued.
- **Homebrew and Scoop.** Each release updates a Homebrew cask (`brew install --cask tonym128/tap/dashd`) and a Scoop manifest (`scoop bucket add tonym128 https://github.com/tonym128/scoop-bucket`). They're pushed with deploy keys that can write only to the tap and the bucket. The cask clears macOS's quarantine flag, since the binary isn't notarized. Homebrew moves from the deprecated formula (`brews`) to a cask.
- **winget, ready to switch on.** Each release can submit `tonym128.dashd` to `microsoft/winget-pkgs` from a `tonym128/winget-pkgs` fork. It's skipped until a `WINGET_GITHUB_TOKEN` secret that can open that pull request is set.

### Changed

- The dashboard's Content-Security-Policy no longer allows inline styles (`style-src 'self'`, no `'unsafe-inline'`). Chart widths and colours are written as data attributes and applied through the CSSOM, and the sign-in page's stylesheet is allowed by its hash. Injected CSS can no longer style the page.
- The dashboard's scripts are ES modules (`<script type="module">`), importing what they share from a new `util.js` rather than reading each other's globals.
- The built-in fallback price table (used when `models.json` is missing) records when its rates were last checked. The warning about running on it, and `dashd doctor`, say so. Its patterns are matched on the normalised model name, so one row covers `claude-opus-4.5` and `claude-opus-4-5`. Six duplicate rows are gone, and no model lost its price.

## [0.18.0] - 2026-12-12

### Added

- **Claude's own plan-limit reading on macOS.** With `-provider-usage`, dashd now reads Claude Code's OAuth token from the macOS Keychain (the `Claude Code-credentials` item, through the system's `security` tool) when there is no credentials file. It used to work on Linux and Windows only. The token is still used for one request to Anthropic's usage endpoint and never stored or pushed. The first read makes macOS ask for permission; a refused or unanswered prompt is logged once and not repeated until dashd restarts.
- **Claude Code logs in other config directories.** dashd also reads Claude Code's logs under `~/.config/claude/projects` and under each directory in `CLAUDE_CONFIG_DIR`, and reads the credentials file from `CLAUDE_CONFIG_DIR` when it is set. A directory that is the same tree as one already read, through a link, is skipped, so no call is counted twice.

### Fixed

- The README's MCP section repeated its paragraph about the agent skill.

## [0.17.4] - 2026-12-11

### Added

- `-default-developer` (or `DASHD_DEFAULT_DEVELOPER`) names the server's own user. Usage that names no developer, whether pushed with the shared ingest token and no `-developer` or scanned by the server itself, is theirs. Signing in with the server's own tokens is signing in as them. So a server you run for yourself has a Team view and a Developers leaderboard with you on it. Issued tokens and single sign-on users are unaffected.
- `dashd developer assign -developer <name>` gives every call and session that names no developer to that developer, for usage pushed before one was set.

## [0.17.3] - 2026-12-11

### Added

- **Website** at https://tonym128.github.io/dashd/: what dashd does, the three ways to run it, a guide to every feature, and a CLI reference generated from the binary on each build. It lives in `site/` and is published by the `website` workflow. Its screenshots come from `site/demo`, which writes a database of made-up usage.
- **An agent skill** (`skills/dashd/SKILL.md`) that teaches Claude Code and other agents to answer cost and plan-limit questions with dashd's MCP tools or CLI.

### Fixed

- The Planning view's Resets column gives the provider's reset time where there is a reading, and the provider's note wraps instead of pushing the table past its card.
- The leaderboard no longer shows the ranked figure twice: its own column is hidden while the bar shows it.

## [0.17.2] - 2026-12-11

### Changed

- `dashd-tray` lists every plan-limit window in its menu and tooltip, tightest first, each with a coloured dot and its reset time. It used to show only the tightest window. It notifies for each window as it reaches 80% and 100%. A window spent for more than a day, such as a weekly quota used up early, stays out of the icon, so the icon follows the windows that can still change. Older servers without `/api/limits` still show the tightest window.

## [0.17.1] - 2026-12-11

### Fixed

- `dashd status` gives the provider's reset time for a window with a provider reading, not dashd's own estimate. For an Antigravity weekly window, those were days apart.

## [0.17.0] - 2026-12-11

### Added

- **Antigravity's own quota reading:** with `-provider-usage`, push agents also run `agy usage --json` where Antigravity's CLI is installed. They report each quota bucket (Gemini and Claude/GPT, weekly and 5-hour) as provider `antigravity`, so agy windows show, warn and alert on Antigravity's own figure. dashd never handles an agy credential.
- A limits-file account can list `models` (`"gemini-*"` matches by prefix), so one agent's model groups can be separate accounts.
- **Plan-limit alerts:** with `-webhook-url` and `-limits-file`, the server posts an alert when a window reaches 80%, 95% and 100% (`-limit-alerts` to change, `off` to disable). Alerts use the provider's own reading where there is one, fire once per threshold, and re-arm after the window resets.
- `dashd-tray` shows a desktop notification when a limit turns amber or red (`-notify=false` to turn it off).

### Changed

- Building needs Go 1.27.5, for GO-2026-7052 in `net/http`.
- Updated `modernc.org/sqlite` to 1.64.0 and the release and CI actions.
- `dashd status` shows the provider's reading for a window with no block running.
- The documentation covers every command, flag, endpoint and view.

## [0.16.0] - 2026-12-11

### Added

- **Admin view:** an Admin tab, for admins only, to issue and revoke tokens,
  manage single sign-on users (role, developer, disable, sign out, remove),
  share or unshare developers, and see the server's version, schema, database
  size and sign-in setup. `GET /api/admin/overview`, `POST /api/admin/tokens`,
  `/api/admin/users` and `/api/admin/developers` back it, and `GET /api/me`
  says who a request is signed in as. Changes that would leave no way to sign
  in as an admin are refused.
- **Single sign-on with OpenID Connect:** `-oidc-issuer`, `-oidc-client-id`,
  `-oidc-client-secret-file`, `-oidc-admins`, `-oidc-allowed-domains`,
  `-oidc-name`, `-oidc-session-ttl` and `-public-url`. Uses the code flow with
  PKCE, checks the ID token's signature against the provider's keys, and keeps
  sessions on the server so they can be revoked. Uses only the standard
  library; no new dependencies.
- **`dashd user list|add|remove|signout`** for single sign-on users.
- **Schema v17:** `sso_user` and `web_session` tables.
- **`dashd-tray`:** an optional menu bar / notification area app for macOS,
  Windows and Linux showing today's spend and the tightest plan-limit window
  (the gauge icon fills to the limit's percentage and turns amber at 80% and red at 100%), with the period costs in its
  menu, Open dashboard, and Start at login. It reads the server's API with a
  read token. Released as separate downloads; the macOS build is a menu bar
  `.app`.
- `dashd line -fields today,tokens,tps,model-share,limit` builds the status line from named segments (spend today/week/month, tokens, output tokens, tokens per second, most-used model, calls, sessions, burn rate, limit, reset) joined by `-separator`. New presets `full` and `tokens`, and the new figures are available to templates.
- `/api/line` returns `today`, `week` and `month` periods with spend, tokens, calls, sessions, tokens per second and the top model, and renders a line with `?fields=`, `?format=` and `?output=text`. An older server's summary still renders, without the new segments.
- Leaderboard view: rank models, agents, projects, repositories, machines or developers by cost, tokens, output tokens, calls or tokens per second. Shows movement against the previous period of the same length, medals for the top three, and bars scaled to the leader. Private developers are folded into one unranked row. Also available as `GET /api/leaderboard` and the `get_leaderboard` MCP tool.
- dashd has a logo: a lowercase d whose bowl is a gauge. The dashboard and sign-in page use it as their favicon (`/favicon.svg`), and the SVG files are in `docs/brand/`.

## [0.15.0] - 2026-12-11

### Added

- **Team features:** usage is attributed to a developer, set by the token
  that pushed it (`dashd token create -role ingest -developer alice`) or by the
  push agent's `-developer`. A token issued to a developer cannot push as
  anyone else. The new Team view, `GET /api/team` and the `get_team` MCP tool
  rank developers and repositories; projects are combined across machines by
  their git `origin` remote. Each developer's usage is private by default:
  counted in every total, but named only to them and admins until they opt in
  on the Team view or with `dashd developer share`. Filtering by a private
  developer is refused, and raw SQL needs an admin token while anyone is
  private.
- **`dashd token create|list|revoke`:** issue `ingest`, `read` and `admin`
  tokens stored as hashes in the database, instead of editing token files.
  Existing static tokens keep working; a server with no tokens stays open.
- **Developer budgets:** budget `"scope": "developer"`; `dashd proxy
  -developer` attributes the proxy's calls.
- **Schema v16:** `developer` on calls and sessions, and `developer`,
  `api_token` and `project_repo` tables.

Upgrade the server before push agents: older servers ignore the new
`developer` and `project_repos` ingest fields.

## [0.14.0] - 2026-12-10

### Added

- **Plan-limit tracking:** a `-limits-file` defines subscription accounts and
  their usage windows (5-hour blocks, fixed weekly periods, rolling windows)
  with token or list-price dollar limits. dashd derives each window from stored
  calls, combined across machines, and shows usage, share of the limit, reset
  time, burn rate and when the current pace reaches the limit. Shown on the
  Planning view with insights, at `GET /api/limits`, through the `get_limits`
  MCP tool and in `dashd status`.
- **`-provider-usage`** (off by default): `push` and `serve-and-scan` read
  Claude's own limit utilization from Anthropic's usage endpoint with Claude
  Code's local OAuth token. The token is never refreshed, stored or pushed;
  only percentages and reset times are sent, in a new `provider_usage` field
  of the ingest payload.
- **Schema v14:** `provider_usage` table for those readings.
- **`dashd line`:** one compact status line (today's cost, session cost,
  tightest limit window) for Claude Code's status line, tmux and shell
  prompts, from the local database or a server (`GET /api/line`). Presets or
  a Go template via `-template`; cached for `-line-ttl`; prints an empty line
  rather than an error. `dashd line -install claude-code` writes the
  `statusLine` entry into Claude Code's settings after showing it and asking.
- **Fifteen more agents (unverified):** Cursor, GitHub Copilot CLI, Factory
  Droid, Kiro CLI, Goose, Roo Code, Kilo Code (extension and Kilo CLI),
  OpenClaw, Hermes Agent, Grok Build, Kimi Code, Qwen Code, DeepSeek Harness,
  Cline (extension and CLI) and ZCode. The parsers were written from public
  documentation and other trackers' source, not real installs, and are marked
  unverified in `doctor` and the source panel.
- **`dashd doctor -probe <agent>`:** parses one agent's logs without storing
  anything and prints sessions, calls, tokens, cost and models, to check an
  unverified parser against the agent's own figures.
- **Session analytics:** a Subagents breakdown (main agent against each
  subagent type), tool follow-up costs (the average and costliest call that
  read each tool's results), an Efficiency breakdown (cache hit rate, cache
  savings, cost per output token, context per call) and, on each session page,
  context pressure: prompt size per call with compactions and calls near the
  model's context window marked, plus links between a subagent and its parent.
  Also at `GET /api/analytics`, the `get_session_analytics` MCP tool and
  `dashd insights -analytics`. Only counts, names and flags are stored.
- **Schema v15:** `call.subagent`, `call.tool_uses`, `call.compacted`,
  `session.parent_uid` and `session.subagent`. Claude Code's scan cursors are
  dropped so its logs still on disk are read once more to fill them in.
- Scanner support for whole-file JSON sources and for agents that keep every
  session in one database; a changed database rewrites only the sessions whose
  contents changed.
- **Budget enforcement in `dashd proxy`:** `-budgets-file` sets daily, weekly
  or monthly budgets over everything or one agent, model, machine, project or
  tag. Crossing a soft threshold alerts; crossing the hard one alerts,
  throttles (delay or request-rate cap) or blocks with an HTTP 429 in the
  client's own error format before the request reaches the provider. Spend is
  counted the moment each call is recorded; a request already streaming is
  allowed to finish. Admins can lift a budget for a while through
  `/_dashd/budgets/override` on the proxy (needs `-admin-token`). Events go
  to the log, `budget-events.jsonl` and `-webhook-url`.

### Changed

- The resume button offers only `cd <project>` for agents whose resume flag is
  unconfirmed, instead of a guessed command.

## [0.13.0] - 2026-12-08

### Fixed

- **Antigravity project attribution:** the workspace is now read from the
  conversation's `trajectory_metadata_blob` (`file://` URI) instead of being
  guessed from step payloads, where a file tool's argument made the most-edited
  file - or even a source file's contents - the session's project. Candidates
  from the legacy step-payload fallback are validated as clean absolute paths.
  Headless one-shot conversations with no workspace stay unassigned.
- **Schema v13:** drops Antigravity scan cursors so every conversation is
  re-read once and re-sent as a replacement, correcting the project on already
  stored session and call rows (push clients correct the server's copy).

## [0.12.0] - 2026-11-28

### Added

- **`dashd proxy`:** transparent HTTP pass-through proxy (`internal/proxy`) for
  `ollama`, `llama-server`, OpenAI-compatible (`/v1/chat/completions`,
  `/v1/completions`, `/v1/responses`), and Anthropic (`/v1/messages`) APIs,
  supporting SSE/NDJSON streaming, gzip responses, `-free` local `$0` pricing,
  local SQLite or `-remote` `/api/ingest` delivery, per-request attribution
  headers (`X-Dashd-Project`, `X-Dashd-Session`, `X-Dashd-Agent`), and
  automatic deduplication bypass (`X-Dashd-Skip`, `-skip-agents`).

## [0.11.0] - 2026-11-28

### Added

- **Read-only token role** (`-read-token`, `-read-token-file`, `DASHD_READ_TOKEN`):
  grants read-only access to the dashboard, JSON APIs, `/api/query`, and `/mcp`,
  while refusing `/api/ingest`, `/api/reprice`, and `/api/admin/*`.
- **Read-only JSON APIs** on `dashd serve`:
  `GET /api/summary`, `GET /api/insights`, `GET /api/digest`, `GET /api/stats`,
  `GET /api/schema`, and `POST`/`GET /api/query` (single read-only SQLite
  `SELECT`/`WITH`/`EXPLAIN` statement enforced with `PRAGMA query_only = ON`,
  timeout, and row cap).
- **Remote-capable CLI & `query` command:** `dashd stats`, `insights`, `digest`,
  `export`, and `query` (`-sql`, `-schema`, `-limit`, `-json`) now work against
  a remote server via `-remote` + `-read-token` (or `-auth-token`) without
  requiring a local database.
- **Model Context Protocol (MCP) server:** `dashd mcp` (stdio, local DB or
  `-remote`) and `POST /mcp` (Streamable HTTP on `dashd serve`) exposing
  read-only tools (`get_summary`, `list_sessions`, `get_insights`, `get_digest`,
  `get_schema`, `query_sql`).

## [0.10.1] - 2026-11-25

### Added

- Every table column sorts, on the dashboard and on session pages. The commits
  table lists the dearest commits of the view as well as the newest.

## [0.10.0] - 2026-11-25

The database migrates to schema version 12 on first start (a copy is written
first); older binaries refuse the migrated database.

### Added

- **Planning tab:** monthly budgets per project, tag, model, machine or program
  with forecasts, insights and webhook alerts; subscription value (a flat fee
  against list-price usage); what-if pricing on another model; cost per commit;
  and rate limits.
- **Price history.** A change in the catalogue, or a model leaving it, applies
  from the day it is seen instead of rewriting what past calls cost.
  `dashd reprice -current-prices` applies today's prices to everything. Prices
  can be set by hand, and a Prices panel shows refreshes, failures and
  unpriced models.
- Spend spikes per project, model and machine raise an insight.
- `-git` (off by default) reads commit hashes, times and subjects in the projects
  agents worked in, so commits show what they cost. `push` sends them to the
  server; `-redact-paths` and `-redact-titles` apply.
- `-backup-every`, `-backup-keep` and `-backup-dir` keep rotating backups.
- Rolling date ranges (`?range=30d`). A browser opening the dashboard lands on
  the range it last used, 30 days at first.
- Sessions group by project, warnings can be snoozed for a week, and tables have
  a column chooser.

### Changed

- Filtering updates the page in place. Bars, days, models, providers and machines
  filter when clicked.
- Tabs, range and filters share one sticky bar; the spending chart comes first and
  lifetime totals are one strip. Amounts have thousands separators and a neutral
  colour; sessions lead with their title.
- Today is compared with yesterday by the same time. Insights rank by dollars,
  and small ones are no longer warnings.
- Pages and assets are gzip-compressed, and assets revalidate with ETags.

### Fixed

- The Apply button was unstyled; secondary buttons were illegible on hover.
- Breakdown tables leaked onto other tabs, filter pickers hid the active filter,
  filters overlapped on phones, hidden controls showed, numbers were misaligned
  and the Models table was cut off.
- "Show all days" did nothing, and weekly and monthly charts had stray rows.
- Cache savings were overstated for models with long-prompt rates.

## [0.9.7] - 2026-11-24

### Added

- Price overrides can carry a dated change, and calls are priced at the rates in
  force when they were made. Gemini 3.6 and 3.8 Flash double on 2027-01-01;
  calls before then keep the introductory rates, also when repriced.
- Local (GGUF and listed) and "-free" models are priced at $0 instead of being
  counted as unpriced.

### Fixed

- A resent session keeps the stored cost of calls whose model has left the price
  list.
- Built-in fallback rates for Gemini 3.5, 3.6 and 3.7 Flash were too low.

## [0.9.6] - 2026-11-23

The database migrates to schema version 11 on first start (a copy is written
first); older binaries refuse the migrated database.

### Fixed

- Antigravity models are named the way Antigravity names them: the label a
  conversation records takes precedence over the built-in id table, and wrong
  table entries are corrected (3.5, 3.6 and 3.7 Flash, 3.1 Pro and others were
  shown as "Gemini 3.8 Pro", GPT-OSS, Sonnet and so on). Every Antigravity
  conversation is re-read once; update push agents as well as the server.

- Repricing keeps the stored cost of a call whose model has since left the price
  list, instead of resetting it to $0.00 unpriced.

## [0.9.5] - 2026-11-23

### Fixed

- `-models-refresh` never worked in the container image: the price dump lived in
  a root-owned directory the service user cannot write, so prices stayed at the
  ones the image was built with and newer models showed as unpriced. The dump
  now lives in a directory that user owns, linked from the old path; no compose
  change is needed.
- Gemini 4 Neon is priced, including without a price dump, and Antigravity's
  model id for it is known. The bundled price dump is refreshed.

## [0.9.4] - 2026-11-23 [not published]

## [0.9.3] - 2026-11-18

### Fixed

- Signing in from a browser failed with "cross-origin login refused". Pages
  were served with `Referrer-Policy: no-referrer`, under which browsers send
  `Origin: null` on their own form submissions. The browser-set
  `Sec-Fetch-Site` header now decides, `Origin` is only a fallback (and also
  matches `X-Forwarded-Host` behind a proxy), and the policy is `same-origin`.

## [0.9.2] - 2026-11-18

The first published build of the 0.9 changes below: the v0.9.0 and v0.9.1
release runs failed while signing and published nothing.

### Fixed

- Release signing uses a cosign v3 Sigstore bundle
  (`checksums.txt.sigstore.json`); cosign v3 rejects the old separate
  signature and certificate flags.
- The release job is granted `id-token: write`, which keyless signing needs.

## [0.9.1] - 2026-11-18 [not published]

## [0.9.0] - 2026-11-18 [not published]

The database migrates to schema version 10 on first start
(a copy is written to `dashboard.db.bak-v<old>` first); older binaries refuse
the migrated database.

### Breaking changes

- **A non-loopback `-addr` without a token is refused** at startup. Set
  `-auth-token` (or `-auth-token-file`, or `DASHD_AUTH_TOKEN`), bind loopback,
  or pass `-insecure-no-auth` deliberately.
- **`X-Auth-Token` is no longer accepted.** API clients send
  `Authorization: Bearer`; browsers sign in at `/login`, which sets an
  HttpOnly, SameSite=Strict cookie.
- **`serve-and-scan` no longer accepts pushes by default.** `serve` still does;
  otherwise use `-accept-ingest` or set an ingest token.
- **`docker-compose.yml` requires `DASHD_AUTH_TOKEN` and `DASHD_INGEST_TOKEN`**
  and refuses to start without them.
- **Push agents should hold the write-only ingest token**, not the dashboard
  token. The installers now prompt for and store `-ingest-token-file`.
- **`/metrics` names changed:** stored totals are gauges (`dashd_cost_usd`,
  `dashd_calls`, …) because a reprice or prune can lower them.
- **`update_models.py` is removed**; use `dashd update-models`.

### Security

- Cross-site POSTs are refused (Origin / Sec-Fetch-Site), ingest requires
  `application/json`, and with no token the Host header must be an IP,
  `localhost` or a name in `-allowed-hosts` (DNS-rebinding defence). Before
  this, any web page could write fake sessions into a local dashboard.
- Roles: ingest (write-only), dashboard, and admin (`-admin-token`) for
  reprice/prune/forget/rename. Without any token, admin actions are
  loopback-only. Machine-bound ingest tokens (`-machine-tokens-file`) pin each
  token to one machine name.
- Token files (`-auth-token-file`, `-ingest-token-file`, `-admin-token-file`)
  keep secrets out of argv; failed authentication is logged once a minute per
  address; error responses no longer echo internal errors.
- Optional HTTPS with `-tls-cert`/`-tls-key`; `push` warns when the remote is
  plain HTTP.
- `self-update` and both installers verify downloads against `checksums.txt`;
  release `checksums.txt` is signed with cosign (keyless); `self-update` never
  downgrades.

### Added

- Batched pushes (up to 50 sessions per request, cursors saved only after the
  batch is accepted), automatic resend when the server's database changes
  (instance id), `push -resync`, `-redact-paths none|home|basename|hash`,
  `-redact-titles`, `-auto-update`, `-state-db`, heartbeats that carry the last
  error, deleted logs reported to the server, and `dashd status`.
- The server prices every pushed call itself and buckets days in its own
  timezone (`-tz` / `DASHD_TZ`); `reprice` also re-buckets days.
- Sessions from two machines with the same id no longer overwrite each other
  (the second is stored as `<machine>::<uid>`); machine names are validated.
- `dashd backup`, `dashd export` (CSV/JSON, filter flags), `dashd digest`,
  filtered `dashd insights -json`, `prune -include-undated -vacuum=false`.
- Webhook budget alerts and scheduled digests (`-webhook-url`,
  `-digest-every`), month-end forecast with a range, cache savings in dollars,
  period comparison with biggest movers, tags/cost centres (`-tags-file`,
  `?tag=`), `$/call`, `$/1K out` and `$/session` columns.
- `/api/export` for every table; `/api/sessions` pages, sorts and searches in
  SQL; admin endpoints `/api/admin/{prune,forget-session,rename-machine}`.
- Session page: cost by model, tool calls, cumulative cost line, copy resume
  command, links to the project and machine, arrival lag per call, forget.
- UI: saved views, auto-refresh, keyboard shortcuts (`?`), onboarding for an
  empty install, maintenance panel, sign out, machine health and version,
  timezone label, scroll kept across filter changes, ARIA tabs.
- Installers: non-interactive flags, prompts that work under `curl | bash`,
  `--server`, `--version`, Windows arm64, hidden auto-restarting Windows task;
  `.deb`, `.rpm` and Arch packages, Homebrew and Scoop (when tokens are set),
  an AUR `PKGBUILD`; CI runs shellcheck, PSScriptAnalyzer and an installer
  smoke test.
- Antigravity model 1526 is named (Gemini 4 Hydrogen) and unknown model ids
  are named from the conversation's own metadata; conversations stored under
  placeholder names are re-read.

### Fixed

- `prune` left the totals of partly-pruned sessions stale, and a log that
  still existed could bring pruned calls back; both fixed (prune floor).
- Burn cards and budgets were computed from the date-filtered rows, so a 7-day
  filter truncated the 30-day and month cards.
- `reprice` rewrote every row in memory; it now works in chunks and writes only
  changed rows.
- The sessions list silently stopped at 5,000 sessions.
- Documentation claimed the token could not come from the environment.

## [0.8.0] - 2026-11-18

- `ingested_at` on calls and sessions, `/metrics`, `/api/sessions`,
  `dashd self-update`, searchable filter popovers, dismissible insights.

## [0.7.1] - 2026-11-18

- Test coverage for doctor, push sync, machine rollups, reprice and
  `?unpriced=1` (over 80%).

## [0.7.0] - 2026-11-18

- Ingest rate limiting and 413 responses, `dashd prune`, daily/monthly budgets,
  `?unpriced=1`, CSV export, `POST /api/reprice`.

## [0.6.1] - 2026-11-18

- Month-to-date quick date preset.

## [0.6.0] - 2026-11-18

- Usage insights engine, Overview and Insights tabs, `dashd insights`.

## [0.5.1] - 2026-11-18

- Mobile pass: scrollable tabs, compact table toggle, touch tooltips, larger
  targets.

## [0.5.0] - 2026-11-18

- `dashd doctor`, push backoff and heartbeats, auto-reprice after a models
  refresh, weekly/monthly spending, installer parity across platforms.

## [0.4.1] - 2026-11-18

- Remote-only servers show the connected-machine summary instead of "no scan
  has run yet".

## [0.4.0] - 2026-11-18

- Machine breakdown and heartbeats, split ingest token, cache hit rate,
  installer `--upgrade`/`--uninstall`.

## [0.3.0] - 2026-11-17

- `dashd update-models`, `-models-refresh`, server-to-client models sync, and
  the interactive installers.

## [0.2.0] - 2026-10-19

Every change here is a fix, but the database migrates one way: the first start
takes it to schema version 5, and a 0.1.0 binary refuses to open it after that.
Back up `dashboard.db` first if you might want to go back.

Upgrading:

- The migration drops Claude Code's scan cursors, so the first pass re-reads
  every Claude log from the start. That is what rebuilds Claude calls under the
  corrected keys; it is expected, and it happens once.
- Stored costs are not recomputed on their own. Run `dashd reprice` after
  upgrading, and again whenever you refresh `models.json`, to apply the pricing
  fixes below to calls already in the database.

### Fixed

- **No OpenCode 2 session was ever ingested.** OpenCode 2 migrated its storage:
  sessions moved from `session` to `session_v2` and messages from `message` to
  `session_message`, with the role moved out of the JSON blob and into a column.
  The migration *copies* rather than replaces, so an upgraded database holds both
  generations at once — and `dashd` read only the old ones. It did not fail: the
  old tables are still there and still full, so the pass reported a complete,
  plausible, understated answer with nothing anywhere saying that every session
  created since the upgrade was missing. On one real database that was 10
  sessions, 1000 calls and 1124 tool calls absent. Sessions are now enumerated
  from every session table present, messages are read from every message table
  and deduplicated by id (the migration left messages behind in the old table as
  well as copying them forward, so neither table alone is complete), the model is
  read out of the object 2.x writes rather than the flat id 1.x wrote, and the
  per-message model now wins over the session's, since 2.x records a model switch
  as a message of its own.
- **Every OpenCode 2 tool call was invisible.** A session 2 created keeps no rows
  in the `part` table at all — its tool calls are entries in the message's own
  content array — so the tool columns read empty for exactly the sessions the
  model now counts. Tools are read from there when a message has no parts, and
  from the parts when it has them, which is what stops a migrated session, whose
  tool call is stored in both places, from being counted twice.
- **`-opencode` was parsed and then discarded.** The flag's value was never
  passed to the scanner, which was built from the default location under `-home`
  instead. A user pointing it at a database elsewhere — `XDG_DATA_HOME`, a
  second install — got an empty OpenCode panel and no indication that the file
  they had named was never opened.
- **An OpenCode tool row was overwritten by the next scan pass.** Tool calls were
  keyed by their position in the batch, which restarts at zero on every
  incremental pass, so each increment replaced the session's first tool row
  rather than adding to it. A session still being worked on therefore reported
  fewer tool calls and less tool time than it had made. They are keyed by the
  part's own id, or by the message and call id for an inline tool call.
- **Every OpenCode subagent session was dropped.** Child sessions were filtered
  out on the belief that their messages were already in the parent's. They are
  not: a subagent's messages are filed under its own session id, and neither the
  parent's messages nor its totals include them. On one real database that was
  3 of 10 sessions, including the largest — 489 calls and 23M cache-read tokens.
  Child sessions are now ingested like any other.
- **Claude Code calls were counted once per content block.** Claude Code writes
  each block of a response — thinking, text, each tool call — as a line of its
  own, every one repeating the response's full usage, and calls were keyed by
  line. A real log of 83 responses stored 169 calls and roughly twice the true
  tokens and cost. Calls are now keyed by the API message id, with the lines of
  one response folded into one call. A schema step (v4) drops the stored Claude
  scan cursors so each log is re-read once and its rows rebuilt.
- **Every Claude Code tool call was stored twice.** The tool_use made one row and
  its tool_result a second, unnamed `tool` row carrying the error flag, both
  keyed by position in the batch. The result now completes its tool_use's row,
  keyed by the tool_use id, which also gives Claude tool calls a duration. The
  fixture that should have caught this had a tool_result line that was not
  valid JSON, so it was never read.
- **`models.json` refreshed**, so Claude 5 models are priced rather than reported
  as unpriced.
- **Claude Code's one-hour cache writes were billed at the five-minute rate.**
  Anthropic charges a one-hour write at 2x input (1.25x for five minutes), and
  every cache write Claude Code makes is the one-hour kind, so Claude cache
  writes were under-billed by 37.5%. The one-hour share is now read from the
  usage block, stored (schema step v5, which re-reads Claude logs to fill it)
  and priced at 2x input, by the scan and by `dashd reprice` alike.
- **Long-prompt price tiers were ignored.** Gemini Pro bills a prompt over 200K
  tokens at higher rates, GPT over 272K, Haiku 5.5 over 100K; every call was
  billed at the base rate. The tiers are read from the catalogue's `overrides`
  and a call is priced at the tier its whole prompt (input plus cache) reaches.
- **`gemini-3.8-flash` was priced 10% above Google's list price** through the
  OpenRouter catalogue, and at a stale $0.50/$3.00 in the fallback table. A new
  embedded `pricing_overrides.json` holds prices checked against the provider's
  own list and takes precedence over the catalogue for the models it names; it
  and the fallback table now carry Google's $0.75/$3.75. Google's rate doubles
  on 2027-01-01, which this table does not yet model.
- **A source whose files failed to ingest was reported as `ok`.** A file that
  could not be read or stored was logged and skipped, and nothing else heard
  about it: the source's status, the status page, the `dashd scan` summary and
  the exit code all said the pass succeeded. After a schema change left a
  column missing, every Claude write failed this way and the summary read
  `claude ... 0 calls ok`. Failed files are still skipped and retried, so the
  rest of the source goes in, but the pass now reports them — "N of M changed
  files failed" with the first error — on the source's status and in the exit
  code. `dashd scan` also prints its summary before exiting on a failure, since
  the per-source lines are where the failure is named.
- **The Copy button handed OpenCode users `opencode --session ''`.** An OpenCode
  session has no transcript file, so the path the command was built from is
  always empty; OpenCode resumes by session id, and that is what it is now given.

## [0.1.0] - 2026-10-07

The first release. Everything below was on `main` before this tag existed; the
project had never been released, so this is the whole of its history.

### Fixed

- **A model-filtered page reported `0` tool seconds.** `toolSeconds` built its
  clause with the call-table helper, emitting `model IN (...)` against
  `tool_call` — a table with no `model` column — and discarded the resulting SQL
  error into a confident `0`. The "Tool Time" card read `0s`, and because every
  tool row's percentage divides by it, the whole tool table showed `0%` shares
  against non-zero seconds on the same screen. This is the same defect class as
  the `?model=` 500 fixed below, in the one call site that was missed; it now
  uses the tool-table helper and returns the error instead of swallowing it.
- **The session page double-escaped untrusted text.** `sessionView` and
  `callViews` pre-escaped with `html.EscapeString` on top of `html/template`'s
  own escaping, so a session title, project path or model name containing
  `& < > " '` rendered as literal `&amp;amp;` on `/session`. The index page was
  unaffected, which is why the escaping test did not catch it: it only requested
  `/`.
- **An incremental append could move a session out of its project bucket.** An
  append resumes past the log's header record, which is where most agents carry
  the working directory, so the parser reports no project. That empty value was
  written over the stored one, so a growing pi, Codex or Gemini session drifted
  into an empty project and split the per-project rollup across two rows. The
  stored project is now recovered before writing, and an empty per-row project
  falls back to it.
- **An Antigravity step with no start timestamp was dated 1970-01-01.** The
  timestamp was computed before the guard that checked for one, so a step
  missing that field carried a real cost into a 1970 day bucket, which rendered
  as a date row and a "January 1970" monthly total. Zero is the zero time here,
  as it already was for every other parser.
- **A date filter mis-bounded its end day across a DST transition.** The upper
  bound was computed as midnight plus an absolute 24 hours less a second, which
  over-included the first hour of the next day on the spring-forward and
  silently dropped the last hour of the named day on the fall-back. It is
  calendar arithmetic now, and the test pins both transitions.
- **`/healthz` could not stall behind a scan, and neither could a page load see
  a torn database.** Two related fixes to the claim the package makes about WAL:
  `Scanner.Status` took the same mutex a whole pass holds, so the health probe
  blocked for the pass's duration; and the index handler issued eleven separate
  queries with no transaction, so its payload could describe two different
  databases when a scan committed mid-render. `Status` now reads the pass state
  under its own lock, and the page's rollups all run inside one read
  transaction, which WAL serves without blocking the writer.
- **The orphaned-session state never reached the page.** The mechanism worked —
  a session whose log has been rotated away is flagged, its figures kept — but
  neither the sessions payload nor the session view emitted the flag, so every
  row offered a transcript link that cannot open and the explanation never
  rendered. The documented behaviour is what the page now does.
- **`dashd scan` exited 0 when every source failed.** Per-source errors were
  recorded for the UI and then discarded, so a cron job or a systemd
  `Type=oneshot` timer reported success after ingesting nothing — invisible to
  exactly the supervisors the split `scan`/`serve` deployment depends on. Source
  failures are now joined into the returned error while every source still runs.
- **`maxLineBytes` capped nothing.** The limit was checked after the reader had
  already grown its buffer to hold the whole line, so a corrupt log with no
  newline was read into memory in full before being rejected — and rejected
  permanently, since the cursor never advanced. The reader now enforces the cap
  as it accumulates. The split function is a deliberate near-copy of
  `bufio.ScanLines`: the default emits a trailing line that has no terminating
  newline, which is the half-written final record an agent writes live, and
  consuming it would treat a truncated fragment as complete.
- **Accessibility.** `role="button"` on a sortable `<th>` overwrote its implicit
  `columnheader` role, which cost every table on the page its column headers to
  a screen reader and made the `aria-sort` on the same element invalid; the sort
  control is a real button inside the heading now. The project drill-down row
  was click-only, so its entire model and tool breakdown was unreachable by
  keyboard; it is focusable, `Enter`/`Space` operable, and announces its state
  through `aria-expanded`. Numeric columns were right-aligned only in the
  activity table, leaving roughly forty columns of figures left-aligned; the
  copy button's hover state measured 2.14:1 contrast. The session page's stat
  cards used class names the stylesheet defines nowhere, and three colour
  classes the template emits were undefined, so those cards rendered unstyled.
- **The first release would not have published its container image.** The release
  job granted `contents: write` and documented a GHCR push that needs `packages:
  write`, which was never granted: binaries and the GitHub Release would have
  been published, then the image push would have failed with a 403, leaving a
  half-published tag that the workflow is configured not to retry. The release
  footer also advertised a `docker run` line that reached nothing and mounted
  the wrong volume path — undoing the container security default the changelog
  records as fixed.
- The coverage floor sat at 45% against a measured 82.8%, with a comment block
  stale by 35–45 points and its own instruction to raise it unheeded. It is 80%
  now, and the numbers in the comment match reality.
- **Windows was never tested successfully, and the failures hid each other.**
  The `windows-latest` job had been red for the whole life of CI, and each
  defect stopped the job before the next could be seen. Four, in order:
  - Without a `.gitattributes` the Windows runner checked the tree out as CRLF
    and `gofmt` reported all 66 files as unformatted — a repository-wide
    formatting failure that was never one. The working tree is now pinned to LF;
    no stored file changed.
  - PowerShell's native argument passing split
    `-coverprofile=coverage.out` into a bare `.out`, which `go test` tried to
    import as a package. The step now runs under bash, as the formatting step
    already did.
  - `TestDefaultSourcesHonoursTheHomeArgument` compared a `/home/tester` prefix
    against roots `filepath.Join` spells with backslashes. It is about roots
    sitting under the given home, not about which separator spells it.
  - Two Gemini tests faked a home directory by setting `HOME` alone, which
    `os.UserHomeDir` does not read on Windows. **The product code was already
    correct**; the harness was resolving the real profile, finding no
    `.project_root`, and falling back to the project directory name. A shared
    `setFakeHome` now sets both variables.
- The Windows-only permissions test now skips there rather than failing.
  Windows has no Unix permission bits — every file reports `0666` whatever was
  requested, because access is governed by ACLs — so `os.Chmod` succeeds and
  changes nothing. Protecting the database on Windows rests on the profile
  directory's ACL, which is outside this code.

### Added

- A test that serves page loads from a real HTTP server while the scanner commits,
  which is the only one that can check the claim justifying the process split.
- An auth-wiring test that puts the middleware around the actual server mux rather
  than a stub, so a route registered outside the wrapper is caught — `run()`, the
  one place auth is applied, had no coverage at all.
- CI now runs each fuzz target on a budget, so the parsers are exercised by inputs
  the committed corpus does not contain; `govulncheck` and dependency updates; a
  container build on every PR, which catches a `.dockerignore` regression that
  would otherwise drop the price dump and silently report `$0.00` at release time.
- A regression test for each defect above that was previously invisible: the
  `/session` escaping, the model-filtered tool seconds, the retained project
  across an append, the undated Antigravity step, and the DST date bound.
- Release binaries for linux/amd64, linux/arm64, darwin/amd64, darwin/arm64 and
  windows/amd64. The build matrix had been excluding Intel Macs while the
  comment justifying it described 32-bit Macs, which were not in the matrix at
  all — so the contradiction shipped as a silent gap for a large share of
  developers.

### Changed

- Ten data and money defects, each with a reproduction: `Reprice` dropped
  reasoning tokens (a 12% under-report); a resumed Codex scan dropped its first
  increment; a reported-zero Codex delta fell through to differencing and
  charged 38k cache tokens to a single call; pi and Gemini never billed
  reasoning; zero-token calls were stored with `priced=true`; `TotalTokens`
  excluded reasoning, understating throughput by about 3.8%; `?model=` returned
  HTTP 500; a protobuf field number was truncated; an OpenCode tool part was
  lost; and the database was created world-readable.
- **XSS.** `escapeHtml` in `dashboard.js` round-tripped its argument through
  `textContent`→`innerHTML` and escaped neither quote, so a crafted agent log
  closed a `title=` attribute and injected a live `onmouseover=` handler —
  reproduced in headless Chromium. The escaper now escapes `& < > " '` and the
  backtick by table lookup with no DOM involved, and the inline handlers it
  depended on are gone: every clickable cell is a `data-` attribute read by one
  delegated listener.
- No security headers were sent. Responses now carry `X-Content-Type-Options`,
  `X-Frame-Options`, `Referrer-Policy` and a Content-Security-Policy whose inline
  scripts carry a per-response nonce. The one relaxation is `style-src`, which
  keeps `'unsafe-inline'` because the page writes style attributes.
- The resume command was assembled with double quotes, so a working directory
  containing `"` closed the argument and made the rest a second command. Each
  value is now single-quoted for `sh`.
- The container defaulted to `-addr 0.0.0.0:8753`, so `docker run -p 8753:8753`
  published every project path, session title and cost figure on the network
  with no authentication. The default is now loopback, as the binary's already
  was; publishing takes an explicit bind and a token, together.
- An incremental OpenCode read was committed with `ReplaceSession`, so a
  resumed pass deleted the rows it did not re-read. It appends once a session
  has a non-zero stored cursor, which is the rule the file sources already
  followed.
- `parseInt64` had no overflow guard, so `"9223372036854775808"` wrapped to
  `MinInt64` with no error. A wrapped epoch is still a plausible date, so the
  corruption survived into the report.
- `geminiProjectForPath` read `os.Getenv("HOME")`, which is empty on Windows: the
  lookup produced a CWD-relative path that no installation has, and every Gemini
  session filed itself under its directory name rather than its working
  directory. It now uses `os.UserHomeDir()`.
- `store.Warn`, the hook that reports a database it could not chmod `0600`, was
  never wired up, so the CLI's own logger was bypassed.
- The web source panel duplicated the scanner's six log paths. Both now come
  from `scan.HomeRelativeRoots`, so a hint cannot point somewhere the scanner
  never looked.
- `filterState.Active` was computed and read by nothing. It is now rendered as a
  "Filtered" note beside the Clear link.
- The `go.mod` module path said `tonym128/agent-cost-dashboard`, which did not
  match the git remote, so `go install` and any `go get` of this module failed.
  Corrected to `github.com/tonym128/agent-cost-dashboard`.
- The `LICENSE` named Duncan Ogilvie, the author of the `modernc.org/sqlite`
  dependency, rather than the author of this project.