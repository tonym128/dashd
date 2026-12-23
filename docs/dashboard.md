# The dashboard

## Notes on the spending chart

A short dated note, such as "switched to Opus" or "new machine", puts the reason for a change in spend beside it. Days with notes carry a flag on the Overview's spending chart; hover over it or focus it to read them, or see the list below the chart. The weekly and monthly charts flag the week or month each note falls in.

- **Who:** everyone who can open the dashboard reads notes. Adding, editing and deleting them needs an admin, like budgets and the rest of what a server shares; on a server with no tokens, that is a browser on the same machine.
- **Scope:** a note is about everything, or about one project, machine or developer. A scoped note is hidden while a filter leaves out what it is about. A note about a developer is shown only to those who may see [that developer's usage](team.md#team-features).
- **Dates** are days in the server's timezone, like the chart's, and cannot be in the future.
- **Limits:** one line of up to 200 characters, and 500 notes.

Notes are in the database, so every backup has them, and a digest lists those of its period. Notes about a developer are left out of a digest unless it is filtered to them. Through the API, with an admin token:

```bash
curl -H "Authorization: Bearer $ADMIN" -H 'Content-Type: application/json' \
  -d '{"action":"create","day":"2026-03-15","text":"switched to Opus","scope":"project","name":"/work/api"}' \
  http://127.0.0.1:8753/api/admin/notes
```

`update` takes the same fields plus the note's `id` and replaces them all; `delete` takes the `id`. `GET /api/notes` lists them.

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
