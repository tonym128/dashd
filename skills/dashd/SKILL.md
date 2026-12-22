---
name: dashd
description: Answer questions about what coding agents cost and how much plan limit is left, from the user's own dashd data. Use when the user asks about AI or agent spend, token usage, which model, project, repository, machine or teammate costs the most, cache savings, a session's cost, budgets, or how close they are to a Claude, ChatGPT/Codex, Gemini or Antigravity usage limit, and dashd is installed (the dashd MCP tools are available, or the dashd command is on PATH).
---

# dashd

dashd stores one row per model request made by the user's coding agents (Claude Code, Codex CLI, Gemini CLI, Antigravity, OpenCode, pi and others), priced at list price. Answer from that data. Don't estimate from memory.

## Pick the route

1. **The dashd MCP tools are available** (`get_summary`, `get_limits`, ...): use them. They already know where the database or server is.
2. **Otherwise, use the CLI.** Run `dashd stats` first. If it reports no database, or the user works against a server, look for a server address in `DASHD_REMOTE` or ask for it. Then add `-remote <url> -read-token-file <path>` to each command (the token file is often `~/.config/dashd/read.token`).
3. **Neither works:** say dashd isn't set up here, and point to https://tonym128.github.io/dashd/.

Never print, echo or paste a token. Pass token files by path.

## Which tool answers what

| Question | MCP tool | CLI |
|---|---|---|
| Spend over a period, burn rate, top models, projects or machines | `get_summary` (with `range`, or `from`/`to`) | `dashd stats`, `dashd insights -since YYYY-MM-DD` |
| How close am I to my plan limit? When does it reset? | `get_limits` | `dashd status`, `dashd line -template full` |
| What changed, what's unusual, what to fix | `get_insights` | `dashd insights` |
| How could I spend less? Which model or habit costs more than it needs to? | `get_recommendations` (last 30 days unless `range` or dates are given) | `dashd optimize` |
| A week's or month's summary to paste somewhere | `get_digest` | `dashd digest -since YYYY-MM-DD` |
| Rank models, agents, projects, repos, machines or developers | `get_leaderboard` (`by`, `metric`: cost, tokens, output, calls, tps) | `dashd query` (see below) |
| Main agent vs subagents, tool follow-up costs, cache efficiency, one session's context pressure | `get_session_analytics` | `dashd insights -analytics [-session <id>]` |
| Who on the team spends what | `get_team` | (server only) |
| Recent or most expensive sessions | `list_sessions` | `dashd query` |
| Anything else | `get_schema`, then `query_sql` | `dashd query -schema`, then `dashd query -sql "..."` |

Filters that most tools and commands accept: `range` (such as `7d`, `30d`), `from`/`to` or `-since`/`-until` dates, `project`, `agent`, `model`, `machine`, and on a team server `developer`.

## SQL

Read-only (`SELECT`, `WITH`, `EXPLAIN`), with a 10-second timeout and a row cap. The tables you'll use most:

- **`call`**: one row per model request. `session_uid`, `agent`, `project`, `model`, `machine`, `developer`, `ts` (Unix seconds), `day` (`YYYY-MM-DD` in the server's time zone), `input_tokens`, `output_tokens`, `cache_read_tokens`, `cache_write_tokens`, `reasoning_tokens`, `total_tokens`, `llm_seconds`, `response_seconds` and `first_token_seconds` (measured by `dashd proxy` only, `NULL` otherwise), `cost_usd`, `priced` (0 when the model has no known price), `subagent` (empty for the main agent), `tool_uses`, `compacted`.
- **`session`**: `uid`, `agent`, `project`, `title`, `first_ts`, `last_ts`, `cost_usd`, `parent_uid`, `subagent`, `developer`.
- **`tool_call`**: `session_uid`, `agent`, `project`, `tool`, `seconds`, `is_error`.
- **`project_repo`**: `project` to `repo` (git remote host and path), to group checkouts of one repository.
- **`provider_usage`**: the provider's own limit readings: `provider`, `window_name`, `utilization` (percent), `resets_at`, `observed_at`.

Recipes:

```sql
-- Spend by model this month
SELECT model, ROUND(SUM(cost_usd), 2) AS usd, COUNT(*) AS calls
FROM call WHERE day >= strftime('%Y-%m-01', 'now') GROUP BY model ORDER BY usd DESC;

-- Daily spend, last 14 days
SELECT day, ROUND(SUM(cost_usd), 2) AS usd FROM call
WHERE day >= date('now', '-14 days') GROUP BY day ORDER BY day;

-- Most expensive sessions this week
SELECT uid, agent, project, title, ROUND(cost_usd, 2) AS usd FROM session
WHERE last_ts >= strftime('%s', 'now', '-7 days') ORDER BY cost_usd DESC LIMIT 10;

-- Cost by repository rather than checkout path
SELECT COALESCE(r.repo, c.project) AS repo, ROUND(SUM(c.cost_usd), 2) AS usd
FROM call c LEFT JOIN project_repo r ON r.project = c.project AND r.machine = c.machine
GROUP BY 1 ORDER BY usd DESC LIMIT 10;

-- Cache hit rate by model
SELECT model, ROUND(100.0 * SUM(cache_read_tokens) / NULLIF(SUM(input_tokens + cache_read_tokens + cache_write_tokens), 0), 1) AS hit_pct
FROM call GROUP BY model ORDER BY SUM(cost_usd) DESC;
```

## Read the numbers correctly

- **Costs are list-price estimates.** On a subscription (Claude Pro or Max, ChatGPT, Google AI Pro) the user doesn't pay per token. Say "worth $X at list price", not "you spent $X", unless they pay per token.
- **Plan limits:** when `get_limits` has a provider reading (`provider` with `utilization`), that's the figure the provider enforces. Lead with it, and give its reset time. dashd's own percentage is an estimate from the limits the user configured.
- **Unpriced calls** (`priced = 0`) have no known price. They aren't free. Mention them if they're a large share.
- **Private developers:** on a team server, people who haven't chosen to share appear as one "Private" group. Don't try to work out who they are, and don't guess at their figures.
- Give the period you measured ("since 1 December", "last 7 days"), and round dollars to cents.
