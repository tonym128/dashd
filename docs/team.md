# Teams and single sign-on

## Team features

Several people can push to one server. Each person's usage is attributed to them, projects are combined across checkouts by git remote, and each developer decides whether the team sees their figures.

- **Issue a token per developer** on the server, instead of hand-editing token files. Each token is shown once; dashd stores only its SHA-256 hash.

  ```bash
  docker exec dashd-server dashd token create -role ingest -developer alice   # for alice's push agent
  docker exec dashd-server dashd token create -role read -developer alice     # alice's dashboard sign-in
  docker exec dashd-server dashd token create -role admin -label ops          # sees everyone
  docker exec dashd-server dashd token list
  docker exec dashd-server dashd token revoke -id tok_…
  ```

  Roles are `ingest` (push only; `-machine` also binds it to one machine), `read` (dashboard and read APIs) and `admin`. Issuing a `read` or `admin` token turns on sign-in for the dashboard; an `ingest` token alone only protects pushing. A server with no tokens of any kind stays open, as before.
- **Attribution:** an ingest token issued to a developer decides the developer of everything it pushes, whatever the payload says, so no one can report as someone else. With a shared `-ingest-token`, the push agent's `-developer alice` names the developer instead.
- **The server's own user:** start the server with `-default-developer admin` (or `DASHD_DEFAULT_DEVELOPER=admin`) and usage that names nobody, from the shared `-ingest-token` without `-developer` or the server's own scans, is `admin`'s. Signing in with the server's own `-auth-token`, `-read-token` or `-admin-token` is signing in as `admin`, so you appear on the Team view and the leaderboard as yourself. Issued tokens and single sign-on users are unaffected. Usage pushed before then names nobody: `dashd developer assign -developer admin` gives it to `admin` (back up first; it can't be undone).
- **Projects by repository:** push agents send each project's `origin` remote (host and path only; credentials are stripped). The Team view combines checkouts of the same repository on different machines and paths.
- **Privacy:** each developer's usage is **private by default**. It counts toward every total, project and repository figure, but their name and per-person figures appear only to them and to admins. On the Team view, private developers are one unnamed "Private (N developers)" row. A developer opts in with the toggle on the Team view (`POST /api/me/sharing`), or an admin runs `dashd developer share -developer alice` (`unshare` reverses it; `developer list` shows who shares).
  - Filtering by a private developer (`?developer=carol`) is refused with 403 for other viewers.
  - Raw SQL (`/api/query`, `/api/schema`, and the MCP `query_sql` and `get_schema` tools) reaches every row, so it needs an admin token while anyone is private.
- **Leaderboards:** the Team view, `GET /api/team` and the MCP `get_team` tool list developers and repositories by cost. The [Leaderboard](dashboard.md#leaderboard) view ranks developers by tokens, calls or speed too, with movement since the previous period.
- **Budgets:** `"scope": "developer"` limits one person's spend. A proxy started with `-developer` attributes its calls.

## Admin view & single sign-on

Admins get an **Admin** tab on the dashboard. On a server with no tokens, it is offered only to browsers on the same machine. From it you can:

- **Tokens:** issue ingest, read and admin tokens (shown once), and revoke them. This is the same as `dashd token`.
- **Single sign-on users:** add people, change their role (`read` or `admin`) and developer, disable them, sign them out of every browser, or remove them.
- **Developers:** share a developer's usage with the team, or make it private again.
- **Server:** version, schema, database size and how sign-in is configured, next to the existing maintenance tools.

dashd refuses any change that would leave no way to sign in as an admin. That covers revoking the last admin token, demoting or disabling the last admin user, and issuing a first `read` token (which turns sign-in on) while no admin credential exists.

### Single sign-on (OpenID Connect)

Any OpenID Connect provider works, for example Google, Microsoft Entra ID, Okta, Authentik, Keycloak or Tailscale's `tsidp`. Register a web application with the redirect URI `https://<your dashd>/auth/sso/callback`, then:

```bash
dashd serve -oidc-issuer https://accounts.google.com -oidc-client-id <id> \
  -oidc-client-secret-file /run/secrets/oidc -public-url https://dashd.example.com \
  -oidc-admins you@example.com -oidc-allowed-domains example.com -oidc-name Google
```

- **Who can sign in:**
  - Users added in the Admin view or with `dashd user add -email alice@example.com [-role admin] [-developer alice]`.
  - `-oidc-admins`, who are always admins. This is how the first admin gets in.
  - With `-oidc-allowed-domains`, anyone with a verified email at those domains, as a read-only user.
  - Everyone else is refused with a message asking them to contact an admin. An email address the provider has not verified is always refused.
- **Developer:** a new user is linked to the developer named by their email address, so their own private usage is visible to them. Set `-developer` (or edit it in the Admin view) to link them to the developer their ingest token pushes as.
- **Accounts:** a user is tied to the first provider account that signs in with their email. If the provider recreates the account, use Reset in the Admin view.
- **Sessions:** last `-oidc-session-ttl` (default 7 days). Only a hash is stored in the database, so signing a user out or disabling them takes effect at once.
- **Other credentials:** tokens keep working alongside single sign-on, for push agents, scripts and the MCP server.
- **Provider requirements:** the provider must use https. The ID token is checked against the provider's published keys (RS, PS, ES and EdDSA algorithms), along with its issuer, audience, expiry and nonce. The sign-in uses the authorization code flow with PKCE.
- **`-public-url`:** sets the redirect URI. Without it, the URI is derived from the request's host, and from `X-Forwarded-Proto` with `-trust-proxy`.
