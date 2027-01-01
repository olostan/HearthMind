package core

// A day's story is written from clip descriptions by a text model, in two steps
// so that any number of clips fits its context: first each room and stretch of
// time, then each part of the day from those summaries. It is derived prose,
// shown as inferred, and every paragraph keeps the clips it came from.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/olostan/HearthMind/internal/compute"
	"github.com/olostan/HearthMind/internal/models"
)

const (
	storyVersion = "story/1"
	blockGap     = 45 * 60_000 // ms without a clip ends a block
	blockNotes   = 20
	storyDays    = 7 // past days still written automatically
)

const storyRules = "Use ONLY what is written; never invent activities, feelings or reasons. Keep names exactly as written; " +
	"'probably X' stays uncertain. An action written about 'someone', 'a person' or 'a child' must never be given to a " +
	"named person. Leave out clothing, furniture and camera details."

const blockPrompt = storyVersion + " block. You summarise camera notes from one room into 1 to 3 short sentences: who was " +
	"there and what they were mostly doing. " + storyRules

const partPrompt = storyVersion + " part. You write one paragraph of a family diary from room summaries of one part of a " +
	"day, the way a parent would tell a partner about it. 2 to 4 sentences: what it was mostly about, merging repetition. " +
	"The summaries are a sample, so never say what happened between them. " + storyRules

var storySchema = map[string]any{"type": "object", "additionalProperties": false, "required": []string{"text"},
	"properties": map[string]any{"text": map[string]any{"type": "string", "maxLength": 900}}}

var entityToken = regexp.MustCompile(`\{\{e:([0-9a-fA-F-]{1,64})\}\}`)

type storyNote struct {
	asset, room, text string
	at                int64
}

type storyBlock struct {
	room     string
	from, to int64
	notes    []storyNote
}

// StoryParagraph is what is stored; Assets are the clips it rests on.
type StoryParagraph struct {
	Part   string   `json:"part"` // night | morning | afternoon | evening
	From   int64    `json:"from"`
	To     int64    `json:"to"`
	Text   string   `json:"text"`
	Assets []string `json:"assets"`
}

func dayPart(t time.Time) string {
	switch h := t.Hour(); {
	case h < 6:
		return "night"
	case h < 12:
		return "morning"
	case h < 18:
		return "afternoon"
	}
	return "evening"
}

// storyBlocks splits notes, given in time order, by room, pause, size and part
// of the day.
func storyBlocks(notes []storyNote, loc *time.Location) []storyBlock {
	var out []storyBlock
	open := map[string]int{}
	part := func(ms int64) string { return dayPart(time.UnixMilli(ms).In(loc)) }
	for _, n := range notes {
		i, ok := open[n.room]
		if !ok || n.at-out[i].to > blockGap || len(out[i].notes) >= blockNotes || part(n.at) != part(out[i].from) {
			i = len(out)
			out = append(out, storyBlock{room: n.room, from: n.at})
			open[n.room] = i
		}
		out[i].to = n.at
		out[i].notes = append(out[i].notes, n)
	}
	return out
}

func (c *Core) dayRange(date string) (int64, int64, error) {
	day, err := time.ParseInLocation(time.DateOnly, date, c.Loc)
	if err != nil {
		return 0, 0, invalid("date must be YYYY-MM-DD")
	}
	return day.UnixMilli(), day.AddDate(0, 0, 1).UnixMilli() - 1, nil
}

func (c *Core) storyNotes(ctx context.Context, date string) ([]storyNote, error) {
	from, to, err := c.dayRange(date)
	if err != nil {
		return nil, err
	}
	var notes []storyNote
	if err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var n storyNote
		if err := r.Scan(&n.asset, &n.room, &n.at, &n.text); err != nil {
			return err
		}
		notes = append(notes, n)
		return nil
	}, `SELECT a.id,c.name,a.start_at,d.text FROM media_assets a JOIN cameras c ON c.id=a.camera_id AND c.p_analysis=1
		JOIN processor_runs r ON r.asset_id=a.id AND r.status='current' JOIN clip_descriptions d ON d.run_id=r.id AND d.language='en'
		WHERE a.start_at BETWEEN ? AND ? AND a.state='available' AND d.text<>'' ORDER BY a.start_at,a.id`, from, to); err != nil {
		return nil, err
	}
	for i := range notes {
		if notes[i].text, err = c.describeText(ctx, c.DB.Read, "en", notes[i].asset, notes[i].text); err != nil {
			return nil, err
		}
	}
	return notes, nil
}

// fingerprint changes when a clip is added or a description reads differently,
// for instance after somebody was named.
func fingerprint(notes []storyNote) string {
	h := sha256.New()
	h.Write([]byte(storyVersion))
	for _, n := range notes {
		fmt.Fprintf(h, "\x00%s\x00%s", n.asset, n.text)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// RequestStory asks for a day's story to be written as soon as possible.
func (c *Core) RequestStory(ctx context.Context, date string) error {
	if _, _, err := c.dayRange(date); err != nil {
		return err
	}
	return c.tx(ctx, func(t *sql.Tx) error {
		return exec(ctx, t, `INSERT INTO story_requests(day,created_at) VALUES(?,?)
			ON CONFLICT(day) DO UPDATE SET created_at=excluded.created_at, failed=0`, date, c.now())
	})
}

// nextStory picks a day somebody asked for, or, in the model's quiet hours, a
// past day whose descriptions are finished and not yet told.
func (c *Core) nextStory(ctx context.Context) (string, []storyNote, bool, error) {
	var date string
	err := c.DB.Read.QueryRowContext(ctx, "SELECT day FROM story_requests WHERE failed=0 ORDER BY created_at LIMIT 1").Scan(&date)
	if err == nil {
		notes, err := c.storyNotes(ctx, date)
		return date, notes, true, err
	}
	if err != sql.ErrNoRows || !c.describeNow() {
		if err == sql.ErrNoRows {
			err = nil
		}
		return "", nil, false, err
	}
	now := c.Now().In(c.Loc)
	for back := 1; back <= storyDays; back++ {
		date = now.AddDate(0, 0, -back).Format(time.DateOnly)
		from, to, err := c.dayRange(date)
		if err != nil {
			return "", nil, false, err
		}
		if held, ok := c.storyHeld.Load(date); ok && c.Now().Sub(held.(time.Time)) < time.Hour {
			continue
		}
		var waiting int
		if err := c.DB.Read.QueryRowContext(ctx, `SELECT count(*) FROM jobs j JOIN media_assets a ON a.id=j.asset_id
			WHERE j.processor IN ('probe','perceive','identify','describe') AND j.state IN ('PENDING','RUNNING')
			AND a.start_at BETWEEN ? AND ?`, from, to).Scan(&waiting); err != nil {
			return "", nil, false, err
		}
		if waiting > 0 {
			continue
		}
		notes, err := c.storyNotes(ctx, date)
		if err != nil || len(notes) == 0 {
			if err != nil {
				return "", nil, false, err
			}
			continue
		}
		var last string
		err = c.DB.Read.QueryRowContext(ctx, "SELECT fingerprint FROM day_stories WHERE day=? ORDER BY created_at DESC LIMIT 1", date).Scan(&last)
		if err != nil && err != sql.ErrNoRows {
			return "", nil, false, err
		}
		if last != fingerprint(notes) {
			return date, notes, false, nil
		}
	}
	return "", nil, false, nil
}

// StoryOne writes at most one story. It does nothing while the model is busy or
// unavailable.
func (c *Core) StoryOne(ctx context.Context) (bool, error) {
	preset := c.Cfg.ModelServer.Story
	if preset == "" {
		preset = c.Cfg.ModelServer.Chat
	}
	if held, err := c.HeldUntil(ctx, c.DB.Read); err != nil || !held.IsZero() {
		return false, err
	}
	if c.Gateway.Ready(ctx, preset, false) != nil {
		return false, nil
	}
	date, notes, requested, err := c.nextStory(ctx)
	if err != nil || date == "" {
		return false, err
	}
	paragraphs, model, err := c.writeStory(ctx, preset, notes, requested)
	if errors.Is(err, compute.ErrBusy) || errors.Is(err, compute.ErrUnavailable) || errors.Is(err, models.ErrUnavailable) {
		return false, nil
	}
	if err != nil && !requested {
		c.storyHeld.Store(date, c.Now())
	}
	return true, errors.Join(err, c.tx(ctx, func(t *sql.Tx) error {
		if err != nil { // a request is not retried for ever
			return exec(ctx, t, "UPDATE story_requests SET failed=1 WHERE day=?", date)
		}
		if len(paragraphs) > 0 {
			if err := exec(ctx, t, "INSERT INTO day_stories(id,day,paragraphs,fingerprint,version,model,created_at) VALUES(?,?,?,?,?,?,?)",
				NewID(), date, js(paragraphs), fingerprint(notes), storyVersion, model, c.now()); err != nil {
				return err
			}
		}
		return exec(ctx, t, "DELETE FROM story_requests WHERE day=?", date)
	}))
}

func (c *Core) writeStory(ctx context.Context, preset string, notes []storyNote, waiting bool) ([]StoryParagraph, string, error) {
	priority := "low"
	if waiting {
		priority = "high"
	}
	model := ""
	ask := func(system, user string) (string, error) {
		var out struct {
			Text string `json:"text"`
		}
		m, err := c.Gateway.JSON(ctx, models.Call{Preset: preset, System: system, User: user, Schema: storySchema,
			Priority: priority, Wait: c.Cfg.Compute.BatchWait.Std(), Timeout: c.Cfg.Compute.MaxHold.Std()}, &out)
		if err == nil && strings.TrimSpace(out.Text) == "" {
			err = errors.New("model returned no text")
		}
		model = m
		return strings.TrimSpace(out.Text), err
	}
	clock := func(ms int64) string { return time.UnixMilli(ms).In(c.Loc).Format("15:04") }
	blocks := storyBlocks(notes, c.Loc)
	summaries := map[string][]string{}
	parts := map[string]*StoryParagraph{}
	for _, b := range blocks {
		lines := []string{"Room: " + b.room}
		for _, n := range b.notes {
			lines = append(lines, clock(n.at)+" "+n.text)
		}
		text, err := ask(blockPrompt, strings.Join(lines, "\n"))
		if err != nil {
			return nil, "", err
		}
		name := dayPart(time.UnixMilli(b.from).In(c.Loc))
		p := parts[name]
		if p == nil {
			p = &StoryParagraph{Part: name, From: b.from, To: b.to}
			parts[name] = p
		}
		p.From, p.To, p.Text = min(p.From, b.from), max(p.To, b.to), text
		for _, n := range b.notes {
			p.Assets = append(p.Assets, n.asset)
		}
		summaries[name] = append(summaries[name], fmt.Sprintf("%s-%s %s: %s", clock(b.from), clock(b.to), b.room, text))
	}
	out := []StoryParagraph{}
	for name, p := range parts {
		if len(summaries[name]) > 1 {
			text, err := ask(partPrompt, "Part of the day: "+name+"\n"+strings.Join(summaries[name], "\n"))
			if err != nil {
				return nil, "", err
			}
			p.Text = text
		}
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].From < out[j].From })
	return out, model, c.tokeniseNames(ctx, out)
}

// tokeniseNames replaces names with references, so that forgetting somebody
// removes them from stories already written.
func (c *Core) tokeniseNames(ctx context.Context, paragraphs []StoryParagraph) error {
	return each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var id, name string
		if err := r.Scan(&id, &name); err != nil {
			return err
		}
		whole, err := regexp.Compile(`(^|[^\pL\pN])` + regexp.QuoteMeta(name) + `($|[^\pL\pN])`)
		if err != nil {
			return err
		}
		for i := range paragraphs {
			// Twice: two mentions can share the character between them.
			for range 2 {
				paragraphs[i].Text = whole.ReplaceAllString(paragraphs[i].Text, "${1}{{e:"+id+"}}${2}")
			}
		}
		return nil
	}, "SELECT id,name FROM entities WHERE status='active' AND name<>'' ORDER BY length(name) DESC")
}

// StoryView is a day's story as it may be read now.
type StoryView struct {
	Paragraphs []StoryPartView `json:"paragraphs"`
	WrittenAt  *string         `json:"written_at"`
	Described  int             `json:"clips_described"`
	Recorded   int             `json:"clips_total"`
	State      string          `json:"state"` // idle | writing | failed
}

type StoryPartView struct {
	Part     string     `json:"part"`
	From     string     `json:"from"`
	To       string     `json:"to"`
	Text     string     `json:"text"`
	Evidence []Evidence `json:"evidence"`
}

// Story returns the newest story of a day. A paragraph is shown only while
// every clip it rests on may still be watched and analysed.
func (c *Core) Story(ctx context.Context, date string) (StoryView, error) {
	out := StoryView{Paragraphs: []StoryPartView{}, State: "idle"}
	from, to, err := c.dayRange(date)
	if err != nil {
		return out, err
	}
	notes, err := c.storyNotes(ctx, date)
	if err != nil {
		return out, err
	}
	out.Described = len(notes)
	if err := c.DB.Read.QueryRowContext(ctx, "SELECT count(*) FROM media_assets WHERE start_at BETWEEN ? AND ? AND state='available'", from, to).
		Scan(&out.Recorded); err != nil {
		return out, err
	}
	var failed bool
	switch err := c.DB.Read.QueryRowContext(ctx, "SELECT failed FROM story_requests WHERE day=?", date).Scan(&failed); {
	case err == nil:
		out.State = map[bool]string{true: "failed", false: "writing"}[failed]
	case err != sql.ErrNoRows:
		return out, err
	}
	var body string
	var at int64
	err = c.DB.Read.QueryRowContext(ctx, "SELECT paragraphs,created_at FROM day_stories WHERE day=? ORDER BY created_at DESC LIMIT 1", date).Scan(&body, &at)
	if err == sql.ErrNoRows {
		return out, nil
	} else if err != nil {
		return out, err
	}
	var stored []StoryParagraph
	if err := unjs(body, &stored); err != nil {
		return out, err
	}
	names := map[string]string{}
	if err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var id, name string
		err := r.Scan(&id, &name)
		names[id] = name
		return err
	}, "SELECT id,name FROM entities WHERE status='active' AND no_identify=0"); err != nil {
		return out, err
	}
	when := map[string]int64{}
	rooms := map[string]string{}
	if err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var id, room string
		var at int64
		err := r.Scan(&id, &room, &at)
		when[id], rooms[id] = at, room
		return err
	}, `SELECT a.id,c.name,a.start_at FROM media_assets a JOIN cameras c ON c.id=a.camera_id AND c.p_analysis=1
		WHERE a.start_at BETWEEN ? AND ? AND a.state='available'`, from, to); err != nil {
		return out, err
	}
	// Identification switched off since it was written: show no names.
	unnamed := map[string]bool{}
	if err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var id string
		err := r.Scan(&id)
		unnamed[id] = true
		return err
	}, `SELECT a.id FROM media_assets a JOIN cameras c ON c.id=a.camera_id AND c.p_identity=0 WHERE a.start_at BETWEEN ? AND ?`, from, to); err != nil {
		return out, err
	}
	w := c.At(at)
	out.WrittenAt = &w
	for _, p := range stored {
		if slices.ContainsFunc(p.Assets, func(a string) bool { _, ok := when[a]; return !ok }) {
			continue
		}
		v := StoryPartView{Part: p.Part, From: c.At(p.From), To: c.At(p.To), Evidence: []Evidence{}}
		anonymous := slices.ContainsFunc(p.Assets, func(a string) bool { return unnamed[a] })
		v.Text = capitalise(entityToken.ReplaceAllStringFunc(p.Text, func(token string) string {
			if name, ok := names[entityToken.FindStringSubmatch(token)[1]]; ok && !anonymous {
				return name
			}
			return "someone"
		}))
		for _, a := range p.Assets {
			v.Evidence = append(v.Evidence, Evidence{AssetID: a, CameraName: rooms[a], Time: c.At(when[a])})
		}
		out.Paragraphs = append(out.Paragraphs, v)
	}
	return out, nil
}
