# API, SQL, MCP and OpenTelemetry

## Read-only API, SQL queries & MCP

Give LLMs, scripts and external services a `-read-token` (`DASHD_READ_TOKEN` / `-read-token-file`), or an issued `read` token: it grants read-only access to the dashboard, read APIs, `/api/query` and `/mcp`, and refuses `/api/ingest`, `/api/reprice` and `/api/admin/*`. The Admin view's endpoints (`/api/admin/overview`, `/tokens`, `/users`, `/developers`) need an admin.

### Read-only HTTP JSON endpoints

All endpoints accept `Authorization: Bearer <token>` and the standard filter query parameters (`range`, `from`, `to`, `project`, `agent`, `model`, `machine`, `tag`):

| Endpoint | Returns |
|---|---|
| `GET /api/summary` | Full rollup payload (totals, burn windows, daily series, models, providers, projects, machines, tools, tags, facets, insights) |
| `GET /api/insights` | Ordered cost, efficiency, cache, budget and spike insights |
| `GET /api/optimize` | [Cost-saving recommendations](dashboard.md#cost-saving-recommendations), each with its spend, savings and whether the saving is measured or estimated; the last 30 days unless dates or `range` are given (`range=all` for everything) |
| `GET /api/digest?days=7` | Usage digest (`format=markdown` for raw Markdown, JSON by default) |
| `GET /api/stats` | Database totals, machines and per-source scan status |
| `GET /api/limits` | Plan-limit windows: usage, share of the limit, reset, burn rate, projected limit time, provider reading |
| `GET /api/plan-advice?months=3` | [Plan advisor](limits.md#plan-advisor): the last whole months per token, on your subscription and on the provider's other plans, with what is known about each |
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
| `GET /api/notes` | [Notes on the spending chart](dashboard.md#notes-on-the-spending-chart) for the usual filters, as this viewer may see them |
| `GET /api/me` | Who the request is signed in as (token, single sign-on or open) |
| `GET /api/events` | [Live updates](how-it-works.md#live-updates): a server-sent event stream of the data's version, no usage |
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

An [agent skill](../skills/dashd/SKILL.md) in this repository teaches Claude Code and other agents when to use these tools and how. Copy `skills/dashd` into `~/.claude/skills/` (or a project's `.claude/skills/`).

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
