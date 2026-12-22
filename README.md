<h1><picture><source media="(prefers-color-scheme: dark)" srcset="docs/brand/dashd-logo-dark.svg"><img src="docs/brand/dashd-logo-light.svg" alt="dashd" width="236" height="64"></picture></h1>

A long-running cost dashboard for coding agents, written in Go.

**Website and documentation: [tonym128.github.io/dashd](https://tonym128.github.io/dashd/)**: the [guide](https://tonym128.github.io/dashd/guide.html) and the [CLI reference](https://tonym128.github.io/dashd/cli.html).

> `dashd` is a ground-up Go rewrite of the previous Python codebase, [agent-cost-dashboard](https://github.com/tonym128/agent-cost-dashboard).

`dashd` reads the session logs that **pi**, **Claude Code**, **Codex CLI**, **Gemini CLI**, **Antigravity**, and **OpenCode** write, stores them in a SQLite database, and serves an interactive web dashboard from that database.

It also reads fifteen more, off until you ask for them because their parsers have not been checked against a real install: Cursor, GitHub Copilot CLI, Factory Droid, Kiro CLI, Goose, Roo Code, Kilo Code, OpenClaw, Hermes Agent, Grok Build, Kimi Code, Qwen Code, DeepSeek Harness, Cline and ZCode. `dashd doctor` lists the ones with logs on this machine; [Which agents dashd reads](docs/agents.md) says how to turn them on.

## What it does

- **Costs every call** your coding agents make, priced from OpenRouter's catalogue with a price history, and keeps them after the agents' own logs are gone.
- **Dashboard views:**
  - **Overview:** spend over time, burn rate and forecast.
  - **Insights:** what changed and why.
  - **Sessions,** each with its own page.
  - **Breakdowns:** by model, provider, project, tool, subagent and machine, plus efficiency.
  - **[Leaderboard](docs/dashboard.md#leaderboard).**
  - **[Compare](docs/dashboard.md#compare):** machines, projects or developers side by side.
  - **Planning:** budgets, [plan limits](docs/limits.md), a [plan advisor](docs/limits.md#plan-advisor) and what-if pricing.
  - **[Team](docs/team.md#team-features).**
  - **[Admin](docs/team.md#admin-view--single-sign-on).**
  - **System:** sources, machines and maintenance.
- **Plan limits** for Claude, Codex, Gemini and Antigravity subscriptions, with Anthropic's own utilization where available and [alerts](docs/limits.md#alerts) at 80%, 95% and 100%.
- **Everywhere you look:** a [status line](docs/status-line.md#status-line) for Claude Code, tmux and shell prompts, a [tray and menu bar app](docs/status-line.md#tray--menu-bar-app), a [read-only API, SQL and MCP server](docs/api.md#read-only-api-sql-queries--mcp), Prometheus `/metrics`, and alerts and digests by webhook (Slack, Discord), ntfy and email.
- **Many machines, one server:** [push agents](docs/install.md#remote-server--multi-machine-push) for Linux, macOS and Windows, a [proxy](docs/proxy.md) for local models and direct API calls with budget enforcement, per-developer attribution with private-by-default sharing, and sign-in with tokens or [OpenID Connect](docs/team.md#single-sign-on-openid-connect).

## Quick start

Download a release for your platform from the [releases page](https://github.com/tonym128/dashd/releases) (`.tar.gz`, `.zip`, `.deb`, `.rpm` or Arch package), or use an installer: `install.sh` for Linux and macOS, `install.ps1` for Windows (see [below](docs/install.md#2-install-the-push-agent-on-each-machine)). To build from source, you need Go 1.27.5 or later:

```bash
go build -o dashd ./cmd/dashd

# Run one scan pass, print what was found, and exit
./dashd scan

# Serve the dashboard and scan every 30 seconds in the background
./dashd serve-and-scan
# → http://127.0.0.1:8753
```

Check your setup with `dashd doctor`, and see what was found with `dashd stats`.

## Documentation

The [guide](https://tonym128.github.io/dashd/guide.html) is the place to start, and the [CLI reference](https://tonym128.github.io/dashd/cli.html) lists every flag. The detail is here:

| Page | What is in it |
|---|---|
| [Commands and settings](docs/configuration.md) | Every command, the flags most setups need, the config file, shell completion. |
| [Which agents dashd reads](docs/agents.md) | Where each agent's logs are found, and how to turn on the unverified ones. |
| [Containers, servers and upgrades](docs/install.md) | Docker, a central server with push agents on each machine, upgrading, restoring a backup. |
| [The dashboard](docs/dashboard.md) | Chart notes, phone page, session analytics, heatmap, leaderboard, cost by commit, comparisons, recommendations. |
| [Plan limits and alerts](docs/limits.md) | Subscription windows, alerts and digests, the plan advisor, `dashd wait`. |
| [Status line, terminal view and tray](docs/status-line.md) | `dashd line`, `dashd top` and `dashd-tray`. |
| [API, SQL, MCP and OpenTelemetry](docs/api.md) | Read endpoints, `dashd query`, the MCP server, `/metrics`, OTLP export. |
| [The proxy and its budgets](docs/proxy.md) | Recording local models and direct API calls, response times, budgets that throttle or block. |
| [Teams and single sign-on](docs/team.md) | Developers and sharing, issued tokens, the Admin view, OpenID Connect. |
| [How it works](docs/how-it-works.md) | What is stored, incremental scanning, live updates, pricing and display currency, the source tree. |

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

## Security

By default, `dashd` binds to `127.0.0.1` with no authentication, refuses cross-site writes and DNS-rebinding requests, and does not accept pushes. A non-loopback address needs a token: browsers sign in at `/login`, API clients send `Authorization: Bearer <token>`. See [SECURITY.md](SECURITY.md) for the roles, token files and threat model.
