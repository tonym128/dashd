# The dashd website

Published to https://tonym128.github.io/dashd/ by `.github/workflows/pages.yml` on pushes to `main` that touch the site, the CLI, the tray app or the skill, and on each release.

- `src/`: the pages. `_head.html`, `_header.html` and `_footer.html` are shared parts; `{{NAME}}` placeholders are filled in by the build.
- `build.py`: builds the site. The CLI reference on `cli.html` is generated from `dashd -h` and `dashd-tray -h`, so a new flag appears on the site with no edit here.
- `demo/`: writes a database of made-up usage (a four-person team, two months, every view populated) for the screenshots.

## Preview

```bash
go build -o /tmp/dashd ./cmd/dashd && (cd tray && go build -o /tmp/dashd-tray .)
python3 site/build.py --dashd /tmp/dashd --tray /tmp/dashd-tray --version "$(git describe --tags --abbrev=0)" --out /tmp/_site
python3 -m http.server -d /tmp/_site 8800
```

## Screenshots

```bash
go run ./site/demo -db /tmp/demo.db
TZ=UTC /tmp/dashd serve -db /tmp/demo.db -limits-file site/demo/limits.json -tz UTC -addr 127.0.0.1:8799
for v in overview insights sessions breakdown leaderboard planning team; do
  chromium --headless=new --hide-scrollbars --force-device-scale-factor=2 --window-size=1440,1000 \
    --virtual-time-budget=15000 --screenshot=/tmp/$v.png "http://127.0.0.1:8799/?view=$v&range=30d"
  magick /tmp/$v.png -resize 1440x -quality 82 site/src/assets/shots/$v.webp
done
magick /tmp/planning.png -crop 2880x780+0+840 +repage -resize 1440x -quality 85 site/src/assets/shots/limits.webp
```

Serve with `serve`, not `serve-and-scan`, and with `-tz UTC`: a scan of an empty home adds a "Sources" panel to the Overview, and the page names the time zone it buckets days in.
