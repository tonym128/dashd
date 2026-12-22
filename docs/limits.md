# Plan limits and alerts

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

## Alerts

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

## Plan advisor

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

The built-in entries are in [`internal/plans/plans.json`](../internal/plans/plans.json).

## The provider's own reading (optional)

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

## Waiting for room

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
