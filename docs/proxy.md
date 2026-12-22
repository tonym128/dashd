# The proxy and its budgets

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

## Response time and time to first token

The proxy times each call it records, and the Models table shows the median and 95th percentile per model. Agent logs carry no such timing, so the **Measured** column says how many of a model's calls the figures cover, and a model with none shows a dash.

- **Response:** from the moment the proxy starts forwarding the request until the last byte of the response arrives. It includes connecting and sending the request body.
- **First token:** from the same moment until the first generated content has arrived: text, reasoning or a tool call, not the events that only open the stream. Only streamed responses have one.
- **Not measured:** calls that failed or were cut off, were cancelled, were retried (by the proxy's connection, or by an SDK that sends `X-Stainless-Retry-Count`), or were delayed by a budget. Their timing is left empty, never zero.
- **Percentiles:** by nearest rank, so each is the time of a real call. With fewer than 20 measured calls, the 95th percentile is the slowest one.
- **Not the same as tokens/s:** that figure divides output tokens by the model time a log or engine reports (for Ollama and `llama-server`, their own timings), and covers scanned agents too.

The proxy forwards each piece as it arrives and looks into it only once the response is over, so measuring does not delay a stream. `GET /api/summary` and the models export carry the figures per model (`response_calls`, `response_p50`, `response_p95` and the same for `first_token_`, in seconds); the calls export and the `call` table have `response_seconds` and `first_token_seconds`, empty when not measured.

**Upgrading:** upgrade the server first, then the proxies. An older proxy keeps working with a newer server, and so do calls it had queued in its outbox; they have no latency. A newer proxy also works with an older server, but that server drops the latency of the calls it receives, and it can't be recovered later.

## Budget enforcement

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
- **Events:** soft alerts, blocks and throttles are logged, appended to `budget-events.jsonl` (beside the database, or beside `-state-db` with `-remote`) and sent to the webhook, ntfy topic and email addresses that are set (see [Alerts](limits.md#alerts)).
- **Overrides:** with `-admin-token`, an admin can lift a budget for a while. The override is logged as an event with its reason:

```bash
curl -H "Authorization: Bearer $ADMIN" http://127.0.0.1:8754/_dashd/budgets          # spend, limit, state
curl -H "Authorization: Bearer $ADMIN" -d '{"budget":"daily cap","for":"2h","reason":"release"}' \
  http://127.0.0.1:8754/_dashd/budgets/override                                      # "*" for all; "for":"0" clears
```

- **Changes:** the proxy re-reads its budgets file every 10 seconds, so an edit needs no restart. A file that is missing or not valid leaves the previous budgets in force and logs a warning. A budget that is new, or whose period, scope or match changed, starts from stored spend, or from zero with `-remote`.

### Editing budgets in the dashboard

The Admin view adds, edits and deletes budgets, with each one's current use beside it. It needs admin access.

- **Overall budgets** (daily and monthly) only alert. They are kept in the database. `-daily-budget` and `-monthly-budget` override them, and the page says so when they do.
- **Proxy budgets** are edited in the server's own `-budgets-file`. Start the server and a proxy **on the same machine** with the same file:

  ```bash
  dashd serve -budgets-file /var/lib/dashd/budgets.json …
  dashd proxy -budgets-file /var/lib/dashd/budgets.json -upstream …
  ```

  The server never sends budgets to a proxy. One on another machine reads its own file, which you edit there. The spend shown is what the server has recorded; a proxy with `-remote` counts only its own calls, so it can differ.
- **Hand edits are safe:** a change keeps the file's permissions, owner, key order and any fields dashd does not know, and is refused if the file changed since the page read it. The server must be able to write to the file's directory; in a container, mount the directory, not the file alone.
