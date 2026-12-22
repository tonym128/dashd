#!/usr/bin/env python3
"""Build the dashd website into an output directory.

    python3 site/build.py --dashd ./dashd --tray ./dashd-tray --version v0.17.2 --out _site

Pages in site/src are filled in with the shared head, header and footer. The
CLI reference is generated from the binaries' own -h output, so it always
matches the release it is built from. Standard library only.
"""

import argparse
import html
import os
import re
import shutil
import subprocess
import sys

SRC = os.path.join(os.path.dirname(os.path.abspath(__file__)), "src")


def help_text(binary):
    # A neutral HOME keeps this machine's paths out of the flag defaults.
    env = dict(os.environ, HOME="/home/you", USERPROFILE="/home/you")
    out = subprocess.run([binary, "-h"], capture_output=True, text=True, env=env, cwd="/")
    return out.stdout + out.stderr


def neutral_default(name, value):
    """Rewrite defaults that depend on the machine the docs were built on."""
    if name == "machine":
        return "this machine's hostname"
    if name == "models":
        return "models.json beside the binary, else the built-in table"
    value = value.replace("/home/you", "~")
    return value


def parse_flags(text):
    """Go's flag.PrintDefaults format: '  -name type' then indented usage."""
    flags = []
    lines = text.splitlines()
    i = 0
    while i < len(lines):
        m = re.match(r"^  -(\S+)(?: (.+))?$", lines[i])
        if not m:
            i += 1
            continue
        name, typ = m.group(1), (m.group(2) or "").strip()
        usage = []
        i += 1
        while i < len(lines) and lines[i].startswith("    \t"):
            usage.append(lines[i].strip())
            i += 1
        desc = " ".join(usage)
        default = ""
        d = re.search(r" \(default (.+)\)$", desc)
        if d:
            default = d.group(1).strip('"')
            desc = desc[: d.start()]
        flags.append({"name": name, "type": typ, "desc": desc, "default": neutral_default(name, default) if default else ""})
    return flags


def parse_commands(text):
    cmds = []
    block = re.search(r"^Commands:\n(.*?)\n\n", text, re.S | re.M)
    for line in (block.group(1) if block else "").splitlines():
        m = re.match(r"^  (\S+)\s{2,}(.+)$", line)
        if m:
            cmds.append((m.group(1), m.group(2)))
    return cmds


def commands_for(flag):
    """The commands a flag's description says it is for ("for 'push'", "for insights/export")."""
    found = set()
    for m in re.finditer(r"[Ff]or ((?:'[\w-]+'(?:,? (?:and |or )?)?)+|[\w-]+(?:/[\w-]+)+)", flag["desc"]):
        found.update(re.findall(r"[\w-]+", m.group(1).replace("and", " ").replace("or", " ")))
    return found


# Usage examples for each command, shown under its description.
EXAMPLES = {
    "serve-and-scan": "dashd serve-and-scan                      # http://127.0.0.1:8753",
    "serve": "dashd serve -addr 0.0.0.0:8753 -auth-token-file /run/secrets/dashd -ingest-token-file /run/secrets/ingest",
    "scan": "dashd scan                                # one pass, then print totals",
    "push": "dashd push -remote https://dashd.example.com -ingest-token-file ~/.config/dashd/ingest.token",
    "status": "dashd status                              # last push, last error, limit windows",
    "reprice": "dashd reprice                             # price each call as of the day it was made",
    "prune": "dashd prune -before 2026-01-01",
    "backup": "dashd backup -out ~/dashd-backup.db",
    "restore": "dashd restore -list\ndashd restore -validate ~/dashd-backup.db        # validate only\ndashd restore ~/dashd-backup.db",
    "export": "dashd export -format json -since 2026-12-01 -out december.json",
    "digest": "dashd digest -since 2026-12-01",
    "update-models": "dashd update-models",
    "self-update": "dashd self-update",
    "doctor": "dashd doctor\ndashd doctor -probe cursor                 # parse one agent's logs without storing",
    "insights": "dashd insights -since 2026-12-01\ndashd insights -analytics -session <id>",
    "stats": "dashd stats -remote https://dashd.example.com -read-token-file ~/.config/dashd/read.token",
    "query": "dashd query -schema\ndashd query -sql \"SELECT agent, ROUND(SUM(cost_usd),2) FROM call GROUP BY agent\"",
    "mcp": "dashd mcp                                 # stdio, local database\ndashd mcp -remote https://dashd.example.com -read-token-file ~/.config/dashd/read.token",
    "proxy": "dashd proxy -upstream http://127.0.0.1:11434 -free",
    "line": "dashd line -template tmux\ndashd line -fields today,tokens,tps,limit\ndashd line -install claude-code",
    "token": "dashd token create -role ingest -developer maya -machine maya-mbp\ndashd token list\ndashd token revoke -id tok_…",
    "developer": "dashd developer list\ndashd developer share -developer maya\ndashd developer assign -developer admin",
    "user": "dashd user add -email maya@example.com -role admin\ndashd user list\ndashd user signout -email maya@example.com",
}


def esc(s):
    return html.escape(s, quote=True)


def code_spans(s):
    """Escape, then mark up -flags, 'commands' and file names as code."""
    s = esc(s)
    s = re.sub(r"(?<![\w/])(-[a-z][\w-]*)", r"<code>\1</code>", s)
    s = re.sub(r"&#x27;([\w -]+)&#x27;", r"<code>\1</code>", s)
    return s


def render_cli(dashd_help, tray_help):
    cmds = parse_commands(dashd_help)
    flags = parse_flags(dashd_help)
    names = {c for c, _ in cmds}
    by_cmd = {c: [] for c, _ in cmds}
    general = []
    for f in flags:
        used = commands_for(f) & names
        for c in used:
            by_cmd[c].append(f)
        if not used:
            general.append(f)

    out = ['<dl class="cli-cmds">']
    for c, d in cmds:
        out.append(f'<dt><a href="#cmd-{c}">{c}</a></dt><dd>{code_spans(d[0].upper() + d[1:])}</dd>')
    out.append("</dl>")
    commands_index = "\n".join(out)

    out = []
    for c, d in cmds:
        out.append(f'<div class="cli-cmd" id="cmd-{c}"><h3>dashd {c}</h3><p>{code_spans(d[0].upper() + d[1:])}.</p>')
        if c in EXAMPLES:
            out.append(f"<pre><code>{esc(EXAMPLES[c])}</code></pre>")
        own = by_cmd.get(c, [])
        if own:
            out.append("<p>Flags for this command: " + ", ".join(f'<a href="#flag-{esc(f["name"])}"><code>-{esc(f["name"])}</code></a>' for f in own) + ".</p>")
        out.append("</div>")
    commands_detail = "\n".join(out)

    rows = []
    for f in flags:
        typ = f'<span class="flag-type">{esc(f["type"])}</span>' if f["type"] else ""
        default = f'<span class="flag-default">Default: <code>{esc(f["default"])}</code></span>' if f["default"] else ""
        rows.append(
            f'<tr id="flag-{esc(f["name"])}"><td><span class="flag-name">-{esc(f["name"])}</span> {typ}</td>'
            f'<td>{code_spans(f["desc"])}{default}</td></tr>'
        )
    flag_table = "\n".join(rows)

    tray_rows = []
    for f in parse_flags(tray_help):
        typ = f'<span class="flag-type">{esc(f["type"])}</span>' if f["type"] else ""
        default = f'<span class="flag-default">Default: <code>{esc(f["default"])}</code></span>' if f["default"] else ""
        tray_rows.append(f'<tr><td><span class="flag-name">-{esc(f["name"])}</span> {typ}</td><td>{code_spans(f["desc"])}{default}</td></tr>')

    return {
        "CLI_COMMANDS": commands_index,
        "CLI_DETAIL": commands_detail,
        "CLI_FLAGS": flag_table,
        "CLI_FLAG_COUNT": str(len(flags)),
        "TRAY_FLAGS": "\n".join(tray_rows),
    }


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--dashd", required=True, help="a built dashd binary")
    ap.add_argument("--tray", help="a built dashd-tray binary")
    ap.add_argument("--version", required=True)
    ap.add_argument("--out", required=True)
    a = ap.parse_args()

    fill = {"VERSION": a.version}
    for part in ("head", "header", "footer"):
        with open(os.path.join(SRC, f"_{part}.html")) as fh:
            fill[part.upper()] = fh.read()
    tray_help = help_text(a.tray) if a.tray else ""
    fill.update(render_cli(help_text(a.dashd), tray_help))

    if os.path.exists(a.out):
        shutil.rmtree(a.out)
    shutil.copytree(SRC, a.out, ignore=shutil.ignore_patterns("_*.html"))

    for name in os.listdir(SRC):
        if not name.endswith(".html") or name.startswith("_"):
            continue
        with open(os.path.join(SRC, name)) as fh:
            page = fh.read()
        nav = {"NAV_GUIDE": "", "NAV_CLI": ""}
        if name == "guide.html":
            nav["NAV_GUIDE"] = ' aria-current="page"'
        if name == "cli.html":
            nav["NAV_CLI"] = ' aria-current="page"'
        # Parts first (they hold placeholders of their own), then values.
        for _ in range(2):
            for k, v in {**fill, **nav}.items():
                page = page.replace("{{" + k + "}}", v)
        left = re.findall(r"\{\{[A-Z_]+\}\}", page)
        if left:
            sys.exit(f"{name}: unfilled {sorted(set(left))}")
        with open(os.path.join(a.out, name), "w") as fh:
            fh.write(page)
    with open(os.path.join(a.out, ".nojekyll"), "w"):
        pass
    print(f"built {a.out} for {a.version}")


if __name__ == "__main__":
    main()
