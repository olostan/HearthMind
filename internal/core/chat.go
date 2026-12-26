package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode"
)

// Chat history is session context for its owner. Answers are kept as they were
// given, are never reused as facts, and are dropped whenever something is
// erased, forgotten or restricted.
type ChatTurn struct {
	At       string `json:"at"`
	Question string `json:"question"`
	Answer   Answer `json:"answer"`
}

type ChatSession struct {
	ID        string `json:"id"`
	CreatedAt string `json:"created_at"`
	Title     string `json:"title"`
}

// Record keeps one exchange for its owner.
func (c *Core) Record(ctx context.Context, question string, a Answer) error {
	c.Remember(a)
	return c.tx(ctx, func(t *sql.Tx) error {
		return exec(ctx, t, "INSERT INTO chat_messages(session_id,at,question,answer) VALUES(?,?,?,?)", a.SessionID, c.now(), question, js(a))
	})
}

func purgeChat(ctx context.Context, x q) error {
	return exec(ctx, x, "DELETE FROM chat_messages")
}

// ChatSessions lists the caller's own conversations.
func (c *Core) ChatSessions(ctx context.Context, userID string) ([]ChatSession, error) {
	out := []ChatSession{}
	err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var s ChatSession
		var at int64
		if err := r.Scan(&s.ID, &at, &s.Title); err != nil {
			return err
		}
		s.CreatedAt = c.At(at)
		out = append(out, s)
		return nil
	}, `SELECT s.id,s.created_at,m.question FROM chat_sessions s JOIN chat_messages m ON m.id=
			(SELECT min(id) FROM chat_messages WHERE session_id=s.id)
		WHERE s.user_id=? ORDER BY s.created_at DESC LIMIT 50`, userID)
	return out, err
}

func (c *Core) ownSession(ctx context.Context, x q, userID, sessionID string) error {
	var one int
	err := x.QueryRowContext(ctx, "SELECT 1 FROM chat_sessions WHERE id=? AND user_id=?", sessionID, userID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// ChatTurns returns one of the caller's conversations.
func (c *Core) ChatTurns(ctx context.Context, userID, sessionID string) ([]ChatTurn, error) {
	out := []ChatTurn{}
	if err := c.ownSession(ctx, c.DB.Read, userID, sessionID); err != nil {
		return nil, err
	}
	err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var t ChatTurn
		var at int64
		var raw string
		if err := r.Scan(&at, &t.Question, &raw); err != nil {
			return err
		}
		t.At = c.At(at)
		if err := json.Unmarshal([]byte(raw), &t.Answer); err != nil {
			return err
		}
		out = append(out, t)
		return nil
	}, "SELECT at,question,answer FROM chat_messages WHERE session_id=? ORDER BY id LIMIT 200", sessionID)
	return out, err
}

func (c *Core) DeleteChat(ctx context.Context, userID, sessionID string) error {
	return c.tx(ctx, func(t *sql.Tx) error {
		if err := c.ownSession(ctx, t, userID, sessionID); err != nil {
			return err
		}
		return exec(ctx, t, "DELETE FROM chat_sessions WHERE id=?", sessionID)
	})
}

// CloudStatus describes the optional external question router.
type CloudStatus struct {
	Configured bool   `json:"configured"`
	Enabled    bool   `json:"enabled"`
	Provider   string `json:"provider"`
	Model      string `json:"model"`
}

type CloudDispatch struct {
	At    string `json:"at"`
	Model string `json:"model"`
	Sent  string `json:"sent"`
}

// CloudStatus reports the router; it is on only if the operator configured it
// and an administrator switched it on.
func (c *Core) CloudStatus(ctx context.Context) (CloudStatus, error) {
	s := CloudStatus{Configured: c.Cloud != nil}
	if c.Cloud == nil {
		return s, nil
	}
	if u, err := url.Parse(c.Cloud.URL); err == nil {
		s.Provider = u.Host
	}
	s.Model = c.Cloud.Model
	v, err := c.setting(ctx, c.DB.Read, "cloud_routing", "off")
	s.Enabled = v == "on"
	return s, err
}

func (c *Core) SetCloudRouting(ctx context.Context, actor string, on bool) error {
	if on && c.Cloud == nil {
		return invalid("no cloud provider is configured")
	}
	return c.tx(ctx, func(t *sql.Tx) error {
		v := map[bool]string{true: "on", false: "off"}[on]
		if err := setSetting(ctx, t, "cloud_routing", v); err != nil {
			return err
		}
		return c.audit(ctx, t, actor, "cloud.routing", map[string]any{"state": v})
	})
}

// CloudDispatches shows exactly what was sent out.
func (c *Core) CloudDispatches(ctx context.Context) ([]CloudDispatch, error) {
	out := []CloudDispatch{}
	err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var d CloudDispatch
		var at int64
		if err := r.Scan(&at, &d.Model, &d.Sent); err != nil {
			return err
		}
		d.At = c.At(at)
		out = append(out, d)
		return nil
	}, "SELECT at,model,sent FROM cloud_dispatches ORDER BY id DESC LIMIT 100")
	return out, err
}

var sensitiveRe = regexp.MustCompile(`@|\d[\d\s().+-]{6,}\d|https?://`)

// minimiseQuestion replaces household names with placeholders. It returns false
// when the question should not leave the house at all.
func (c *Core) minimiseQuestion(ctx context.Context, question string) (string, bool, error) {
	if len([]rune(question)) > 300 || sensitiveRe.MatchString(question) {
		return "", false, nil
	}
	var names []string
	entities, err := c.Entities(ctx)
	if err != nil {
		return "", false, err
	}
	for _, e := range entities {
		names = append(names, append([]string{e.Name}, e.Aliases...)...)
	}
	cams, err := c.Cameras(ctx)
	if err != nil {
		return "", false, err
	}
	for _, cam := range cams {
		names = append(names, cam.Name, cam.Location)
	}
	// Word by word, with the same inflection tolerance used to recognise names,
	// so a declined form does not slip through.
	var out strings.Builder
	alias := map[string]string{}
	word := []rune{}
	flush := func() {
		if len(word) == 0 {
			return
		}
		w := string(word)
		lower := []string{strings.ToLower(w)}
		for _, n := range names {
			if n != "" && nameMatches(lower, n) {
				if alias[n] == "" {
					alias[n] = fmt.Sprintf("NAME%d", len(alias)+1)
				}
				w = alias[n]
				break
			}
		}
		out.WriteString(w)
		word = word[:0]
	}
	for _, r := range question {
		if unicode.IsLetter(r) || r == '\'' || r == '’' {
			word = append(word, r)
			continue
		}
		flush()
		out.WriteRune(r)
	}
	flush()
	return out.String(), true, nil
}

// cloudRoute asks the external provider to pick a tool. Only the minimised
// question and the fixed instructions are sent.
func (c *Core) cloudRoute(ctx context.Context, question string) (route, bool, error) {
	var m route
	text, safe, err := c.minimiseQuestion(ctx, question)
	if err != nil || !safe {
		return m, false, err
	}
	// Recorded before sending: what left the house is always visible.
	if err := c.tx(ctx, func(t *sql.Tx) error {
		if err := exec(ctx, t, "INSERT INTO cloud_dispatches(at,model,sent) VALUES(?,?,?)", c.now(), c.Cloud.Model, text); err != nil {
			return err
		}
		return c.audit(ctx, t, "system", "cloud.dispatch", map[string]any{"model": c.Cloud.Model, "fields": []string{"question"}})
	}); err != nil {
		return m, false, err
	}
	if err := c.Cloud.JSON(ctx, routerPrompt, text, routerSchema, &m); err != nil {
		return m, false, err
	}
	return m, true, nil
}
