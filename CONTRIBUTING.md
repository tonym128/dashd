# Contributing

## Build and test

dashd needs Go 1.27.5 or later (the `toolchain` line in `go.mod`).

```bash
go build -o dashd ./cmd/dashd

make check        # everything CI checks: below, plus staticcheck, coverage and the tray
go test ./...
go test -race ./...
go vet ./...
gofmt -l .        # must print nothing
```

`make check` runs its steps in parallel and its last lines can look clean
after an earlier step failed, so go by its exit status. CI also runs
`govulncheck`, a headless-Chrome browser suite, fuzzing of the parsers and
the installers' linters, on Linux, macOS and Windows. All of it must be clean
before a PR merges.

The tray app is a separate module in `tray/`, so `./...` from the root does
not reach it: `cd tray && go test -race ./...`, or `make tray-check`. There are no external test dependencies; no database or
network fixture needs provisioning to run the suite.

## Layout

| Path | Holds |
|---|---|
| `cmd/dashd/` | entry point: flags, wiring, supervision |
| `internal/model/` | the types that cross package boundaries |
| `internal/source/` | one parser per agent, plus pricing and the protobuf reader |
| `internal/store/` | schema, idempotent writes, every read the web layer needs |
| `internal/scan/` | source discovery, incremental cursors, the background loop |
| `internal/web/` | HTTP handlers, auth and single sign-on, alerts, templates, assets |
| `internal/limits/` | plan-limit windows and the provider's own readings |
| `internal/line/` | the status line's figures and formatting |
| `internal/budget/`, `internal/proxy/` | the recording proxy and its budgets |
| `internal/oidc/` | OpenID Connect client, standard library only, with a fake provider in `oidctest/` |
| `internal/gitlog/` | commits and git remotes |
| `tray/` | `dashd-tray`, its own module because it needs a GUI library |
| `packaging/` | installers, service files, AUR, the tray build script |
| `site/` | the website: pages in `site/src`, `site/build.py`, and `site/demo` for screenshot data |
| `skills/dashd/` | the agent skill |

The dashboard's script is `internal/web/assets/dashboard.js`, which only sets up
the parts of the page in order; each view or control is its own module beside it.
Every `assets/*.js` is embedded and served, so a new one needs no Go change.

A schema change is a new `migrate_vN.go` in `internal/store/`, registered in
`store.go`. dashd backs the database up before running it.

The `source` package is the only place that knows what a log format looks like.
Parsers emit `model.Call` and `model.ToolCall`; everything downstream is a rollup.
Keep it that way — a parser that reaches into `store` or `web` to save itself is a
bug.

## Testing philosophy

Tests here assert **invariants**, not golden output. The regressions that cost
real time were re-counted rows, passes that quietly deleted history, and a
protobuf reader that returned a plausible wrong number — none of which shows up
in a diff, and none of which a snapshot of pretty-printed HTML would catch.

So: assert the property ("rescanning does not duplicate", "an idle pass does not
write", "a deleted log keeps its rows"), and let the test fail loudly with a
count or a diff of the two sides when it breaks. Do not add golden-file tests for
whole page renders.

Two tests do guard performance, because both regressions that made scanning
expensive presented identically as "the scan takes a few seconds": a no-op pass
is bounded by a timing assertion, and incremental resume is bounded by bytes
read.

## Adding a new agent source

1. A parser in `internal/source/` that yields `model.Call` / `model.ToolCall`,
   with its own incremental cursor.
2. Registration in `internal/scan/` so discovery finds it and the background
   loop drives it.
3. A fixture in `internal/source/testdata/` — a small log, or the leading slice of
   one, containing at least one complete record and ideally a truncated final
   line.
4. A test that exercises the cursor: append to the fixture and assert the new
   records appear exactly once, and that a rewrite drops what it removed.