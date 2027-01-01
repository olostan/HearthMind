package core

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// soundStatements lists recorded sound events from cameras that may hear.
func (c *Core) soundStatements(ctx context.Context, lang, label string, from, to int64) ([]Statement, error) {
	out := []Statement{}
	err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var asset, camera, l string
		var at, start, end int64
		var conf float64
		if err := r.Scan(&asset, &camera, &l, &at, &start, &end, &conf); err != nil {
			return err
		}
		when := time.UnixMilli(at + start).In(c.Loc)
		s := stmt("observed", fmt.Sprintf(say(lang, "%s, %s: a sound classified as %s.", "%s, %s: звук, класифікований як «%s»."),
			when.Format("2006-01-02 15:04"), camera, say(lang, soundWords[l].en, soundWords[l].uk)),
			Evidence{AssetID: asset, StartMS: start, EndMS: end, CameraName: camera, Time: c.At(at + start)})
		s.Confidence = &conf
		out = append(out, s)
		return nil
	}, `SELECT a.id,c.name,substr(o.type,7),a.start_at,o.start_ms,o.end_ms,o.confidence FROM observations o
		JOIN processor_runs r ON r.id=o.run_id AND r.status='current' JOIN media_assets a ON a.id=o.asset_id
		JOIN cameras c ON c.id=a.camera_id AND c.p_audio=1 AND c.p_analysis=1
		WHERE o.type LIKE 'sound:%' AND (?1='' OR o.type='sound:'||?1) AND a.start_at BETWEEN ?2 AND ?3 AND a.state<>'erased'
		ORDER BY a.start_at DESC LIMIT 15`, label, from, to)
	return out, err
}

// explain shows what the last cited clip's statements rest on.
func (c *Core) explain(ctx context.Context, sessionID, lang string) ([]Statement, error) {
	v, ok := c.lastAsset.Load(sessionID)
	if !ok {
		return []Statement{stmt("unknown", say(lang, "Ask about a recording first; then I can show what that answer rests on.",
			"Спершу запитайте про запис, тоді я покажу, на чому ґрунтується відповідь."))}, nil
	}
	detail, err := c.Asset(ctx, v.(string), lang)
	if err != nil {
		return nil, err
	}
	ev := Evidence{AssetID: detail.AssetID, CameraName: detail.CameraName}
	if detail.Start != nil {
		ev.Time = *detail.Start
	}
	out := []Statement{}
	for _, t := range detail.Tracks {
		s := stmt("observed", fmt.Sprintf(say(lang, "A detector reported %s from %.1f s to %.1f s of this clip.",
			"Детектор виявив %s з %.1f до %.1f с цього запису."), describeCategories(lang, []string{t.Category}), float64(t.StartMS)/1000, float64(t.EndMS)/1000),
			Evidence{AssetID: ev.AssetID, StartMS: t.StartMS, EndMS: t.EndMS, CameraName: ev.CameraName, Time: ev.Time})
		conf := t.Confidence
		s.Confidence = &conf
		for _, id := range t.Identities {
			if id.Name == nil {
				continue
			}
			how := say(lang, "the appearance resembles confirmed examples of", "зовнішність схожа на підтверджені приклади:")
			if id.Certainty == "confirmed" {
				s.Origin, how = "user_said", say(lang, "a household member marked this as", "хтось із дорослих позначив це як")
			}
			s.Text += " " + how + " " + *id.Name + "."
		}
		out = append(out, s)
	}
	for _, p := range detail.Provenance {
		if p.Status == "current" {
			out = append(out, stmt("observed", fmt.Sprintf(say(lang, "Processed by %s %s (%s) on %s.", "Опрацьовано: %s %s (%s), %s."),
				p.Processor, p.Version, orDash(p.ModelRev), c.clock(p.FinishedAt)), ev))
		}
	}
	return out, nil
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
