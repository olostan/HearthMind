package core

import (
	"context"
	"database/sql"
	"sort"
	"strings"
	"unicode"
)

type Hit struct {
	Clip    Clip   `json:"clip"`
	Snippet string `json:"snippet"`
	Source  string `json:"source"`
}

type SearchResult struct {
	Items []Hit  `json:"items"`
	Mode  string `json:"mode"` // hybrid | lexical
}

// visibleDocs gates every search row by the camera's current permissions.
const visibleDocs = ` FROM search_documents d JOIN media_assets a ON a.id=d.asset_id JOIN cameras c ON c.id=a.camera_id
	JOIN processor_runs r ON r.id=d.run_id AND r.status='current'
	WHERE a.state<>'erased' AND c.p_analysis=1 AND (d.source<>'transcript' OR c.p_audio=1) AND (d.source<>'description' OR c.p_describe=1)
	AND COALESCE(a.start_at,0) BETWEEN ? AND ?`

var stopwords = map[string]bool{}

func init() {
	for _, w := range strings.Fields("the and was were did what when where who how any there with for from about that this have has been is are " +
		"був була було були коли хто чи для про що цей десь мені нам бачив бачили show me find покажи знайди") {
		stopwords[w] = true
	}
}

// terms splits a query and trims endings so that trigram matching tolerates
// English plurals and Ukrainian inflection.
func terms(query string) []string {
	var out []string
	for _, w := range strings.FieldsFunc(strings.ToLower(query), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '\'' && r != '’'
	}) {
		if stopwords[w] {
			continue
		}
		r := []rune(w)
		switch {
		case len(r) < 3:
			continue
		case unicode.Is(unicode.Cyrillic, r[0]) && len(r) >= 6:
			r = r[:len(r)-2]
		case unicode.Is(unicode.Cyrillic, r[0]) && len(r) >= 4:
			r = r[:len(r)-1]
		case len(r) >= 4 && r[len(r)-1] == 's':
			r = r[:len(r)-1]
		}
		out = append(out, string(r))
	}
	return out
}

func ftsQuery(t []string) string {
	q := make([]string, len(t))
	for i, w := range t {
		q[i] = `"` + strings.ReplaceAll(w, `"`, `""`) + `"`
	}
	return strings.Join(q, " OR ")
}

func snippet(s string) string {
	r := []rune(s)
	if len(r) > 160 {
		return string(r[:160]) + "…"
	}
	return s
}

// Search combines full-text matching with embedding similarity when the
// embedding service is up. Vectors of different models are never compared.
func (c *Core) Search(ctx context.Context, lang, query string, from, to int64, limit int) (SearchResult, error) {
	out := SearchResult{Items: []Hit{}, Mode: "lexical"}
	if len(query) > 500 {
		return out, invalid("query too long")
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	type doc struct {
		asset, text, source string
	}
	score := map[string]float64{}
	best := map[string]doc{}
	rank := 0
	add := func(d doc) {
		rank++
		score[d.asset] += 1 / float64(60+rank) // reciprocal rank fusion
		if _, ok := best[d.asset]; !ok {
			best[d.asset] = d
		}
	}
	t := terms(query)
	// Inflection can change the stem itself (кіт → кота), so a recognised
	// category also searches its bilingual label words.
	if cat := categoryIn(strings.ToLower(query)); cat != "" {
		t = append(t, terms(categoryWords[cat])...)
	}
	if len(t) > 0 {
		err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
			var d doc
			err := r.Scan(&d.asset, &d.text, &d.source)
			add(d)
			return err
		}, `SELECT d.asset_id,d.text,d.source FROM search_fts f JOIN search_documents s ON s.id=f.rowid
			JOIN (SELECT d.id AS doc_id, d.asset_id, d.text, d.source`+visibleDocs+`) d ON d.doc_id=s.id
			WHERE search_fts MATCH ? ORDER BY bm25(search_fts) LIMIT 100`, from, to, ftsQuery(t))
		if err != nil {
			return out, err
		}
	}
	if c.Embedder != nil {
		vecs, model, err := c.Embedder.Embed(ctx, []string{query})
		if err != nil {
			c.Log.Info("semantic search unavailable", "error", err)
		} else {
			type scored struct {
				doc
				s float64
			}
			var all []scored
			if err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
				var d scored
				var b []byte
				if err := r.Scan(&d.asset, &d.text, &d.source, &b); err != nil {
					return err
				}
				if d.s = cosine(vecs[0], decodeVec(b)); d.s >= c.Cfg.Embedding.MinSimilarity {
					all = append(all, d)
				}
				return nil
			}, "SELECT d.asset_id,d.text,d.source,d.vec"+visibleDocs+" AND d.model_rev=?", from, to, model); err != nil {
				return out, err
			}
			sort.Slice(all, func(i, j int) bool { return all[i].s > all[j].s })
			rank = 0
			for _, d := range all[:min(len(all), 100)] {
				add(d.doc)
			}
			out.Mode = "hybrid"
		}
	}
	ids := make([]string, 0, len(score))
	for id := range score {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		if score[ids[i]] != score[ids[j]] {
			return score[ids[i]] > score[ids[j]]
		}
		return ids[i] < ids[j]
	})
	for _, id := range ids[:min(len(ids), limit)] {
		clips, err := c.clips(ctx, lang, "WHERE a.id=?", id)
		if err != nil {
			return out, err
		}
		if len(clips) == 1 {
			out.Items = append(out.Items, Hit{Clip: clips[0], Snippet: snippet(best[id].text), Source: best[id].source})
		}
	}
	return out, nil
}

// EmbedPending adds vectors to documents that lack one from the current model.
func (c *Core) EmbedPending(ctx context.Context) (int, error) {
	if c.Embedder == nil {
		return 0, nil
	}
	var ids []int64
	var texts []string
	err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var id int64
		var t string
		err := r.Scan(&id, &t)
		ids, texts = append(ids, id), append(texts, t)
		return err
	}, "SELECT id,text FROM search_documents WHERE model_rev IS NULL OR model_rev<>? LIMIT 32", c.Embedder.Model)
	if err != nil || len(ids) == 0 {
		return 0, err
	}
	vecs, model, err := c.Embedder.Embed(ctx, texts)
	if err != nil {
		return 0, err
	}
	if c.Embedder.Model != "" && model != c.Embedder.Model {
		return 0, invalid("embedding service serves %q, configuration expects %q", model, c.Embedder.Model)
	}
	return len(ids), c.tx(ctx, func(t *sql.Tx) error {
		for i, id := range ids {
			// The document may have been deleted meanwhile; then nothing changes.
			if err := exec(ctx, t, "UPDATE search_documents SET vec=?, model_rev=? WHERE id=? AND text=?", encodeVec(vecs[i]), model, id, texts[i]); err != nil {
				return err
			}
		}
		return nil
	})
}
