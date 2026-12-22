package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/tonym128/dashd/internal/model"
)

// ---------------------------------------------------------------- tokens

// Token roles, as stored in api_token.role.
const (
	TokenRoleIngest = "ingest"
	TokenRoleRead   = "read"
	TokenRoleAdmin  = "admin"
)

// tokenPrefix marks a token dashd issued, so one is recognisable in a config
// file or a secret scanner's report.
const tokenPrefix = "dashd_"

// Token is an issued token as listed: everything but the secret, which is
// shown once at creation and never stored.
type Token struct {
	ID        string `json:"id"`
	Role      string `json:"role"`
	Developer string `json:"developer,omitempty"`
	Machine   string `json:"machine,omitempty"`
	Label     string `json:"label,omitempty"`
	CreatedAt int64  `json:"created_at"`
	RevokedAt int64  `json:"revoked_at,omitempty"`
}

// HashToken is the stored form of a token.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// ValidTokenRole reports whether role is one a token may be issued with.
func ValidTokenRole(role string) bool {
	return role == TokenRoleIngest || role == TokenRoleRead || role == TokenRoleAdmin
}

// ValidDeveloper reports whether name may be used as a developer: 1-64
// letters, digits and . _ @ - characters, starting with a letter or digit.
func ValidDeveloper(name string) bool {
	if name == "" || len(name) > 64 {
		return false
	}
	for i, r := range name {
		alnum := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'
		if i == 0 && !alnum {
			return false
		}
		if !alnum && r != '.' && r != '_' && r != '@' && r != '-' {
			return false
		}
	}
	return true
}

// CreateToken issues a token and returns its record and the secret. The
// secret is returned only here; the database keeps its hash.
func (s *Store) CreateToken(role, developer, machine, label string) (Token, string, error) {
	if !ValidTokenRole(role) {
		return Token{}, "", fmt.Errorf("role %q: want ingest, read or admin", role)
	}
	if developer != "" && !ValidDeveloper(developer) {
		return Token{}, "", fmt.Errorf("developer %q: use 1-64 letters, digits, '.', '_', '@' or '-'", developer)
	}
	if machine != "" && role != TokenRoleIngest {
		return Token{}, "", errors.New("only an ingest token can be bound to a machine")
	}
	if len(label) > 200 {
		return Token{}, "", errors.New("label is longer than 200 characters")
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return Token{}, "", err
	}
	idb := make([]byte, 6)
	if _, err := rand.Read(idb); err != nil {
		return Token{}, "", err
	}
	tok := Token{ID: "tok_" + hex.EncodeToString(idb), Role: role, Developer: developer,
		Machine: machine, Label: label, CreatedAt: time.Now().Unix()}
	plain := tokenPrefix + hex.EncodeToString(secret)
	err := s.InTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO api_token (id, hash, role, developer, machine, label, created_at)
			VALUES (?,?,?,?,?,?,?)`, tok.ID, HashToken(plain), role, developer, machine, label, tok.CreatedAt); err != nil {
			return err
		}
		if developer != "" {
			_, err := tx.Exec(`INSERT OR IGNORE INTO developer (name, created_at) VALUES (?, ?)`, developer, tok.CreatedAt)
			return err
		}
		return nil
	})
	if err != nil {
		return Token{}, "", fmt.Errorf("create token: %w", err)
	}
	return tok, plain, nil
}

// Tokens lists issued tokens, newest first, revoked ones included.
func (s *Store) Tokens(ctx context.Context) ([]Token, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT id, role, developer, machine, label, created_at, revoked_at
		FROM api_token ORDER BY created_at DESC, id`)
	if err != nil {
		return nil, fmt.Errorf("list tokens: %w", err)
	}
	defer rows.Close()
	var out []Token
	for rows.Next() {
		var t Token
		if err := rows.Scan(&t.ID, &t.Role, &t.Developer, &t.Machine, &t.Label, &t.CreatedAt, &t.RevokedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// RevokeToken withdraws a token by id. It reports false when no live token
// has that id.
func (s *Store) RevokeToken(id string) (bool, error) {
	res, err := s.q.Exec(`UPDATE api_token SET revoked_at = ? WHERE id = ? AND revoked_at = 0`, time.Now().Unix(), id)
	if err != nil {
		return false, fmt.Errorf("revoke token: %w", err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// LookupToken finds the live token whose hash is hash.
func (s *Store) LookupToken(ctx context.Context, hash string) (Token, bool, error) {
	var t Token
	err := s.q.QueryRowContext(ctx, `SELECT id, role, developer, machine, label, created_at, revoked_at
		FROM api_token WHERE hash = ? AND revoked_at = 0`, hash).
		Scan(&t.ID, &t.Role, &t.Developer, &t.Machine, &t.Label, &t.CreatedAt, &t.RevokedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Token{}, false, nil
	}
	if err != nil {
		return Token{}, false, err
	}
	return t, true, nil
}

// TokenHash returns the hash of a live token by id: the key a cookie minted
// from that token is signed with, so revoking the token ends the cookie.
func (s *Store) TokenHash(ctx context.Context, id string) (Token, string, bool, error) {
	var t Token
	var hash string
	err := s.q.QueryRowContext(ctx, `SELECT id, role, developer, machine, label, created_at, hash
		FROM api_token WHERE id = ? AND revoked_at = 0`, id).
		Scan(&t.ID, &t.Role, &t.Developer, &t.Machine, &t.Label, &t.CreatedAt, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		return Token{}, "", false, nil
	}
	if err != nil {
		return Token{}, "", false, err
	}
	return t, hash, true, nil
}

// TokenCounts counts live tokens by role.
func (s *Store) TokenCounts(ctx context.Context) (map[string]int, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT role, COUNT(*) FROM api_token WHERE revoked_at = 0 GROUP BY role`)
	if err != nil {
		return nil, fmt.Errorf("count tokens: %w", err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var role string
		var n int
		if err := rows.Scan(&role, &n); err != nil {
			return nil, err
		}
		out[role] = n
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------- developers

// Developer is one person usage is attributed to.
type Developer struct {
	Name string `json:"name"`
	// Share is true once the developer has opted in to showing their name and
	// figures to the rest of the team.
	Share bool `json:"share"`
}

// Developers lists every known developer by name.
func (s *Store) Developers(ctx context.Context) ([]Developer, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT name, share FROM developer ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("list developers: %w", err)
	}
	defer rows.Close()
	var out []Developer
	for rows.Next() {
		var d Developer
		var share int
		if err := rows.Scan(&d.Name, &share); err != nil {
			return nil, err
		}
		d.Share = share != 0
		out = append(out, d)
	}
	return out, rows.Err()
}

// SetSharing records whether a developer shares their figures, adding the
// developer if they are not yet known.
func (s *Store) SetSharing(name string, share bool) error {
	if !ValidDeveloper(name) {
		return fmt.Errorf("developer %q is not a valid name", name)
	}
	_, err := s.q.Exec(`INSERT INTO developer (name, share, created_at) VALUES (?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET share = excluded.share`, name, boolInt(share), time.Now().Unix())
	if err != nil {
		return fmt.Errorf("set sharing for %s: %w", name, err)
	}
	return nil
}

// EnsureDeveloper adds a developer, private, if they are not yet known.
func (s *Store) EnsureDeveloper(name string) error {
	if !ValidDeveloper(name) {
		return fmt.Errorf("developer %q is not a valid name", name)
	}
	if _, err := s.q.Exec(`INSERT OR IGNORE INTO developer (name, created_at) VALUES (?, ?)`, name, time.Now().Unix()); err != nil {
		return fmt.Errorf("add developer %s: %w", name, err)
	}
	return nil
}

// AssignDeveloper attributes every call and session no developer is named
// on to name. Usage that already names a developer is left alone. It returns
// how many calls and sessions changed.
func (s *Store) AssignDeveloper(name string) (calls, sessions int64, err error) {
	if !ValidDeveloper(name) {
		return 0, 0, fmt.Errorf("developer %q is not a valid name", name)
	}
	const where = ` WHERE developer = ''`
	err = s.InTx(func(tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE call SET developer = ?`+where, name)
		if err != nil {
			return err
		}
		if calls, err = res.RowsAffected(); err != nil {
			return err
		}
		if res, err = tx.Exec(`UPDATE session SET developer = ?`+where, name); err != nil {
			return err
		}
		if sessions, err = res.RowsAffected(); err != nil {
			return err
		}
		if _, err = tx.Exec(`UPDATE commit_log SET developer = ?`+where, name); err != nil {
			return err
		}
		_, err = tx.Exec(`INSERT OR IGNORE INTO developer (name, created_at) VALUES (?, ?)`, name, time.Now().Unix())
		return err
	})
	if err != nil {
		return 0, 0, fmt.Errorf("assign usage to %s: %w", name, err)
	}
	return calls, sessions, nil
}

// ---------------------------------------------------------------- repositories

// SaveProjectRepos records which repository each of a machine's project
// directories checks out.
func (s *Store) SaveProjectRepos(machine string, repos []model.ProjectRepo) error {
	if len(repos) == 0 {
		return nil
	}
	now := time.Now().Unix()
	return s.InTx(func(tx *sql.Tx) error {
		for _, r := range repos {
			if r.Project == "" || r.Repo == "" || len(r.Repo) > 300 || len(r.Project) > 4096 {
				continue
			}
			if _, err := tx.Exec(`INSERT INTO project_repo (machine, project, repo, updated_at) VALUES (?,?,?,?)
				ON CONFLICT(machine, project) DO UPDATE SET repo = excluded.repo, updated_at = excluded.updated_at`,
				machine, r.Project, r.Repo, now); err != nil {
				return err
			}
		}
		return nil
	})
}

// ---------------------------------------------------------------- leaderboards

// DeveloperStat is one developer's usage. Developer is "" for usage nobody is
// attributed to.
type DeveloperStat struct {
	Developer string  `json:"developer"`
	Sessions  int     `json:"sessions"`
	Calls     int     `json:"calls"`
	Tokens    int64   `json:"total_tokens"`
	Cost      float64 `json:"cost_usd"`
	Projects  int     `json:"projects"`
	LastTS    int64   `json:"last_ts"`
}

// DeveloperStats is usage per developer, costliest first.
func (s *Store) DeveloperStats(ctx context.Context, f Filter) ([]DeveloperStat, error) {
	where, args := f.where("", "ts")
	rows, err := s.q.QueryContext(ctx, `
		SELECT developer, COUNT(DISTINCT session_uid), COUNT(*), COALESCE(SUM(total_tokens),0),
		       COALESCE(SUM(cost_usd),0), COUNT(DISTINCT NULLIF(project,'')), COALESCE(MAX(ts),0)
		FROM call`+where+`
		GROUP BY developer ORDER BY SUM(cost_usd) DESC, developer`, args...)
	if err != nil {
		return nil, fmt.Errorf("developer stats: %w", err)
	}
	defer rows.Close()
	var out []DeveloperStat
	for rows.Next() {
		var d DeveloperStat
		if err := rows.Scan(&d.Developer, &d.Sessions, &d.Calls, &d.Tokens, &d.Cost, &d.Projects, &d.LastTS); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// RepoStat is one repository's usage, combined across the machines and
// directories that check it out. Repo is the project directory where no
// repository is known. ByDeveloper is each developer's cost in it.
type RepoStat struct {
	Repo        string             `json:"repo"`
	Known       bool               `json:"from_git"`
	Sessions    int                `json:"sessions"`
	Calls       int                `json:"calls"`
	Tokens      int64              `json:"total_tokens"`
	Cost        float64            `json:"cost_usd"`
	Developers  int                `json:"developers"`
	ByDeveloper map[string]float64 `json:"-"`
}

// RepoStats is usage per repository, costliest first, at most limit rows.
func (s *Store) RepoStats(ctx context.Context, f Filter, limit int) ([]RepoStat, error) {
	where, args := f.where("c", "ts")
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.q.QueryContext(ctx, `
		WITH attributed AS (
			SELECT COALESCE(pr.repo, c.project) AS repo, pr.repo IS NOT NULL AS known,
			       c.session_uid, c.total_tokens, c.cost_usd, c.developer
			FROM call c LEFT JOIN project_repo pr ON pr.machine = c.machine AND pr.project = c.project`+where+`
		), top AS (
			SELECT repo FROM attributed WHERE repo != '' GROUP BY repo ORDER BY SUM(cost_usd) DESC LIMIT ?
		)
		SELECT a.repo, MAX(a.known), a.developer, COUNT(DISTINCT a.session_uid), COUNT(*),
		       COALESCE(SUM(a.total_tokens),0), COALESCE(SUM(a.cost_usd),0)
		FROM attributed a JOIN top USING (repo)
		GROUP BY a.repo, a.developer`, append(args, limit)...)
	if err != nil {
		return nil, fmt.Errorf("repo stats: %w", err)
	}
	defer rows.Close()
	byRepo := map[string]*RepoStat{}
	var order []string
	for rows.Next() {
		var repo, dev string
		var known, sessions, calls int
		var tokens int64
		var cost float64
		if err := rows.Scan(&repo, &known, &dev, &sessions, &calls, &tokens, &cost); err != nil {
			return nil, err
		}
		r, ok := byRepo[repo]
		if !ok {
			r = &RepoStat{Repo: repo, ByDeveloper: map[string]float64{}}
			byRepo[repo] = r
			order = append(order, repo)
		}
		r.Known = r.Known || known != 0
		// A session belongs to one developer, so per-developer session counts
		// add up to the repository's.
		r.Sessions += sessions
		r.Calls += calls
		r.Tokens += tokens
		r.Cost += cost
		r.ByDeveloper[dev] += cost
		if dev != "" {
			r.Developers++
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]RepoStat, 0, len(order))
	for _, k := range order {
		out = append(out, *byRepo[k])
	}
	sortRepoStats(out)
	return out, nil
}

func sortRepoStats(rs []RepoStat) {
	sort.SliceStable(rs, func(i, j int) bool {
		if rs[i].Cost != rs[j].Cost {
			return rs[i].Cost > rs[j].Cost
		}
		return rs[i].Repo < rs[j].Repo
	})
}
