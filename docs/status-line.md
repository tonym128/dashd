# Status line, terminal view and tray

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
