package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"time"
)

const (
	patternWindow = 28
	patternMinN   = 8
)

// eligibleDays are local dates on which some recording history was enumerated
// or received and nothing paused HearthMind for the whole day. Other days are
// not negative observations.
func (c *Core) eligibleDays(ctx context.Context, x q, from, to time.Time) (map[string]bool, error) {
	days := map[string]bool{}
	mark := func(a, b int64) {
		lo, hi := time.UnixMilli(a).In(c.Loc), time.UnixMilli(b).In(c.Loc)
		for d := lo; !d.After(hi); d = d.AddDate(0, 0, 1) {
			days[d.Format(time.DateOnly)] = true
		}
		days[hi.Format(time.DateOnly)] = true
	}
	err := each(ctx, x, func(r *sql.Rows) error {
		var a, b int64
		err := r.Scan(&a, &b)
		mark(max(a, from.UnixMilli()), min(b, to.UnixMilli()))
		return err
	}, `SELECT from_at,to_at FROM coverage_records WHERE kind='enumerated' AND to_at>=? AND from_at<=?
		UNION ALL SELECT start_at,start_at FROM media_assets WHERE start_at BETWEEN ? AND ?`,
		from.UnixMilli(), to.UnixMilli(), from.UnixMilli(), to.UnixMilli())
	return days, err
}

type Pattern struct {
	ID           string         `json:"id"`
	Kind         string         `json:"kind"`
	Subject      string         `json:"subject"`
	Method       string         `json:"method"`
	WindowDays   int            `json:"window_days"`
	N            int            `json:"n"`
	EligibleDays int            `json:"eligible_days"`
	Result       map[string]any `json:"result"`
	ComputedAt   string         `json:"computed_at"`
}

func quantile(sorted []int, q float64) int {
	return sorted[int(q*float64(len(sorted)-1)+0.5)]
}

func hhmm(minutes int) string { return fmt.Sprintf("%02d:%02d", minutes/60, minutes%60) }

// Cognize recomputes routines and candidate insights with plain statistics.
func (c *Core) Cognize(ctx context.Context) error {
	now := c.Now().In(c.Loc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, c.Loc)
	from := today.AddDate(0, 0, -patternWindow)
	supplies, err := c.Supplies(ctx)
	if err != nil {
		return err
	}
	return c.tx(ctx, func(t *sql.Tx) error {
		eligible, err := c.eligibleDays(ctx, t, from, today.Add(-time.Millisecond))
		if err != nil {
			return err
		}
		firsts := map[string]map[string]int{} // entity → day → first minute
		seenToday := map[string]bool{}
		err = each(ctx, t, func(r *sql.Rows) error {
			var id string
			var at int64
			if err := r.Scan(&id, &at); err != nil {
				return err
			}
			ts := time.UnixMilli(at).In(c.Loc)
			if !ts.Before(today) {
				seenToday[id] = true
				return nil
			}
			day, minute := ts.Format(time.DateOnly), ts.Hour()*60+ts.Minute()
			if firsts[id] == nil {
				firsts[id] = map[string]int{}
			}
			if old, ok := firsts[id][day]; !ok || minute < old {
				firsts[id][day] = minute
			}
			return nil
		}, `SELECT h.entity_id,a.start_at+t.start_ms FROM identity_hypotheses h
			JOIN entities e ON e.id=h.entity_id AND e.status='active' AND e.no_routines=0 JOIN tracks t ON t.id=h.track_id
			JOIN processor_runs r ON r.id=t.run_id AND r.status='current' JOIN media_assets a ON a.id=t.asset_id
			JOIN cameras c ON c.id=a.camera_id AND c.p_identity=1
			WHERE h.status='current' AND h.certainty IN ('confirmed','likely') AND a.start_at>=? AND a.state<>'erased'`, from.UnixMilli())
		if err != nil {
			return err
		}
		if err := exec(ctx, t, "DELETE FROM patterns"); err != nil {
			return err
		}
		for id, days := range firsts {
			var minutes []int
			for d, m := range days {
				if eligible[d] {
					minutes = append(minutes, m)
				}
			}
			if len(minutes) < patternMinN {
				continue
			}
			slices.Sort(minutes)
			share := float64(len(minutes)) / float64(len(eligible))
			res := map[string]any{
				"first_sighting_median": hhmm(quantile(minutes, 0.5)),
				"first_sighting_p25":    hhmm(quantile(minutes, 0.25)),
				"first_sighting_p75":    hhmm(quantile(minutes, 0.75)),
				"share_of_eligible":     float64(int(share*100+0.5)) / 100,
			}
			if err := exec(ctx, t, "INSERT INTO patterns(id,kind,subject,method,window_days,n,eligible_days,result,computed_at) VALUES(?,'first_sighting',?,?,?,?,?,?,?)",
				NewID(), id, "quantiles of first recorded sighting per eligible day", patternWindow, len(minutes), len(eligible), js(res), c.now()); err != nil {
				return err
			}
			// A routine sighting not recorded yet, well past its usual time.
			late := quantile(minutes, 0.75) + 120
			if share >= 0.75 && !seenToday[id] && now.Hour()*60+now.Minute() > late {
				if err := c.insight(ctx, t, "routine_missing", "routine:"+id+":"+today.Format(time.DateOnly), id,
					map[string]any{"entity_id": id, "usual_by": hhmm(quantile(minutes, 0.75)), "n": len(minutes), "eligible_days": len(eligible)}, 0.4); err != nil {
					return err
				}
			}
		}
		if err := exec(ctx, t, "UPDATE insights SET status='expired' WHERE status='candidate' AND created_at<?", c.now()-3*86_400_000); err != nil {
			return err
		}
		for _, s := range supplies {
			if s.Status == "likely_low" {
				if err := c.insight(ctx, t, "restock", "restock:"+s.Name+":"+s.NoteIDs[0], "", map[string]any{"item": s.Name, "note_id": s.NoteIDs[0]}, 0.7); err != nil {
					return err
				}
			}
		}
		// Bought again soon, with nothing saying the earlier one ran out. That is
		// all the evidence there is: consumption is never observed.
		if err := each(ctx, t, func(r *sql.Rows) error {
			var name, note string
			if err := r.Scan(&name, &note); err != nil {
				return err
			}
			return c.insight(ctx, t, "unused_supply", "unused:"+name+":"+note, "", map[string]any{"item": name, "note_id": note}, 0.25)
		}, `WITH bought AS (SELECT json_extract(i.value,'$.name') AS name, n.id, n.occurred_at AS at FROM user_notes n, json_each(n.items) i
				WHERE n.current=1 AND n.kind IN ('bought','receipt'))
			SELECT b.name, b.id FROM bought b JOIN bought a ON a.name=b.name AND a.at<b.at AND b.at-a.at BETWEEN 86400000 AND 604800000
			WHERE b.at>?1 AND NOT EXISTS(SELECT 1 FROM user_notes r, json_each(r.items) i
				WHERE r.current=1 AND r.kind='ran_out' AND json_extract(i.value,'$.name')=b.name AND r.occurred_at BETWEEN a.at AND b.at)
			GROUP BY b.name`, c.now()-2*86_400_000); err != nil {
			return err
		}
		// A purchase after the report withdraws the suggestion.
		return each(ctx, t, func(*sql.Rows) error { return nil }, `UPDATE insights SET status='expired' WHERE kind='restock' AND status='candidate'
			AND json_extract(data,'$.item') NOT IN (SELECT value FROM json_each(?)) RETURNING id`, js(lowNames(supplies)))
	})
}

func lowNames(s []Supply) []string {
	out := []string{}
	for _, x := range s {
		if x.Status == "likely_low" {
			out = append(out, x.Name)
		}
	}
	return out
}

func (c *Core) insight(ctx context.Context, t q, kind, dedup, subject string, data map[string]any, conf float64) error {
	id := NewID()
	r, err := t.ExecContext(ctx, "INSERT INTO insights(id,kind,dedup_key,subject,data,confidence,created_at) VALUES(?,?,?,?,?,?,?) ON CONFLICT(dedup_key) DO NOTHING",
		id, kind, dedup, subject, js(data), conf, c.now())
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return nil // dismissed or already shown: never repeat it
	}
	return c.emit(ctx, t, "insight.created", id, "")
}

// Patterns lists computed routines with their sample sizes.
func (c *Core) Patterns(ctx context.Context) ([]Pattern, error) {
	out := []Pattern{}
	err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var p Pattern
		var res string
		var at int64
		if err := r.Scan(&p.ID, &p.Kind, &p.Subject, &p.Method, &p.WindowDays, &p.N, &p.EligibleDays, &res, &at); err != nil {
			return err
		}
		p.ComputedAt = c.At(at)
		if err := json.Unmarshal([]byte(res), &p.Result); err != nil {
			return err
		}
		out = append(out, p)
		return nil
	}, `SELECT p.id,p.kind,e.name,p.method,p.window_days,p.n,p.eligible_days,p.result,p.computed_at
		FROM patterns p JOIN entities e ON e.id=p.subject AND e.status='active' ORDER BY e.name`)
	return out, err
}

type Insight struct {
	ID         string     `json:"id"`
	Kind       string     `json:"kind"`
	Title      string     `json:"title"`
	Body       string     `json:"body"`
	Confidence float64    `json:"confidence"`
	CreatedAt  string     `json:"created_at"`
	Evidence   []Evidence `json:"evidence"`
}

// Insights renders open candidates from their structured data.
func (c *Core) Insights(ctx context.Context, lang string) ([]Insight, error) {
	out := []Insight{}
	err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		i := Insight{Evidence: []Evidence{}}
		var data string
		var at int64
		var name sql.NullString
		if err := r.Scan(&i.ID, &i.Kind, &data, &i.Confidence, &at, &name); err != nil {
			return err
		}
		var d map[string]any
		if err := json.Unmarshal([]byte(data), &d); err != nil {
			return err
		}
		i.CreatedAt = c.At(at)
		switch i.Kind {
		case "unused_supply":
			i.Title = say(lang, "Possibly unused", "Можливо, не використано")
			i.Body = fmt.Sprintf(say(lang, "%s was bought again within a week and nothing says the earlier one ran out. Use is not observed.",
				"%s купили знову протягом тижня, і ніхто не повідомляв, що попереднє закінчилося. Витрачання не спостерігається."), d["item"])
		case "restock":
			i.Title = say(lang, "Possibly running low", "Можливо, закінчується")
			i.Body = fmt.Sprintf(say(lang, "%s was reported as run out and no later purchase is recorded.", "Повідомляли, що %s закінчилося, і пізнішої покупки не записано."), d["item"])
		case "routine_missing":
			i.Title = say(lang, "Usual sighting not recorded yet", "Звичної появи ще не записано")
			i.Body = fmt.Sprintf(say(lang,
				"%s is usually recorded by %s (%v of %v eligible days). No recording shows it today yet. This does not mean they are away: cameras record only some activity.",
				"%s зазвичай потрапляє в записи до %s (%v з %v придатних днів). Сьогодні такого запису ще немає. Це не означає відсутність: камери фіксують не все."),
				name.String, d["usual_by"], d["n"], d["eligible_days"])
		}
		out = append(out, i)
		return nil
	}, `SELECT i.id,i.kind,i.data,i.confidence,i.created_at,e.name FROM insights i LEFT JOIN entities e ON e.id=i.subject AND e.status='active'
		WHERE i.status='candidate' ORDER BY i.confidence DESC, i.created_at DESC LIMIT 20`)
	return out, err
}

// Dismiss hides an insight and suppresses repeats of it.
func (c *Core) Dismiss(ctx context.Context, id string) error {
	return c.tx(ctx, func(t *sql.Tx) error {
		r, err := t.ExecContext(ctx, "UPDATE insights SET status='dismissed' WHERE id=?", id)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func say(lang, en, uk string) string {
	if lang == "uk" {
		return uk
	}
	return en
}
