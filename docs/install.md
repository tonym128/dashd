# Containers, servers and upgrades

## Container usage

Images are published as `ghcr.io/tonym128/dashd`. Inside the container, `dashd` binds `127.0.0.1` by default.

```bash
# One-off scan without publishing the web UI
docker run --rm \
  -v "$HOME/.pi:/home/dashd/.pi:ro" \
  -v dashd-data:/var/lib/dashd \
  ghcr.io/tonym128/dashd scan
```

To expose the dashboard, bind a non-loopback address and give it a token (dashd refuses to start otherwise):

```bash
docker run -d -p 127.0.0.1:8753:8753 \
  -e DASHD_AUTH_TOKEN="$(openssl rand -hex 32)" \
  -v "$HOME/.claude:/home/dashd/.claude:ro" \
  -v dashd-data:/var/lib/dashd \
  ghcr.io/tonym128/dashd \
  serve-and-scan -addr 0.0.0.0:8753 \
    -models /usr/local/lib/dashd/models.json -db /var/lib/dashd/dashboard.db
```

Note that the container UID must match your local user to read `0700` agent directories, and the named volume must be owned by that UID. The image ships a baked-in price dump at `/usr/local/lib/dashd/models.json`.

### Sidecar push container

If your coding agents run inside another container, you can attach a `dashd push` sidecar sharing the agent's log volume and pointing at your central server:

```yaml
  dashd:
    image: ghcr.io/tonym128/dashd:latest
    restart: unless-stopped
    environment:
      DASHD_REMOTE: "http://dashd-server:8753"
      DASHD_INGEST_TOKEN: "${DASHD_INGEST_TOKEN:?set in .env}"
    command:
      - push
      - -interval=60s
      - -machine=my-service
      - -home=/agent
      - -state-db=/var/lib/dashd/push-state.db
      - -models=/usr/local/lib/dashd/models.json
    volumes:
      - dashd-state:/var/lib/dashd
      - agent-logs:/agent/.claude:ro
```

## Remote server & multi-machine push

Run `dashd serve` as a central server and push incremental logs from your **Linux**, **macOS** and **Windows** machines. Each session and call records its machine (`-machine`, default the hostname); the dashboard filters by machine and shows each one's health on the System tab.

### 1. Start the server

With [docker-compose.yml](../docker-compose.yml), which requires both tokens:

```bash
export DASHD_AUTH_TOKEN="$(openssl rand -hex 32)"     # people and the browser
export DASHD_INGEST_TOKEN="$(openssl rand -hex 32)"   # push agents, write-only
docker compose up -d
```

Or natively: `curl -fsSL https://raw.githubusercontent.com/tonym128/dashd/main/packaging/install.sh | bash -s -- --server`.

### 2. Install the push agent on each machine

Give each machine the **ingest** token, not the dashboard token.

- **Linux & macOS**:
  ```bash
  curl -fsSL https://raw.githubusercontent.com/tonym128/dashd/main/packaging/install.sh | bash
  # unattended:
  curl -fsSL .../install.sh | bash -s -- --remote https://dashd.example.com --token-file ./ingest.token --yes
  ```
- **Windows (PowerShell)**:
  ```powershell
  irm https://raw.githubusercontent.com/tonym128/dashd/main/packaging/install.ps1 | iex
  ```

The installers verify the download against the release's signed `checksums.txt`, store the token in a file only you can read, and install a service that restarts itself (systemd user unit, LaunchAgent, or a hidden scheduled task). `dashd status` shows the agent's last push and last error.

When the server can't be reached (no network, a restart, a 5xx or 429, a token being fixed), the push agent keeps each batch in `push-outbox/` beside its state database and moves on, so usage survives even if the agent's own logs are rotated away while a laptop is offline. Queued batches are sent oldest first as soon as the server answers, before anything new. A batch the server refuses outright is set aside as `.rejected` rather than retried forever. The outbox holds at most 2,000 batches or 256 MiB; beyond that the agent waits and re-reads the logs instead. `dashd status` shows how many batches are queued. Options include `--redact-paths`, `--auto-update 24h`, `--version` and `--uninstall`; see `install.sh --help`.

Packages: release pages carry `.deb`, `.rpm` and Arch packages, and there is a source [PKGBUILD](../packaging/aur/PKGBUILD). From v0.19.0, Homebrew and Scoop are updated by each release:

```bash
brew install --cask tonym128/tap/dashd                                # macOS and Linux
scoop bucket add tonym128 https://github.com/tonym128/scoop-bucket; scoop install dashd   # Windows
```

These install the binary only, not a service. Run `dashd update-models` once for current prices, then `dashd serve-and-scan`, or `dashd push` against a server.

## Upgrading & keeping up to date

### Central server (Docker)

Back up the database before major/schema-migrating upgrades, pull the latest image, and recreate the container (never run `docker compose down -v`, which deletes the database volume):

```bash
# Optional pre-upgrade backup (safe while serving)
docker exec dashd-server dashd backup -db /var/lib/dashd/dashboard.db -out /var/lib/dashd/pre-upgrade.bak

docker pull ghcr.io/tonym128/dashd:latest
docker compose up -d
```

To pin or roll back to a specific release, set `image: ghcr.io/tonym128/dashd:vX.Y.Z` in `docker-compose.yml`. A release that changes the schema also backs the database up on its own first, to `dashboard.db.bak-v<old version>` beside it. An older build refuses to open a newer schema, so roll back by [restoring the backup](#restoring-a-backup), not by pinning alone.

Upgrade the server before the push agents when a release adds fields that agents send: an older server ignores what it doesn't know.

### Host push agents & CLI binaries

```bash
dashd self-update
# Then restart your service manager:
systemctl --user restart dashd-push.service   # Linux (systemd)
# or pass --auto-update 24h to install.sh so push agents update themselves
```

`dashd-tray` checks for a new release daily and offers **Update to vX.Y.Z** in its menu; choosing it installs the release and restarts the app. With `-auto-update` (saved by `-save`) it installs new releases without asking. `dashd-tray -update` updates from the command line. The download is checked against the release's `dashd-tray_checksums.txt` first, and on macOS the whole app bundle is replaced. Its saved settings are kept.

### Restoring a backup

Stop everything that uses the database first: the server, and any scheduled `dashd scan`.

```bash
dashd restore -list                 # backups beside the database, and in -backup-dir if given
dashd restore -validate FILE        # validate one and compare it with the current database; changes nothing
dashd restore FILE                  # the same, then ask and replace it (-yes skips the question)

# Docker, with the compose file above
docker compose stop dashd
docker compose run --rm dashd restore -db /var/lib/dashd/dashboard.db /var/lib/dashd/pre-upgrade.bak
docker compose up -d
```

The backup must be a dashd database, pass SQLite's integrity check and have a schema version this build supports. The current database is saved beside the restored one as `dashboard.db.before-restore-<time>.bak`, with anything still in its WAL; restore that file to undo. Nothing removes these copies for you. If any step fails, the current database stays in place.

- **Usage since the backup.** The next scan reads what the logs gained since the backup, without counting anything twice. Push agents notice the change and resend their history. Calls whose logs are gone exist only in the saved copy.
- **Everything else goes back too.** Issued tokens and sign-on users are as they were, so check `dashd token list` and `dashd user list` for access you have revoked since. Calls pruned since the backup return, and calls sent to OpenTelemetry since are sent again.
- **Older schemas** are restored as they are. The next command that opens the database migrates it, so to go back to an older release, start that release next.
- **In-use check.** `restore` refuses while any process on the same system has the database open, even an idle server. It relies on file locks, which don't reach across machines on most network filesystems, or between a Docker Desktop container and its host. A server started in the instant the file is swapped can exit with an error; start it again.

### Keeping pricing current & verifying health

Run the server with `-models-refresh 24h` (enabled in [docker-compose.yml](../docker-compose.yml)) so `models.json` refreshes daily and pushes updates to clients automatically. For local-only installs, run `dashd update-models && dashd reprice`.

Verify everything after an upgrade:

```bash
dashd -version
dashd status    # shows push agent health and central server version
dashd doctor    # checks logs, pricing, database and remote reachability
```
