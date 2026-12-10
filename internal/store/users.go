package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"
)

// Single sign-on users and their browser sessions.

// User roles: what a person signed in with single sign-on may do.
const (
	UserRoleRead  = "read"
	UserRoleAdmin = "admin"
)

// User is someone who may sign in with OpenID Connect.
type User struct {
	Email     string `json:"email"`
	Subject   string `json:"-"`
	Name      string `json:"name"`
	Role      string `json:"role"`
	Developer string `json:"developer"`
	Disabled  bool   `json:"disabled"`
	CreatedAt int64  `json:"created_at"`
	LastLogin int64  `json:"last_login"`
	// Sessions is how many browsers are signed in, for Users.
	Sessions int `json:"sessions"`
}

// NormalizeEmail lowercases and checks an email address. It returns "" for
// anything that is not a bare address.
func NormalizeEmail(email string) string {
	email = strings.ToLower(strings.TrimSpace(email))
	if len(email) > 254 || !strings.Contains(email, "@") {
		return ""
	}
	a, err := mail.ParseAddress(email)
	if err != nil || a.Address != email || a.Name != "" {
		return ""
	}
	return email
}

// DeveloperForEmail is the developer a new single sign-on user is linked to:
// their address, which is unique, or "" when it is not a valid developer
// name. An admin can link them to another developer.
func DeveloperForEmail(email string) string {
	if ValidDeveloper(email) {
		return email
	}
	return ""
}

func validUser(u User) error {
	if NormalizeEmail(u.Email) == "" {
		return fmt.Errorf("invalid email address %q", u.Email)
	}
	if u.Role != UserRoleRead && u.Role != UserRoleAdmin {
		return fmt.Errorf("invalid role %q: want read or admin", u.Role)
	}
	if u.Developer != "" && !ValidDeveloper(u.Developer) {
		return fmt.Errorf("invalid developer name %q", u.Developer)
	}
	if len(u.Name) > 200 {
		return fmt.Errorf("name too long")
	}
	return nil
}

// Users lists everyone who may sign in, with their live session counts.
func (s *Store) Users(ctx context.Context) ([]User, error) {
	rows, err := s.q.QueryContext(ctx, `
		SELECT u.email, u.subject, u.name, u.role, u.developer, u.disabled, u.created_at, u.last_login,
		       (SELECT COUNT(*) FROM web_session w WHERE w.email = u.email AND w.expires_at > ?)
		FROM sso_user u ORDER BY u.email`, time.Now().Unix())
	if err != nil {
		return nil, fmt.Errorf("users: %w", err)
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.Email, &u.Subject, &u.Name, &u.Role, &u.Developer, &u.Disabled, &u.CreatedAt, &u.LastLogin, &u.Sessions); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// User finds one user by email.
func (s *Store) User(ctx context.Context, email string) (User, bool, error) {
	var u User
	err := s.q.QueryRowContext(ctx, `SELECT email, subject, name, role, developer, disabled, created_at, last_login
		FROM sso_user WHERE email = ?`, NormalizeEmail(email)).
		Scan(&u.Email, &u.Subject, &u.Name, &u.Role, &u.Developer, &u.Disabled, &u.CreatedAt, &u.LastLogin)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, false, nil
	}
	if err != nil {
		return User{}, false, fmt.Errorf("user: %w", err)
	}
	return u, true, nil
}

// SaveUser adds a user or changes one's role, developer and whether they
// are disabled. Disabling a user signs out their browsers.
func (s *Store) SaveUser(u User) error {
	u.Email = NormalizeEmail(u.Email)
	if err := validUser(u); err != nil {
		return err
	}
	return s.InTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO sso_user (email, name, role, developer, disabled, created_at)
			VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(email) DO UPDATE SET role = excluded.role, developer = excluded.developer,
				disabled = excluded.disabled, name = CASE WHEN excluded.name != '' THEN excluded.name ELSE name END`,
			u.Email, u.Name, u.Role, u.Developer, u.Disabled, time.Now().Unix()); err != nil {
			return fmt.Errorf("save user: %w", err)
		}
		if u.Developer != "" {
			if _, err := tx.Exec(`INSERT OR IGNORE INTO developer (name, created_at) VALUES (?, ?)`, u.Developer, time.Now().Unix()); err != nil {
				return err
			}
		}
		if u.Disabled {
			if _, err := tx.Exec(`DELETE FROM web_session WHERE email = ?`, u.Email); err != nil {
				return err
			}
		}
		return nil
	})
}

// DeleteUser removes a user and signs out their browsers. It reports false
// when there was no such user.
func (s *Store) DeleteUser(email string) (bool, error) {
	email = NormalizeEmail(email)
	var n int64
	err := s.InTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM web_session WHERE email = ?`, email); err != nil {
			return err
		}
		res, err := tx.Exec(`DELETE FROM sso_user WHERE email = ?`, email)
		if err != nil {
			return err
		}
		n, _ = res.RowsAffected()
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("delete user: %w", err)
	}
	return n > 0, nil
}

// RecordLogin notes a sign-in: the provider's subject (on the first), the
// display name and the time.
func (s *Store) RecordLogin(email, subject, name string) error {
	if len(name) > 200 {
		name = name[:200]
	}
	_, err := s.q.Exec(`UPDATE sso_user SET subject = CASE WHEN subject = '' THEN ? ELSE subject END,
		name = CASE WHEN ? != '' THEN ? ELSE name END, last_login = ? WHERE email = ?`,
		subject, name, name, time.Now().Unix(), NormalizeEmail(email))
	if err != nil {
		return fmt.Errorf("record login: %w", err)
	}
	return nil
}

// ResetSubject forgets the provider account recorded for a user, so the
// next account to sign in with that email is accepted: for a person whose
// account the provider recreated.
func (s *Store) ResetSubject(email string) error {
	_, err := s.q.Exec(`UPDATE sso_user SET subject = '' WHERE email = ?`, NormalizeEmail(email))
	return err
}

// AdminUsers counts the enabled single sign-on admins.
func (s *Store) AdminUsers(ctx context.Context) (int, error) {
	var n int
	err := s.q.QueryRowContext(ctx, `SELECT COUNT(*) FROM sso_user WHERE role = ? AND disabled = 0`, UserRoleAdmin).Scan(&n)
	return n, err
}

// sessionPrefix marks a session secret, so it is never mistaken for a token.
const sessionPrefix = "dashds_"

// CreateSession signs a user's browser in for ttl and returns the secret
// for its cookie. Expired sessions are cleared on the way.
func (s *Store) CreateSession(email string, ttl time.Duration) (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	secret := sessionPrefix + base64.RawURLEncoding.EncodeToString(b[:])
	now := time.Now()
	err := s.InTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM web_session WHERE expires_at <= ?`, now.Unix()); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO web_session (hash, email, created_at, expires_at) VALUES (?, ?, ?, ?)`,
			HashToken(secret), NormalizeEmail(email), now.Unix(), now.Add(ttl).Unix())
		return err
	})
	if err != nil {
		return "", fmt.Errorf("create session: %w", err)
	}
	return secret, nil
}

// LookupSession returns the user a live session secret belongs to. A
// disabled or deleted user has no live sessions.
func (s *Store) LookupSession(ctx context.Context, secret string) (User, bool, error) {
	if !strings.HasPrefix(secret, sessionPrefix) || len(secret) > 100 {
		return User{}, false, nil
	}
	var u User
	err := s.q.QueryRowContext(ctx, `SELECT u.email, u.name, u.role, u.developer
		FROM web_session w JOIN sso_user u ON u.email = w.email
		WHERE w.hash = ? AND w.expires_at > ? AND u.disabled = 0`, HashToken(secret), time.Now().Unix()).
		Scan(&u.Email, &u.Name, &u.Role, &u.Developer)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, false, nil
	}
	if err != nil {
		return User{}, false, fmt.Errorf("lookup session: %w", err)
	}
	return u, true, nil
}

// EndSession signs one browser out.
func (s *Store) EndSession(secret string) error {
	_, err := s.q.Exec(`DELETE FROM web_session WHERE hash = ?`, HashToken(secret))
	return err
}

// EndSessions signs every browser of a user out and reports how many.
func (s *Store) EndSessions(email string) (int, error) {
	res, err := s.q.Exec(`DELETE FROM web_session WHERE email = ?`, NormalizeEmail(email))
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// SchemaVersion is the database's schema version, for the admin view.
func (s *Store) SchemaVersion() (int, error) { return s.schemaVersion() }
