package core

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"
)

// ErrAuth is a failed or missing authentication.
var ErrAuth = errors.New("authentication failed")

type User struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Role string `json:"role"`
}

const sessionTTL = 30 * 24 * time.Hour

// Argon2id with the RFC 9106 low-memory parameters.
func hashPassword(pw string) string {
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	h := argon2.IDKey([]byte(pw), salt, 3, 64*1024, 4, 32)
	return "argon2id$" + base64.RawStdEncoding.EncodeToString(salt) + "$" + base64.RawStdEncoding.EncodeToString(h)
}

// hashSlots bounds the memory unauthenticated callers can make the service use:
// each verification takes 64 MiB.
var hashSlots = make(chan struct{}, 2)

func checkPassword(stored, pw string) bool {
	hashSlots <- struct{}{}
	defer func() { <-hashSlots }()
	p := strings.Split(stored, "$")
	if len(p) != 3 {
		return false
	}
	salt, e1 := base64.RawStdEncoding.DecodeString(p[1])
	want, e2 := base64.RawStdEncoding.DecodeString(p[2])
	if e1 != nil || e2 != nil {
		return false
	}
	return subtle.ConstantTimeCompare(argon2.IDKey([]byte(pw), salt, 3, 64*1024, 4, 32), want) == 1
}

var dummyHash = hashPassword("not a real password")

// CreateUser adds an adult or admin account, or resets its password.
func (c *Core) CreateUser(ctx context.Context, name, role, password string) error {
	name = strings.TrimSpace(name)
	if name == "" || (role != "admin" && role != "adult") {
		return invalid("name and role admin|adult are required")
	}
	if len(password) < 10 {
		return invalid("password must be at least 10 characters")
	}
	h := hashPassword(password)
	return c.tx(ctx, func(t *sql.Tx) error {
		if err := exec(ctx, t, `INSERT INTO users(id,name,role,pass_hash,created_at) VALUES(?,?,?,?,?)
			ON CONFLICT(name) DO UPDATE SET role=excluded.role, pass_hash=excluded.pass_hash`, NewID(), name, role, h, c.now()); err != nil {
			return err
		}
		if err := exec(ctx, t, "DELETE FROM sessions WHERE user_id=(SELECT id FROM users WHERE name=?)", name); err != nil {
			return err
		}
		return c.audit(ctx, t, "operator", "user.set", map[string]any{"role": role})
	})
}

// Login verifies a password and opens a session.
func (c *Core) Login(ctx context.Context, name, password string) (token, csrf string, u User, err error) {
	var hash string
	err = c.DB.Read.QueryRowContext(ctx, "SELECT id,name,role,pass_hash FROM users WHERE name=?", name).Scan(&u.ID, &u.Name, &u.Role, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		checkPassword(dummyHash, password) // same cost whether or not the name exists
		return "", "", User{}, ErrAuth
	} else if err != nil {
		return "", "", User{}, err
	}
	if !checkPassword(hash, password) {
		return "", "", User{}, ErrAuth
	}
	token, csrf = randomToken(), randomToken()
	err = c.tx(ctx, func(t *sql.Tx) error {
		if err := exec(ctx, t, "DELETE FROM sessions WHERE expires_at<?", c.now()); err != nil {
			return err
		}
		if err := exec(ctx, t, "INSERT INTO sessions(token_hash,user_id,csrf,expires_at) VALUES(?,?,?,?)",
			hashToken(token), u.ID, csrf, c.now()+sessionTTL.Milliseconds()); err != nil {
			return err
		}
		return c.audit(ctx, t, u.ID, "auth.login", nil)
	})
	return token, csrf, u, err
}

// ChangePassword sets a new password for someone who knows the current one, and
// signs out their other sessions.
func (c *Core) ChangePassword(ctx context.Context, userID, session, current, next string) error {
	if len(next) < 10 {
		return invalid("password must be at least 10 characters")
	}
	var hash string
	if err := c.DB.Read.QueryRowContext(ctx, "SELECT pass_hash FROM users WHERE id=?", userID).Scan(&hash); err != nil {
		return err
	}
	// Not ErrAuth: the session is fine, so the app must not sign the person out.
	if !checkPassword(hash, current) {
		return fmt.Errorf("%w: the current password is wrong", ErrForbidden)
	}
	h := hashPassword(next)
	return c.tx(ctx, func(t *sql.Tx) error {
		if err := exec(ctx, t, "UPDATE users SET pass_hash=? WHERE id=?", h, userID); err != nil {
			return err
		}
		if err := exec(ctx, t, "DELETE FROM sessions WHERE user_id=? AND token_hash<>?", userID, hashToken(session)); err != nil {
			return err
		}
		return c.audit(ctx, t, userID, "user.password", nil)
	})
}

// SessionUser resolves a session token.
func (c *Core) SessionUser(ctx context.Context, token string) (User, string, error) {
	var u User
	var csrf string
	err := c.DB.Read.QueryRowContext(ctx, `SELECT u.id,u.name,u.role,s.csrf FROM sessions s JOIN users u ON u.id=s.user_id
		WHERE s.token_hash=? AND s.expires_at>?`, hashToken(token), c.now()).Scan(&u.ID, &u.Name, &u.Role, &csrf)
	if errors.Is(err, sql.ErrNoRows) {
		return u, "", ErrAuth
	}
	return u, csrf, err
}

// Logout ends one session.
func (c *Core) Logout(ctx context.Context, token string) error {
	return c.tx(ctx, func(t *sql.Tx) error {
		return exec(ctx, t, "DELETE FROM sessions WHERE token_hash=?", hashToken(token))
	})
}

// CreateWorker registers a worker and returns its token once. Calling it again
// for the same name rotates the token.
func (c *Core) CreateWorker(ctx context.Context, name string) (string, error) {
	if !slugRe.MatchString(name) || name == "hearthd" {
		return "", invalid("worker name must be a short slug other than hearthd")
	}
	token := randomToken()
	return token, c.tx(ctx, func(t *sql.Tx) error {
		return exec(ctx, t, `INSERT INTO workers(id,name,token_hash) VALUES(?,?,?)
			ON CONFLICT(name) DO UPDATE SET token_hash=excluded.token_hash, revoked=0`, NewID(), name, hashToken(token))
	})
}

// RevokeWorker disables a worker token.
func (c *Core) RevokeWorker(ctx context.Context, name string) error {
	return c.tx(ctx, func(t *sql.Tx) error {
		r, err := t.ExecContext(ctx, "UPDATE workers SET revoked=1 WHERE name=?", name)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return fmt.Errorf("%w: worker %q", ErrNotFound, name)
		}
		return nil
	})
}

// WorkerName authenticates a worker token.
func (c *Core) WorkerName(ctx context.Context, token string) (string, error) {
	var name string
	err := c.DB.Read.QueryRowContext(ctx, "SELECT name FROM workers WHERE token_hash=? AND revoked=0", hashToken(token)).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrAuth
	}
	if err == nil {
		// At most one write a minute; a missed one only makes the worker look older.
		_, werr := c.DB.Write.ExecContext(ctx, "UPDATE workers SET last_seen_at=? WHERE name=? AND COALESCE(last_seen_at,0)<?",
			c.now(), name, c.now()-60_000)
		err = werr
	}
	return name, err
}
