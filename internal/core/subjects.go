package core

// Descriptions never learn who anybody is. The vision model sees numbered boxes
// and writes "P1", "P2"; the stored text refers to those tracks, and names are
// filled in when the text is read, from what is known then. So a correction
// changes old descriptions at once and forgetting somebody removes their name.

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	subjectTag = regexp.MustCompile(`[\[{(]?\bP([0-9]{1,3})\b[\]})]?`)
	trackToken = regexp.MustCompile(`\{\{t:([0-9a-fA-F-]{1,64})\}\}`)
)

type subject struct {
	track string
	boxes []struct {
		T int64   `json:"t_ms"`
		X float64 `json:"x"`
		Y float64 `json:"y"`
		W float64 `json:"w"`
		H float64 `json:"h"`
	}
}

// subjects are the people and pets of a clip's current analysis, in order of appearance.
func (c *Core) subjects(ctx context.Context, assetID string) ([]subject, error) {
	var out []subject
	err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var s subject
		var boxes string
		if err := r.Scan(&s.track, &boxes); err != nil {
			return err
		}
		out = append(out, s)
		return json.Unmarshal([]byte(boxes), &out[len(out)-1].boxes)
	}, `SELECT t.id,t.boxes FROM tracks t JOIN processor_runs r ON r.id=t.run_id AND r.status='current'
		WHERE t.asset_id=? AND COALESCE(t.corrected_category,t.category) IN ('person','cat','dog') ORDER BY t.start_ms,t.id`, assetID)
	return out, err
}

// onePerLabel gives the pieces of one confirmed person or pet the same track,
// hence the same label, so the model cannot describe them as two. Pieces that
// are on screen apart at the same moment stay separate: one of them is wrong.
func (c *Core) onePerLabel(ctx context.Context, subjects []subject) error {
	first := map[string][]int{} // entity -> subjects already labelled by it
	for i := range subjects {
		var entity sql.NullString
		err := c.DB.Read.QueryRowContext(ctx, `SELECT entity_id FROM identity_hypotheses
			WHERE track_id=? AND status='current' AND method='correction'`, subjects[i].track).Scan(&entity)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if !entity.Valid {
			continue
		}
		together := false
		for _, j := range first[entity.String] {
			together = together || apartAtOnce(subjects[i], subjects[j])
		}
		first[entity.String] = append(first[entity.String], i)
		if !together {
			subjects[i].track = subjects[first[entity.String][0]].track
		}
	}
	return nil
}

func apartAtOnce(a, b subject) bool {
	for _, p := range a.boxes {
		for _, q := range b.boxes {
			if max(p.T-q.T, q.T-p.T) <= 300 && covered(box(p), box(q)) < 0.5 {
				return true
			}
		}
	}
	return false
}

// where says which labels one frame shows and on which side, so the model does
// not move a label onto somebody who has no box.
func where(at int64, subjects []subject, numbers map[string]int) string {
	var out []string
	for _, s := range subjects {
		for _, b := range s.boxes {
			n, ok := numbers[s.track]
			if !ok || max(at, b.T)-min(at, b.T) > nearMS {
				continue
			}
			side := "in the middle"
			if x := b.X + b.W/2; x < 0.4 {
				side = "on the left"
			} else if x > 0.6 {
				side = "on the right"
			}
			out = append(out, fmt.Sprintf("P%d %s", n, side))
			break
		}
	}
	if len(out) == 0 {
		return "no boxes"
	}
	return strings.Join(out, ", ")
}

const nearMS = 200

// markSubjects outlines, on one frame, everybody tracked at that moment.
// numbers collects the tag given to each track across the frames of a clip.
func markSubjects(frame []byte, at int64, subjects []subject, numbers map[string]int) []byte {
	img, err := jpeg.Decode(bytes.NewReader(frame))
	if err != nil {
		return frame
	}
	canvas := image.NewRGBA(img.Bounds())
	draw.Draw(canvas, canvas.Bounds(), img, img.Bounds().Min, draw.Src)
	w, h := float64(canvas.Bounds().Dx()), float64(canvas.Bounds().Dy())
	drawn := false
	for _, s := range subjects {
		for _, b := range s.boxes {
			if max(at, b.T)-min(at, b.T) > nearMS {
				continue
			}
			n, ok := numbers[s.track]
			if !ok {
				n = len(numbers) + 1
				numbers[s.track] = n
			}
			mark(canvas, image.Rect(int(b.X*w), int(b.Y*h), int((b.X+b.W)*w), int((b.Y+b.H)*h)), n)
			drawn = true
			break
		}
	}
	var out bytes.Buffer
	if !drawn || jpeg.Encode(&out, canvas, &jpeg.Options{Quality: 85}) != nil {
		return frame
	}
	return out.Bytes()
}

// A 3x5 font, one row per three bits, for the number in a box's label.
var digits = [10]uint16{0o75557, 0o26227, 0o71747, 0o71717, 0o55711, 0o74717, 0o74757, 0o71111, 0o75757, 0o75717}

const letterP = uint16(0o75744)

func mark(img *image.RGBA, box image.Rectangle, n int) {
	yellow, black := image.NewUniform(color.RGBA{255, 220, 0, 255}), image.NewUniform(color.Black)
	fill := func(r image.Rectangle, c image.Image) {
		draw.Draw(img, r.Intersect(img.Bounds()), c, image.Point{}, draw.Src)
	}
	const line, dot = 3, 4
	fill(image.Rect(box.Min.X, box.Min.Y, box.Max.X, box.Min.Y+line), yellow)
	fill(image.Rect(box.Min.X, box.Max.Y-line, box.Max.X, box.Max.Y), yellow)
	fill(image.Rect(box.Min.X, box.Min.Y, box.Min.X+line, box.Max.Y), yellow)
	fill(image.Rect(box.Max.X-line, box.Min.Y, box.Max.X, box.Max.Y), yellow)
	glyphs := []uint16{letterP}
	for _, d := range strconv.Itoa(n) {
		glyphs = append(glyphs, digits[d-'0'])
	}
	at := box.Min
	fill(image.Rect(at.X, at.Y, at.X+len(glyphs)*4*dot+dot, at.Y+7*dot), yellow)
	for i, g := range glyphs {
		for bit := range 15 {
			if g&(1<<(14-bit)) != 0 {
				x, y := at.X+dot+i*4*dot+bit%3*dot, at.Y+dot+bit/3*dot
				fill(image.Rect(x, y, x+dot, y+dot), black)
			}
		}
	}
}

// knownNames maps the number of each boxed subject to the name it may be called
// by: confirmed, or matched strongly, on a camera that allows identification.
func (c *Core) knownNames(ctx context.Context, numbers map[string]int) (map[int]string, error) {
	out := map[int]string{}
	for track, n := range numbers {
		var allowed bool
		err := c.DB.Read.QueryRowContext(ctx, `SELECT c.p_identity FROM tracks t JOIN media_assets a ON a.id=t.asset_id
			JOIN cameras c ON c.id=a.camera_id WHERE t.id=?`, track).Scan(&allowed)
		if err != nil {
			return nil, err
		}
		refs, err := c.identities(ctx, c.DB.Read, track)
		if err != nil {
			return nil, err
		}
		if allowed && len(refs) > 0 && refs[0].Name != nil && (refs[0].Certainty == "confirmed" || refs[0].Certainty == "likely") {
			out[n] = *refs[0].Name
		}
	}
	return out, nil
}

// introduce tells the model which boxes it can call by name.
func introduce(names map[int]string) string {
	if len(names) == 0 {
		return ""
	}
	var known []string
	for _, n := range slices.Sorted(maps.Keys(names)) {
		known = append(known, fmt.Sprintf("P%d is %s", n, names[n]))
	}
	return " Known subjects: " + strings.Join(known, "; ") + ". Write these names instead of their labels."
}

// unname turns the names the model wrote back into labels, so that the stored
// text follows later corrections like any other.
func unname(text string, names map[int]string) string {
	done := map[string]bool{}
	for _, n := range slices.Sorted(maps.Keys(names)) {
		if name := names[n]; !done[name] {
			done[name] = true
			whole := regexp.MustCompile(`(^|[^\pL\pN])` + regexp.QuoteMeta(name) + `($|[^\pL\pN])`)
			for range 2 { // two mentions can share the character between them
				text = whole.ReplaceAllString(text, "${1}P"+strconv.Itoa(n)+"${2}")
			}
		}
	}
	return text
}

// bindSubjects turns the model's tags into references to the tracks they marked.
func bindSubjects(text string, numbers map[string]int) string {
	tracks := map[int]string{}
	for track, n := range numbers {
		tracks[n] = track
	}
	return subjectTag.ReplaceAllStringFunc(text, func(tag string) string {
		n, _ := strconv.Atoi(subjectTag.FindStringSubmatch(tag)[1])
		if track, ok := tracks[n]; ok {
			return "{{t:" + track + "}}"
		}
		return "{{t:0}}"
	})
}

var subjectWords = map[string]map[string][2]string{ // language -> category -> {unnamed, prefix for a guess}
	"en": {"person": {"a person", "probably "}, "cat": {"a cat", "probably "}, "dog": {"a dog", "probably "}},
	"uk": {"person": {"людина", "мабуть, "}, "cat": {"кіт", "мабуть, "}, "dog": {"пес", "мабуть, "}},
}

// render fills in the subjects of a stored description. With names false every
// subject is described by what it is, for text that is kept, like search indexes.
func (c *Core) render(ctx context.Context, x q, lang, text string, names bool) (string, error) {
	if !strings.Contains(text, "{{t:") {
		return text, nil
	}
	words := subjectWords["en"]
	if w, ok := subjectWords[lang]; ok {
		words = w
	}
	var failed error
	var said []string
	out := trackToken.ReplaceAllStringFunc(text, func(token string) string {
		id := trackToken.FindStringSubmatch(token)[1]
		category, identify := "person", false
		err := x.QueryRowContext(ctx, `SELECT COALESCE(t.corrected_category,t.category),c.p_identity FROM tracks t
			JOIN media_assets a ON a.id=t.asset_id JOIN cameras c ON c.id=a.camera_id WHERE t.id=?`, id).Scan(&category, &identify)
		if err != nil && err != sql.ErrNoRows {
			failed = err
		}
		word, ok := words[category]
		if !ok {
			word = words["person"]
		}
		phrase := word[0]
		if names && identify {
			refs, err := c.identities(ctx, x, id)
			if err != nil {
				failed = err
			} else if len(refs) > 0 && refs[0].Name != nil {
				switch refs[0].Certainty {
				case "confirmed", "likely":
					phrase = *refs[0].Name
				case "possible":
					phrase = word[1] + *refs[0].Name
				}
			}
		}
		if !slices.Contains(said, phrase) {
			said = append(said, phrase)
		}
		return phrase
	})
	// One subject is often tracked in pieces: "Anna and Anna" is one Anna.
	for _, p := range said {
		for _, joint := range []string{" and ", " і ", " та ", ", ", ", and "} {
			for strings.Contains(out, p+joint+p) {
				out = strings.ReplaceAll(out, p+joint+p, p)
			}
		}
	}
	return capitalise(out), failed
}

var (
	anybody = regexp.MustCompile(`(?i)\b(?:a|the)(?: young)? (?:person|child|boy|girl|man|woman)\b|\bsomeone\b`)
	// Words that mean the text may be about more than one subject.
	others = regexp.MustCompile(`(?i)\b(another|other|others|two|three|children|people|both|second|persons)\b`)
)

// describeText renders a clip's summary. The model often writes "a child" there
// even when it used the label elsewhere; when one named person is all the clip
// shows and the summary speaks of nobody else, that child has a name.
func (c *Core) describeText(ctx context.Context, x q, lang, assetID, text string) (string, error) {
	out, err := c.render(ctx, x, lang, text, true)
	if err != nil || lang != "en" || others.MatchString(out) {
		return out, err
	}
	found := anybody.FindAllString(out, -1)
	if len(found) == 0 || slices.ContainsFunc(found, func(f string) bool {
		return !strings.EqualFold(f[strings.LastIndex(f, " ")+1:], found[0][strings.LastIndex(found[0], " ")+1:])
	}) {
		return out, nil // different words may be different people
	}
	var tracks []string
	if err := each(ctx, x, func(r *sql.Rows) error {
		var id string
		err := r.Scan(&id)
		tracks = append(tracks, id)
		return err
	}, `SELECT t.id FROM tracks t JOIN processor_runs r ON r.id=t.run_id AND r.status='current'
		JOIN media_assets a ON a.id=t.asset_id JOIN cameras c ON c.id=a.camera_id AND c.p_identity=1
		WHERE t.asset_id=? AND COALESCE(t.corrected_category,t.category)='person'`, assetID); err != nil {
		return "", err
	}
	name := ""
	for _, id := range tracks {
		refs, err := c.identities(ctx, x, id)
		if err != nil {
			return "", err
		}
		if len(refs) == 0 || refs[0].Name == nil || refs[0].Certainty != "confirmed" && refs[0].Certainty != "likely" ||
			name != "" && name != *refs[0].Name {
			return out, nil
		}
		name = *refs[0].Name
	}
	if name == "" {
		return out, nil
	}
	return capitalise(anybody.ReplaceAllLiteralString(out, name)), nil
}

// capitalise raises the first letter of each sentence.
func capitalise(s string) string {
	start := true
	var b strings.Builder
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		if start && unicode.IsLetter(r) {
			r, start = unicode.ToUpper(r), false
		} else if r == '.' || r == '!' || r == '?' {
			start = i+n < len(s) && s[i+n] == ' '
		} else if !unicode.IsSpace(r) {
			start = false
		}
		b.WriteRune(r)
		i += n
	}
	return b.String()
}
