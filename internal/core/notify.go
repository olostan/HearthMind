package core

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"slices"
	"time"

	"github.com/olostan/HearthMind/internal/push"
)

// Notification preferences apply to insights and the digest. Critical
// operational alerts are never muted or held back.
type Preferences struct {
	QuietFrom  string   `json:"quiet_from"`
	QuietTo    string   `json:"quiet_to"`
	Muted      []string `json:"muted"`
	DigestTime string   `json:"digest_time"`
}

// InsightKinds are the insight types a person can mute.
var InsightKinds = []string{"restock", "routine_missing", "unused_supply"}

var clockRe = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)

const (
	insightGap    = 30 * time.Minute
	insightPerDay = 4
)

func (c *Core) Preferences(ctx context.Context, userID string) (Preferences, error) {
	p := Preferences{QuietFrom: "22:00", QuietTo: "08:00", Muted: []string{}}
	var muted string
	err := c.DB.Read.QueryRowContext(ctx, "SELECT quiet_from,quiet_to,muted,digest_time FROM notification_prefs WHERE user_id=?", userID).
		Scan(&p.QuietFrom, &p.QuietTo, &muted, &p.DigestTime)
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil
	} else if err != nil {
		return p, err
	}
	return p, unjs(muted, &p.Muted)
}

func (c *Core) SetPreferences(ctx context.Context, userID string, p Preferences) error {
	for _, t := range []string{p.QuietFrom, p.QuietTo} {
		if !clockRe.MatchString(t) {
			return invalid("times must be HH:MM")
		}
	}
	if p.DigestTime != "" && !clockRe.MatchString(p.DigestTime) {
		return invalid("digest_time must be HH:MM or empty")
	}
	for _, k := range p.Muted {
		if !slices.Contains(InsightKinds, k) {
			return invalid("unknown notification kind %q", k)
		}
	}
	if p.Muted == nil {
		p.Muted = []string{}
	}
	return c.tx(ctx, func(t *sql.Tx) error {
		return exec(ctx, t, `INSERT INTO notification_prefs(user_id,quiet_from,quiet_to,muted,digest_time) VALUES(?,?,?,?,?)
			ON CONFLICT(user_id) DO UPDATE SET quiet_from=excluded.quiet_from, quiet_to=excluded.quiet_to, muted=excluded.muted, digest_time=excluded.digest_time`,
			userID, p.QuietFrom, p.QuietTo, js(p.Muted), p.DigestTime)
	})
}

// PushKey is the public application server key, or "" when push is disabled.
func (c *Core) PushKey() string {
	if c.Push == nil {
		return ""
	}
	return c.Push.PublicKey()
}

// Subscribe registers one browser for wake-ups.
func (c *Core) Subscribe(ctx context.Context, userID, endpoint string) error {
	if c.Push == nil {
		return invalid("push notifications are not enabled on this server")
	}
	if !c.Push.Allowed(endpoint) {
		return invalid("unsupported push service")
	}
	return c.tx(ctx, func(t *sql.Tx) error {
		// The same browser signing in as someone else moves to them.
		return exec(ctx, t, `INSERT INTO push_subscriptions(id,user_id,endpoint,created_at) VALUES(?,?,?,?)
			ON CONFLICT(endpoint) DO UPDATE SET user_id=excluded.user_id`, NewID(), userID, endpoint, c.now())
	})
}

func (c *Core) Unsubscribe(ctx context.Context, userID, endpoint string) error {
	return c.tx(ctx, func(t *sql.Tx) error {
		return exec(ctx, t, "DELETE FROM push_subscriptions WHERE user_id=? AND endpoint=?", userID, endpoint)
	})
}

// minutesOfDay parses a validated HH:MM value.
func minutesOfDay(s string) int {
	return int(s[0]-'0')*600 + int(s[1]-'0')*60 + int(s[3]-'0')*10 + int(s[4]-'0')
}

func (p Preferences) quiet(now time.Time) bool {
	from, to, m := minutesOfDay(p.QuietFrom), minutesOfDay(p.QuietTo), now.Hour()*60+now.Minute()
	if from <= to {
		return m >= from && m < to
	}
	return m >= from || m < to
}

type outgoing struct {
	ids       []string
	endpoints []string
	urgent    bool
}

// Notify records what each person should hear about and wakes their browsers.
func (c *Core) Notify(ctx context.Context) error {
	h, err := c.health(ctx)
	if err != nil {
		return err
	}
	type account struct{ id, role string }
	var users []account
	if err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var a account
		err := r.Scan(&a.id, &a.role)
		users = append(users, a)
		return err
	}, "SELECT id,role FROM users ORDER BY id"); err != nil {
		return err
	}
	prefs := map[string]Preferences{}
	for _, u := range users {
		if prefs[u.id], err = c.Preferences(ctx, u.id); err != nil {
			return err
		}
	}
	now := c.Now().In(c.Loc)
	today := now.Format(time.DateOnly)
	var send []outgoing
	err = c.tx(ctx, func(t *sql.Tx) error {
		add := func(user, class, kind, ref, dedup string) error {
			return exec(ctx, t, `INSERT INTO notifications(id,user_id,class,kind,ref,dedup_key,created_at) VALUES(?,?,?,?,?,?,?)
				ON CONFLICT(user_id,dedup_key) DO NOTHING`, NewID(), user, class, kind, ref, dedup, c.now())
		}
		for _, u := range users {
			p := prefs[u.id]
			if err := exec(ctx, t, `INSERT INTO notifications(id,user_id,class,kind,ref,dedup_key,created_at)
				SELECT lower(hex(randomblob(16))),?,'insight',kind,id,'insight:'||id,? FROM insights
				WHERE status='candidate' AND created_at>? AND kind NOT IN (SELECT value FROM json_each(?))
				ON CONFLICT(user_id,dedup_key) DO NOTHING`, u.id, c.now(), c.now()-86_400_000, js(p.Muted)); err != nil {
				return err
			}
			if u.role == "admin" {
				for _, a := range h.alerts {
					if a.Severity == "info" {
						continue
					}
					if err := add(u.id, "alert", a.Code, a.Severity, "alert:"+a.Code+":"+today); err != nil {
						return err
					}
				}
			}
			if p.DigestTime != "" {
				since := now.Hour()*60 + now.Minute() - minutesOfDay(p.DigestTime)
				if since >= 0 && since < 6*60 {
					if err := add(u.id, "digest", "digest", today, "digest:"+today); err != nil {
						return err
					}
				}
			}
		}
		// Old or withdrawn subjects are no longer worth a wake-up.
		if err := exec(ctx, t, `UPDATE notifications SET status='suppressed' WHERE status='pending' AND (created_at<?
			OR (class='insight' AND ref NOT IN (SELECT id FROM insights WHERE status='candidate')))`, c.now()-86_400_000); err != nil {
			return err
		}
		if err := exec(ctx, t, "DELETE FROM notifications WHERE created_at<?", c.now()-30*86_400_000); err != nil {
			return err
		}
		for _, u := range users {
			p := prefs[u.id]
			var lastInsight sql.NullInt64
			var sentToday int
			dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, c.Loc).UnixMilli()
			if err := t.QueryRowContext(ctx, `SELECT max(sent_at), count(DISTINCT sent_at) FROM notifications
				WHERE user_id=? AND class='insight' AND status='sent' AND sent_at>=?`, u.id, dayStart).Scan(&lastInsight, &sentToday); err != nil {
				return err
			}
			insightsOK := sentToday < insightPerDay && (!lastInsight.Valid || c.now()-lastInsight.Int64 >= insightGap.Milliseconds())
			var o outgoing
			if err := each(ctx, t, func(r *sql.Rows) error {
				var id, class, ref string
				if err := r.Scan(&id, &class, &ref); err != nil {
					return err
				}
				critical := class == "alert" && ref == "critical"
				if !critical && (p.quiet(now) || (class == "insight" && !insightsOK)) {
					return nil // stays pending
				}
				o.ids = append(o.ids, id)
				o.urgent = o.urgent || critical
				return nil
			}, "SELECT id,class,ref FROM notifications WHERE user_id=? AND status='pending'", u.id); err != nil {
				return err
			}
			if len(o.ids) == 0 {
				continue
			}
			if err := each(ctx, t, func(r *sql.Rows) error {
				var e string
				err := r.Scan(&e)
				o.endpoints = append(o.endpoints, e)
				return err
			}, "SELECT endpoint FROM push_subscriptions WHERE user_id=?", u.id); err != nil {
				return err
			}
			send = append(send, o)
		}
		return nil
	})
	if err != nil {
		return err
	}
	var failures []error
	for _, o := range send {
		delivered, gone := c.Push == nil || len(o.endpoints) == 0, []string{}
		if c.Push != nil {
			for _, e := range o.endpoints {
				switch err := c.Push.Send(ctx, e, o.urgent); {
				case err == nil:
					delivered = true
				case errors.Is(err, push.ErrGone):
					gone = append(gone, e)
				default:
					failures = append(failures, err)
				}
			}
		}
		if err := c.tx(ctx, func(t *sql.Tx) error {
			for _, e := range gone {
				if err := exec(ctx, t, "DELETE FROM push_subscriptions WHERE endpoint=?", e); err != nil {
					return err
				}
			}
			if !delivered {
				return nil
			}
			return exec(ctx, t, "UPDATE notifications SET status='sent', sent_at=? WHERE id IN (SELECT value FROM json_each(?))", c.now(), js(o.ids))
		}); err != nil {
			return err
		}
	}
	return errors.Join(failures...)
}

type Notification struct {
	ID        string `json:"id"`
	Class     string `json:"class"`
	Kind      string `json:"kind"`
	Ref       string `json:"ref"`
	CreatedAt string `json:"created_at"`
	Title     string `json:"title"`
}

// Notifications lists what one person has been told recently.
func (c *Core) Notifications(ctx context.Context, userID, lang string) ([]Notification, error) {
	titles := map[string]string{
		"restock":         say(lang, "Possibly running low", "Можливо, закінчується"),
		"routine_missing": say(lang, "Usual sighting not recorded yet", "Звичної появи ще не записано"),
		"unused_supply":   say(lang, "Possibly unused", "Можливо, не використано"),
		"digest":          say(lang, "Daily digest is ready", "Щоденний підсумок готовий"),
	}
	out := []Notification{}
	err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var n Notification
		var at int64
		if err := r.Scan(&n.ID, &n.Class, &n.Kind, &n.Ref, &at); err != nil {
			return err
		}
		n.CreatedAt = c.At(at)
		n.Title = titles[n.Kind]
		if n.Class == "alert" {
			n.Title = say(lang, "System needs attention", "Система потребує уваги")
		}
		out = append(out, n)
		return nil
	}, "SELECT id,class,kind,ref,created_at FROM notifications WHERE user_id=? AND status<>'suppressed' ORDER BY created_at DESC LIMIT 50", userID)
	return out, err
}
