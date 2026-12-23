# Which agents dashd reads

Claude Code's logs are read from `~/.claude/projects`, `~/.config/claude/projects`, and each directory `CLAUDE_CONFIG_DIR` names (comma-separated), so a moved or custom config directory is still found. Directories that are the same tree, through a link, are read once.

It also reads fifteen more agents, marked **unverified** because their parsers were written from public documentation and other trackers' source rather than tested against a real install: **Cursor**, **GitHub Copilot CLI**, **Factory Droid**, **Kiro CLI**, **Goose**, **Roo Code**, **Kilo Code** (extension and CLI), **OpenClaw**, **Hermes Agent**, **Grok Build**, **Kimi Code**, **Qwen Code**, **DeepSeek Harness**, **Cline** (extension and CLI) and **ZCode**. These are read only when you ask, so an unchecked parser can't put wrong figures on your dashboard:

1. `dashd doctor` lists the ones with logs on this machine, and `dashd doctor -probe <agent>` parses one's logs without storing anything and prints what it found. Compare that with the agent's own usage view and open an issue if they disagree.
2. Add `-unverified-agents` to `serve-and-scan`, `scan` or `push`, with `all` or a list: `-unverified-agents cursor,goose` (or `DASHD_UNVERIFIED_AGENTS=cursor,goose`).

The names are `cursor`, `copilot`, `droid`, `kiro`, `goose`, `roo`, `kilo`, `openclaw`, `hermes`, `grok`, `kimi`, `qwen`, `dsh`, `cline` and `zcode`. When logs are found but skipped, dashd says so in its log, in `dashd doctor`, in `dashd status` and in the dashboard's Sources panel (which covers the server's own scans; for a push agent, look at `dashd status` on that machine). Once a database, or a push agent's state, has read an agent's sessions, that agent stays on without the flag, so upgrading from a version that always read them loses nothing.
