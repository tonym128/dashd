// Command line parsing for dashd.
//
// This file exists separately from main.go because the decision of *what* to run
// is worth testing on its own: the whole of a user's intent is `argv`, and the
// bug this replaces was entirely a bug in reading it. parseArgs is a pure
// function of its arguments, so the table test needs no process, no port and no
// database.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tonym128/dashd/internal/plans"
)

// defaultCommand runs when no command is named. Preserved deliberately: `dashd`
// on its own is a documented way to start the dashboard and scan in the
// background.
const defaultCommand = "serve-and-scan"

// commands is the complete set. It is a slice rather than inline cases in a
// switch so that the same list can be printed in the error message and the
// usage text, which is the only way those two stay in agreement.
var commands = []string{"serve-and-scan", "serve", "scan", "push", "status", "reprice", "prune", "backup", "restore", "export", "digest", "update-models", "self-update", "doctor", "config", "insights", "optimize", "plans", "otel", "top", "stats", "query", "mcp", "proxy", "line", "wait", "token", "developer", "user", "completion"}

// subcommands are the commands that take a second word: `dashd token create`.
var subcommands = map[string][]string{
	"token":      {"create", "list", "revoke"},
	"developer":  {"list", "share", "unshare", "assign"},
	"user":       {"list", "add", "remove", "signout"},
	"completion": {"bash", "zsh", "fish"},
}

// options is the parsed command line.
type options struct {
	// config is the config file, and given the flags on the command line,
	// which it must not override. See config.go.
	config string
	given  map[string]bool

	db            string
	addr          string
	interval      time.Duration
	home          string
	models        string
	modelsRefresh time.Duration
	opencode      string
	// unverified opts in to agents whose parsers are unverified: all, or a
	// comma-separated list.
	unverified  string
	probe       string
	machine     string
	remote      string
	once        bool
	backupEvery time.Duration
	backupKeep  int
	backupDir   string
	// restoreFrom is the backup `dashd restore` was given; validateOnly and
	// listBackups are its two modes that change nothing.
	restoreFrom   string
	validateOnly  bool
	listBackups   bool
	git           bool
	currentPrices bool
	before        string
	dailyBudget   float64
	monthlyBudget float64
	// authToken is empty unless -auth-token was given, which means "no
	// authentication", not "authentication with an empty secret".
	authToken   string
	readToken   string
	ingestToken string
	adminToken  string
	// The *File variants read a token from a file, which keeps it out of argv
	// (world-readable via ps on Linux) and out of the environment.
	authTokenFile     string
	readTokenFile     string
	ingestTokenFile   string
	adminTokenFile    string
	machineTokensFile string
	// developer attributes usage to a person; see the team features.
	developer string
	// defaultDeveloper is who a server attributes usage to when nothing
	// names anyone, and who its own tokens sign in as.
	defaultDeveloper string
	// sub is the second word of a command that takes one (token create).
	sub string
	// tokenRole, tokenLabel and tokenID configure `dashd token`.
	tokenRole  string
	tokenLabel string
	tokenID    string
	// machineSet is true when -machine was given rather than defaulted, so
	// `token create` binds a machine only when asked to. roleSet likewise
	// tells `user add` to keep its own default role.
	machineSet bool
	roleSet    bool
	// email and disabled configure `dashd user`.
	email    string
	disabled bool

	// Single sign-on with an OpenID Connect provider.
	oidcIssuer           string
	oidcClientID         string
	oidcClientSecret     string
	oidcClientSecretFile string
	oidcAdmins           string
	oidcAllowedDomains   string
	oidcName             string
	oidcSessionTTL       time.Duration
	publicURL            string

	acceptIngest   bool
	insecureNoAuth bool
	allowedHosts   string
	trustProxy     bool
	tlsCert        string
	tlsKey         string
	tz             string
	currency       string
	exchangeRate   float64

	// prune
	includeUndated bool
	vacuum         bool

	// push
	stateDB      string
	resync       bool
	redactPaths  string
	redactTitles bool
	autoUpdate   time.Duration

	// insights / export / digest filters
	since       string
	until       string
	project     string
	agent       string
	modelFilter string
	onlyMachine string
	jsonOut     bool
	format      string
	out         string
	webhookURL  string
	// Where else alerts and digests go; see notifiers.
	ntfyURL, ntfyToken, ntfyTokenFile          string
	smtpServer, smtpTLS                        string
	smtpUsername, smtpPassword, smtpPasswdFile string
	emailFrom, emailTo                         string
	// limitAlerts are the plan-limit percentages that alert.
	limitAlerts string
	digestEvery time.Duration
	// query
	sqlQuery   string
	showSchema bool
	queryLimit int

	// proxy
	upstream   string
	listen     string
	skipAgents string
	free       bool

	tagsFile string
	// limitsFile configures plan-limit windows; providerUsage turns on the
	// provider usage reader (see internal/limits).
	limitsFile string
	// plansFile changes the table of subscription prices; planMonths is how
	// many whole months 'plans' compares.
	plansFile  string
	planMonths int

	// The `line` command: lineTemplate is a preset or Go template,
	// lineSession the agent's session id, lineInstall a status line to
	// install into, lineTTL how long a result is reused.
	lineTemplate string
	lineSession  string
	// analytics switches insights to the session-analytics breakdown.
	analytics   bool
	lineInstall string
	lineTTL     time.Duration
	// lineFields picks named segments instead of a template, joined by
	// lineSep.
	lineFields string
	lineSep    string
	yes        bool
	// wait: the level to wait for, which windows (with agent), how long, and
	// how old a figure may be. See wait.go.
	untilLimit float64
	account    string
	window     string
	maxWait    time.Duration
	maxAge     time.Duration
	check      bool
	quiet      bool
	// budgetsFile configures the proxy's enforced budgets.
	budgetsFile   string
	providerUsage bool
	// period is the range `dashd top` starts on.
	period string

	// OpenTelemetry export: otel, and -otel-every for the serve commands.
	otelEndpoint    string
	otelHeaders     string
	otelHeadersFile string
	otelServiceName string
	otelSignals     string
	otelEvery       time.Duration
	otelReset       bool

	verbose bool
	showVer bool
}

// newFlagSet builds the flag set. It is separate so that both parseArgs and
// printUsage describe the same flags; usage text cannot drift from the parser
// because it is generated from this.
func newFlagSet(o *options, out io.Writer) *flag.FlagSet {
	home, _ := os.UserHomeDir()
	fs := flag.NewFlagSet("dashd", flag.ContinueOnError)
	fs.SetOutput(out)
	fs.StringVar(&o.config, "config", "",
		"read settings from this JSON file, whose keys are flag names (also DASHD_CONFIG; default: dashd/config.json in the user config directory, if it exists; an empty value reads none); see 'config'")
	fs.StringVar(&o.db, "db", filepath.Join(home, ".local/share/dashd/dashboard.db"),
		"path to the SQLite database")
	fs.StringVar(&o.addr, "addr", "127.0.0.1:8753",
		"address to serve on; 0.0.0.0 exposes the dashboard to the network, so pair it with -auth-token")
	fs.DurationVar(&o.interval, "interval", 30*time.Second,
		"how often to scan for new activity")
	fs.StringVar(&o.home, "home", home, "directory to look for agent logs under")
	fs.StringVar(&o.models, "models", defaultModelsPath(),
		"path to the OpenRouter models.json price dump")
	fs.DurationVar(&o.modelsRefresh, "models-refresh", 0,
		"auto-update models.json from OpenRouter on this interval (e.g. 24h); 0 disables")
	fs.StringVar(&o.opencode, "opencode", "",
		"path to the OpenCode database (default: inside -home)")
	fs.StringVar(&o.unverified, "unverified-agents", "",
		"for 'serve-and-scan', 'scan' and 'push', also read agents whose parsers are unverified: all, or a comma-separated list (e.g. cursor,goose); one this database has already read stays on without it (also DASHD_UNVERIFIED_AGENTS)")
	fs.StringVar(&o.probe, "probe", "",
		"for 'doctor', parse one agent's logs without storing anything and report what was found")
	fs.StringVar(&o.machine, "machine", defaultHostname(),
		"machine name attached to scanned sessions and calls")
	fs.StringVar(&o.tokenRole, "role", "ingest",
		"for 'token create', the token's role: ingest (push only), read (dashboard and read APIs) or admin; for 'user add', read (default) or admin")
	fs.StringVar(&o.tokenLabel, "label", "",
		"for 'token create', a note to tell tokens apart in 'token list'")
	fs.StringVar(&o.tokenID, "id", "",
		"for 'token revoke', the id 'token list' shows")
	fs.StringVar(&o.email, "email", "", "for 'user add|remove|signout', the person's email address")
	fs.BoolVar(&o.disabled, "disabled", false, "for 'user add', add or set the user as disabled (signs them out)")
	fs.StringVar(&o.oidcIssuer, "oidc-issuer", "",
		"turn on single sign-on with this OpenID Connect issuer URL (e.g. https://accounts.google.com)")
	fs.StringVar(&o.oidcClientID, "oidc-client-id", "", "the OpenID Connect client id registered for dashd")
	fs.StringVar(&o.oidcClientSecretFile, "oidc-client-secret-file", "",
		"read the OpenID Connect client secret from this file (or DASHD_OIDC_CLIENT_SECRET); omit for a public client")
	fs.StringVar(&o.oidcAdmins, "oidc-admins", "",
		"comma-separated emails that are always admins when they sign in with single sign-on")
	fs.StringVar(&o.oidcAllowedDomains, "oidc-allowed-domains", "",
		"comma-separated email domains whose verified users may sign in as read-only without being added first")
	fs.StringVar(&o.oidcName, "oidc-name", "single sign-on", "the provider's name on the sign-in button")
	fs.DurationVar(&o.oidcSessionTTL, "oidc-session-ttl", 7*24*time.Hour, "how long a single sign-on sign-in lasts")
	fs.StringVar(&o.publicURL, "public-url", "",
		"the dashboard's external URL (e.g. https://dashd.example.com); the sign-on redirect URI is this plus /auth/sso/callback")
	fs.StringVar(&o.developer, "developer", "",
		"who scanned, pushed or proxied usage belongs to (a token issued to a developer overrides it); for 'token create' and 'developer', the developer")
	fs.StringVar(&o.defaultDeveloper, "default-developer", "",
		"for 'serve' and 'serve-and-scan', who usage belongs to when nothing names a developer (pushes whose token and agent name nobody, and local scans without -developer); signing in with the server's own tokens is signing in as them (also DASHD_DEFAULT_DEVELOPER)")
	fs.StringVar(&o.remote, "remote", "",
		"remote dashd base URL for 'push' (e.g. https://dashd.example.com; also DASHD_REMOTE)")
	fs.BoolVar(&o.once, "once", false,
		"for 'push', run a single pass and exit instead of looping on -interval; for 'top', print one frame and exit")
	fs.StringVar(&o.before, "before", "",
		"for 'prune', delete calls older than this YYYY-MM-DD date")
	fs.Float64Var(&o.dailyBudget, "daily-budget", 0,
		"optional soft daily spending budget in USD for alerts/insights; overrides the one set in the dashboard")
	fs.Float64Var(&o.monthlyBudget, "monthly-budget", 0,
		"optional soft monthly spending budget in USD for alerts/insights; overrides the one set in the dashboard")
	fs.StringVar(&o.authToken, "auth-token", "",
		"require/send this bearer token (also DASHD_AUTH_TOKEN); empty disables authentication")
	fs.StringVar(&o.readToken, "read-token", "",
		"optional read-only bearer token for dashboard, read APIs, /api/query and /mcp (also DASHD_READ_TOKEN); cannot ingest or run admin actions")
	fs.StringVar(&o.ingestToken, "ingest-token", "",
		"optional write-only bearer token for /api/ingest and /api/models (also DASHD_INGEST_TOKEN)")
	fs.StringVar(&o.adminToken, "admin-token", "",
		"optional token required for admin actions (reprice, prune, forget, rename); also DASHD_ADMIN_TOKEN. Without it the -auth-token grants admin")
	fs.StringVar(&o.authTokenFile, "auth-token-file", "", "read -auth-token from this file (keeps it out of argv)")
	fs.StringVar(&o.readTokenFile, "read-token-file", "", "read -read-token from this file")
	fs.StringVar(&o.ingestTokenFile, "ingest-token-file", "", "read -ingest-token from this file")
	fs.StringVar(&o.adminTokenFile, "admin-token-file", "", "read -admin-token from this file")
	fs.StringVar(&o.machineTokensFile, "machine-tokens-file", "",
		"file of `machine token` lines; each token may only push as its machine")
	fs.BoolVar(&o.acceptIngest, "accept-ingest", false,
		"accept POST /api/ingest from push agents (on by default for 'serve' and whenever an ingest token is set)")
	fs.BoolVar(&o.insecureNoAuth, "insecure-no-auth", false,
		"allow a non-loopback -addr without -auth-token (exposes all data to the network)")
	fs.StringVar(&o.allowedHosts, "allowed-hosts", "",
		"comma-separated hostnames accepted in the Host header when no -auth-token is set (DNS-rebinding defence); * disables")
	fs.BoolVar(&o.trustProxy, "trust-proxy", false,
		"trust X-Forwarded-For / X-Forwarded-Proto from a reverse proxy")
	fs.StringVar(&o.tlsCert, "tls-cert", "", "serve HTTPS with this certificate file (with -tls-key)")
	fs.StringVar(&o.tlsKey, "tls-key", "", "serve HTTPS with this key file (with -tls-cert)")
	fs.StringVar(&o.tz, "tz", "",
		"IANA timezone used to bucket calls into days (default: the host's local zone; also DASHD_TZ)")
	fs.StringVar(&o.currency, "currency", "",
		"show amounts in this currency, such as AUD or EUR, instead of US dollars; needs -exchange-rate (also DASHD_CURRENCY)")
	fs.Float64Var(&o.exchangeRate, "exchange-rate", 0,
		"how much of -currency one US dollar buys, such as 1.52; dashd never looks a rate up (also DASHD_EXCHANGE_RATE)")
	fs.BoolVar(&o.includeUndated, "include-undated", false, "for 'prune', also delete calls with no timestamp")
	fs.BoolVar(&o.vacuum, "vacuum", true, "for 'prune', VACUUM afterwards to reclaim disk space")
	fs.StringVar(&o.stateDB, "state-db", filepath.Join(home, ".local/share/dashd/push-state.db"),
		"for 'push' and 'status', the local cursor database")
	fs.BoolVar(&o.currentPrices, "current-prices", false,
		"for 'reprice', forget the recorded price history and apply today's prices to all of it")
	fs.BoolVar(&o.git, "git", false,
		"read recent commits (hash, times, subject, branch, pull request) in the projects agents worked in, and the branch each call was made on, to show what each cost; 'push' sends them to the server")
	fs.DurationVar(&o.backupEvery, "backup-every", 0,
		"write a rotating backup of the database on this interval (e.g. 24h); 0 disables")
	fs.IntVar(&o.backupKeep, "backup-keep", 7, "how many automatic backups to keep")
	fs.StringVar(&o.backupDir, "backup-dir", "", "where automatic backups go (default: beside the database)")
	fs.BoolVar(&o.validateOnly, "validate", false, "for 'restore', validate the backup and compare it with the current database, changing nothing")
	fs.BoolVar(&o.listBackups, "list", false, "for 'restore', list the backups in -backup-dir and beside the database")
	fs.BoolVar(&o.resync, "resync", false, "for 'push', forget local cursors and resend all history")
	fs.StringVar(&o.redactPaths, "redact-paths", "none",
		"for 'push', how project and log paths are sent: none, home (strip $HOME), basename, or hash")
	fs.BoolVar(&o.redactTitles, "redact-titles", false, "for 'push', do not send session titles or commit subjects, and send branch names as hashes")
	fs.DurationVar(&o.autoUpdate, "auto-update", 0,
		"for 'push', check for a new release on this interval and restart into it (e.g. 24h); 0 disables")
	fs.StringVar(&o.since, "since", "", "for insights/optimize/export/digest, only calls on or after YYYY-MM-DD")
	fs.StringVar(&o.until, "until", "", "for insights/optimize/export/digest, only calls on or before YYYY-MM-DD")
	fs.StringVar(&o.project, "project", "", "for insights/optimize/export/digest/top, comma-separated projects")
	fs.StringVar(&o.agent, "agent", "", "for insights/optimize/export/digest/top, comma-separated agents; for 'wait', only accounts these agents belong to")
	fs.StringVar(&o.modelFilter, "model", "", "for insights/optimize/export/digest/top, comma-separated models")
	fs.StringVar(&o.onlyMachine, "only-machine", "", "for insights/optimize/export/digest/top, comma-separated machines")
	fs.BoolVar(&o.jsonOut, "json", false, "for insights/optimize/plans/status/wait, print JSON")
	fs.StringVar(&o.format, "format", "csv", "for 'export', csv or json")
	fs.StringVar(&o.out, "out", "", "for 'export'/'backup', the output file (export defaults to stdout); for 'otel', write the first batch's requests here instead of sending them")
	fs.StringVar(&o.webhookURL, "webhook-url", "",
		"POST budget alerts and digests to this URL (Slack/Discord-compatible JSON; also DASHD_WEBHOOK_URL)")
	fs.StringVar(&o.ntfyURL, "ntfy-url", "",
		"publish budget alerts and digests to this ntfy topic, such as https://ntfy.sh/my-topic (also DASHD_NTFY_URL)")
	fs.StringVar(&o.ntfyTokenFile, "ntfy-token-file", "",
		"with -ntfy-url, read the ntfy access token from this file (or DASHD_NTFY_TOKEN); omit for an open topic")
	fs.StringVar(&o.emailTo, "email-to", "",
		"email budget alerts and digests to these comma-separated addresses; needs -email-from and -smtp-server (also DASHD_EMAIL_TO)")
	fs.StringVar(&o.emailFrom, "email-from", "",
		"with -email-to, the sender's address (also DASHD_EMAIL_FROM)")
	fs.StringVar(&o.smtpServer, "smtp-server", "",
		"with -email-to, the mail server as host or host:port (also DASHD_SMTP_SERVER)")
	fs.StringVar(&o.smtpTLS, "smtp-tls", "",
		"with -smtp-server, starttls, tls (from the first byte) or none (no encryption, so no sign-in); default tls on port 465, otherwise starttls (also DASHD_SMTP_TLS)")
	fs.StringVar(&o.smtpUsername, "smtp-username", "",
		"with -smtp-server, the user name to sign in with (also DASHD_SMTP_USERNAME); omit for a server that needs none")
	fs.StringVar(&o.smtpPasswdFile, "smtp-password-file", "",
		"with -smtp-username, read the password from this file (or DASHD_SMTP_PASSWORD)")
	fs.StringVar(&o.limitAlerts, "limit-alerts", "80,95,100",
		"with -limits-file and -webhook-url, -ntfy-url or -email-to, alert when a plan-limit window reaches these percentages (comma-separated), once each until it resets; off disables")
	fs.DurationVar(&o.digestEvery, "digest-every", 0,
		"with -webhook-url, -ntfy-url or -email-to, send a usage digest on this interval (e.g. 168h for weekly); 0 disables")
	fs.StringVar(&o.sqlQuery, "sql", "", "for 'query', a single read-only SQL query (SELECT, WITH, EXPLAIN)")
	fs.BoolVar(&o.showSchema, "schema", false, "for 'query', print the SQLite schema instead of running SQL")
	fs.IntVar(&o.queryLimit, "limit", 500, "for 'query', maximum rows to return (max 5000)")
	fs.StringVar(&o.upstream, "upstream", "", "for 'proxy', upstream LLM server URL (e.g. http://127.0.0.1:11434 or http://127.0.0.1:8080)")
	fs.StringVar(&o.listen, "listen", "127.0.0.1:8754", "for 'proxy', local address to listen on")
	fs.StringVar(&o.skipAgents, "skip-agents", "opencode,claude-code,claude-cli,codex,gemini-cli,antigravity,pi-agent",
		"for 'proxy', comma-separated User-Agent substrings to skip recording (avoids duplicating scanned harnesses)")
	fs.StringVar(&o.budgetsFile, "budgets-file", "",
		"for 'proxy', JSON file of budgets to enforce (alert, throttle or block); for a server, the same file, to edit in the Admin view; see docs/proxy.md")
	fs.BoolVar(&o.free, "free", false, "for 'proxy', record calls as $0.00 priced (ideal for local ollama/llama-server)")
	fs.StringVar(&o.tagsFile, "tags-file", "",
		"JSON file mapping a tag (client, team, cost centre) to a list of project path prefixes")
	fs.StringVar(&o.limitsFile, "limits-file", "",
		"JSON file of subscription accounts and their usage windows (5-hour block, weekly) for plan-limit tracking")
	fs.StringVar(&o.plansFile, "plans-file", "",
		"JSON file that changes, adds to or removes from the built-in table of subscription prices used by 'plans' and the Planning view")
	fs.IntVar(&o.planMonths, "months", plans.DefaultMonths,
		"for 'plans', how many whole calendar months to compare (1 to 12)")
	fs.BoolVar(&o.providerUsage, "provider-usage", false,
		"for 'push' and 'serve-and-scan', read limit utilization from Claude's usage endpoint with Claude Code's local OAuth token (its credentials file, or the Keychain on macOS), and from 'agy usage' when Antigravity's CLI is installed; only percentages are stored or pushed")
	fs.StringVar(&o.period, "period", "7d",
		"for 'top', the period to start on: today, 7d, 30d, mtd or all")
	fs.StringVar(&o.otelEndpoint, "otel-endpoint", "",
		"for 'otel' and -otel-every, the OTLP/HTTP collector's base URL; /v1/traces and /v1/metrics are added (also OTEL_EXPORTER_OTLP_ENDPOINT; default http://localhost:4318)")
	fs.StringVar(&o.otelHeadersFile, "otel-headers-file", "",
		"for 'otel' and -otel-every, read headers for the collector (key=value,key=value, such as an API key) from this file (also OTEL_EXPORTER_OTLP_HEADERS)")
	fs.StringVar(&o.otelServiceName, "otel-service-name", "",
		"for 'otel' and -otel-every, the service.name sent with the data (also OTEL_SERVICE_NAME; default dashd)")
	fs.StringVar(&o.otelSignals, "otel-signals", "traces,metrics",
		"for 'otel' and -otel-every, what to send: traces, metrics or both")
	fs.DurationVar(&o.otelEvery, "otel-every", 0,
		"for 'serve' and 'serve-and-scan', export new calls to an OpenTelemetry collector on this interval (e.g. 1m); 0 disables")
	fs.BoolVar(&o.otelReset, "otel-reset", false,
		"for 'otel', forget what was exported before and send all matching history again")
	fs.BoolVar(&o.verbose, "verbose", false, "log every request and scan detail")
	fs.StringVar(&o.lineTemplate, "template", "default",
		"for 'line', a preset (default, claude-code, tmux, prompt, full, tokens, json) or a Go template")
	fs.StringVar(&o.lineSession, "session", "",
		"for 'line', the session to show the cost of (claude-code reads it from stdin); for 'insights -analytics', the session to show context pressure for")
	fs.BoolVar(&o.analytics, "analytics", false,
		"for 'insights', print session analytics: subagents, tool follow-up costs, efficiency")
	fs.StringVar(&o.lineInstall, "install", "",
		"for 'line', install it as a status line: claude-code")
	fs.StringVar(&o.lineFields, "fields", "",
		"for 'line', comma-separated segments in order, instead of -template: today, session, week, month, tokens, output, "+
			"week-tokens, month-tokens, tps, model, model-share, calls, sessions, burn, limit, reset")
	fs.StringVar(&o.lineSep, "separator", " · ", "for 'line' with -fields, what goes between segments")
	fs.DurationVar(&o.lineTTL, "line-ttl", 15*time.Second,
		"for 'line', how long a computed line is reused from the cache")
	fs.Float64Var(&o.untilLimit, "until-limit", 50,
		"for 'wait', the percentage every chosen plan-limit window must be at or below")
	fs.StringVar(&o.account, "account", "", "for 'wait', comma-separated accounts from the limits file (default: all)")
	fs.StringVar(&o.window, "window", "", "for 'wait', comma-separated window names from the limits file, such as 5-hour or weekly (default: all)")
	fs.DurationVar(&o.maxWait, "max-wait", 0,
		"for 'wait', give up after this long and exit 4 (e.g. 6h); 0 waits as long as it takes")
	fs.DurationVar(&o.maxAge, "max-age", 15*time.Minute,
		"for 'wait', treat a provider reading or usage data older than this as unknown, which never counts as room")
	fs.BoolVar(&o.check, "check", false,
		"for 'wait', look once and exit: 0 room, 5 above the level, 6 unknown")
	fs.BoolVar(&o.quiet, "quiet", false, "for 'wait', print nothing but errors (and the -json result)")
	fs.BoolVar(&o.yes, "yes", false, "answer yes to a confirmation (line -install, restore)")
	fs.BoolVar(&o.showVer, "version", false, "print the version, commit and build date, then exit")
	return fs
}

// parseArgs reads argv into options and a command.
//
// The command may appear before the flags, after them, or between them:
//
//	dashd stats
//	dashd -verbose stats
//	dashd stats -verbose
//
// flag.Parse stops at the first non-flag argument and, worse, quietly ignores
// everything after it, so the naive "look at os.Args[1], then hand the rest to
// flag" arrangement turned `dashd -models /nope.json -db foo.db stats` into an
// unattended `serve-and-scan` of the user's real home directory with none of
// their flags applied. So instead of parsing once, this loops: parse, lift the
// leading positional off the remainder, parse again. Interleaving costs nothing
// and every flag is honoured wherever the user typed it.
func parseArgs(argv []string) (options, string, error) {
	var o options
	// The flag package's own output is suppressed so that there is exactly one
	// place that writes usage, and it is the one that knows about commands.
	// Otherwise `-h` prints the bare flag list first and the useful text second,
	// and a bad flag prints its error twice.
	fs := newFlagSet(&o, io.Discard)

	var positional []string
	rest := argv
	for {
		if err := fs.Parse(rest); err != nil {
			return o, "", err
		}
		rest = fs.Args()
		if len(rest) == 0 {
			break
		}
		positional = append(positional, rest[0])
		rest = rest[1:]
	}

	o.given = map[string]bool{}
	fs.Visit(func(f *flag.Flag) {
		o.given[f.Name] = true
		switch f.Name {
		case "machine":
			o.machineSet = true
		case "role":
			o.roleSet = true
		}
	})
	if len(positional) == 2 && positional[0] == "config" && slices.Contains(commands, positional[1]) {
		// Which command's settings to show; the default command's without it.
		o.sub = positional[1]
		positional = positional[:1]
	}
	if len(positional) >= 1 {
		if subs, ok := subcommands[positional[0]]; ok {
			if len(positional) < 2 || !slices.Contains(subs, positional[1]) {
				return o, "", fmt.Errorf("%s needs one of: %s", positional[0], strings.Join(subs, ", "))
			}
			o.sub = positional[1]
			positional = append(positional[:1], positional[2:]...)
		}
	}
	if len(positional) == 2 && positional[0] == "restore" {
		o.restoreFrom = positional[1]
		positional = positional[:1]
	}
	if len(positional) > 1 {
		return o, "", fmt.Errorf("unexpected argument %q: dashd takes one command and any number of flags",
			positional[1])
	}

	command := defaultCommand
	if len(positional) == 1 {
		command = positional[0]
	}
	// An unrecognised command is an error, never a fallback to the default.
	// Falling back here would be the worst possible failure: a typo in a cron
	// entry becomes a resident process serving a dashboard nobody asked for,
	// pointed at a real home directory.
	if !slices.Contains(commands, command) {
		return o, "", fmt.Errorf("unknown command %q (want one of: %s)",
			command, strings.Join(commands, ", "))
	}
	return o, command, nil
}

func defaultHostname() string {
	h, err := os.Hostname()
	if err != nil {
		return ""
	}
	return h
}

// printUsage writes the commands and the real flag set.
func printUsage(out io.Writer) {
	var o options
	fs := newFlagSet(&o, out)

	fmt.Fprint(out, `dashd serves the cost dashboard and keeps its database up to date.

Usage:
  dashd [flags] [command]

The command may come before or after the flags. With no command at all, dashd
serves the dashboard and scans in the background (serve-and-scan).

Commands:
  serve-and-scan  serve the dashboard and scan on an interval (default)
  serve           serve the dashboard only; data is maintained elsewhere
  scan            one scan pass, print totals, exit (for cron or a timer)
  push            scan local logs and push updates to a remote dashd server
  status          show this machine's push state: last push, last error, cursors
  reprice         re-cost every stored call at the price in force when it was made
  prune           delete calls older than -before YYYY-MM-DD and vacuum the DB
  backup          write a consistent copy of the database to -out (safe while serving)
  restore         check a backup and put it back in place of the database, saving the current one first: restore FILE (-validate, -list, -yes)
  export          write calls as CSV or JSON (-format, -out, filter flags)
  digest          print a Markdown usage digest (or send it to -webhook-url, -ntfy-url and -email-to)
  update-models   download the latest OpenRouter model pricing to -models
  self-update     download and install the latest dashd release binary
  doctor          check local agent logs, pricing, database, and remote server
  config          print the settings in effect and where each came from, secrets hidden: config, or config push for another command's
  insights        print plain-English usage and cost insights (local DB or -remote)
  optimize        print cost-saving recommendations with their savings, last 30 days by default (local DB or -remote)
  plans           compare what the last whole months would have cost per token with your subscription and the provider's others (-months, -limits-file; local DB or -remote)
  top             full-screen terminal view of spend: periods, models, projects, agents, sessions, tools, machines, limits (local DB or -remote)
  otel            send calls and tool calls not yet exported to an OpenTelemetry collector over OTLP/HTTP, as traces and metrics (filter flags; -out writes the first batch instead of sending)
  stats           print totals from the database (local DB or -remote)
  query           run a read-only SQL query (-sql) or inspect -schema (local DB or -remote)
  mcp             run a read-only Model Context Protocol (MCP) server over stdio (local DB or -remote)
  proxy           transparent HTTP proxy for ollama, llama-server, OpenAI and Anthropic APIs
  line            print one status line (spend, tokens, speed, model, limit %; -fields) for Claude Code, tmux or a prompt
  wait            block until plan-limit windows are at or below -until-limit percent, then exit 0: dashd wait -until-limit 50 && ./job (local DB with -limits-file, or -remote)
  token           issue, list or revoke tokens: token create -role ingest -developer alice
  developer       list developers, share / unshare one's usage, or assign usage that names nobody: developer assign -developer alice
  user            single sign-on users: user add -email alice@example.com -role admin; list, remove, signout
  completion      print a shell completion script: completion bash, zsh or fish

Flags:
`)
	fs.PrintDefaults()
	fmt.Fprintf(out, `
Authentication is off unless -auth-token is set. With a token, API clients send
"Authorization: Bearer <token>" and browsers sign in at /login; /healthz is
always open. A non-loopback -addr without a token is refused unless
-insecure-no-auth is given.
`)
}
