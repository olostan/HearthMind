package core

// Looking at earlier sightings again, after something new was learned, can mean
// thousands of comparisons. Inside the transaction that saves a result it blocks
// every other write until workers give up and do their work a second time. A
// running server therefore only notes what needs a look, and does it afterwards
// in small steps.

import (
	"context"
	"database/sql"
	"fmt"
)

const (
	recheckPending = "recheck.pending" // asked for, not started
	recheckActive  = "recheck.active"  // being worked through; redone after a restart
	recheckStep    = 10                // sightings per transaction
)

// lookAgain says which sightings to consider: clips started in [from, to] seen
// in the last week. Without all, only those nobody is named for yet.
type lookAgain struct {
	from, to int64
	all      bool
}

func (c *Core) readAgain(ctx context.Context, x q, key string) (lookAgain, bool, error) {
	v, err := c.setting(ctx, x, key, "")
	if err != nil || v == "" {
		return lookAgain{}, false, err
	}
	var r lookAgain
	_, err = fmt.Sscanf(v, "%d %d %t", &r.from, &r.to, &r.all)
	return r, err == nil, err
}

// queueRecheck adds to what is waiting, so that many results lead to one pass.
func (c *Core) queueRecheck(ctx context.Context, t q, r lookAgain) error {
	old, ok, err := c.readAgain(ctx, t, recheckPending)
	if err != nil {
		return err
	}
	if ok {
		r = lookAgain{min(r.from, old.from), max(r.to, old.to), r.all || old.all}
	}
	return setSetting(ctx, t, recheckPending, fmt.Sprintf("%d %d %t", r.from, r.to, r.all))
}

// RecheckPending works through what is waiting. It reports whether there was
// anything to do.
func (c *Core) RecheckPending(ctx context.Context) (bool, error) {
	var r lookAgain
	var found bool
	err := c.tx(ctx, func(t *sql.Tx) error {
		var err error
		if r, found, err = c.readAgain(ctx, t, recheckActive); err != nil || found {
			return err
		}
		if r, found, err = c.readAgain(ctx, t, recheckPending); err != nil || !found {
			return err
		}
		if err := setSetting(ctx, t, recheckActive, fmt.Sprintf("%d %d %t", r.from, r.to, r.all)); err != nil {
			return err
		}
		return setSetting(ctx, t, recheckPending, "")
	})
	if err != nil || !found {
		return false, err
	}
	ids, err := seenTracks(ctx, c.DB.Read, c.now()-7*86_400_000, r)
	if err != nil {
		return false, err
	}
	if samples, err := enrolled(ctx, c.DB.Read); err == nil {
		c.trainNow(samples)
	} else {
		return false, err
	}
	for start := 0; start < len(ids); start += recheckStep {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		err := c.tx(ctx, func(t *sql.Tx) error {
			// Read afresh each step: somebody may have been forgotten meanwhile.
			samples, err := enrolled(ctx, t)
			if err != nil {
				return err
			}
			for _, id := range ids[start:min(start+recheckStep, len(ids))] {
				if err := c.matchAgainst(ctx, t, id, samples); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return false, err
		}
	}
	if r.all {
		if err := c.RebuildAll(ctx); err != nil {
			return false, err
		}
	}
	return true, c.tx(ctx, func(t *sql.Tx) error { return setSetting(ctx, t, recheckActive, "") })
}

// seenTracks lists the sightings to look at: faces first, so that they can carry
// the rest, then those still without a name.
func seenTracks(ctx context.Context, x q, since int64, r lookAgain) ([]string, error) {
	var ids []string
	err := each(ctx, x, func(rows *sql.Rows) error {
		var id string
		var face, settled bool
		err := rows.Scan(&id, &face, &settled)
		if r.all || !settled {
			ids = append(ids, id)
		}
		return err
	}, `SELECT v.track_id, max(v.kind='face') AS face,
		EXISTS(SELECT 1 FROM identity_hypotheses h WHERE h.track_id=v.track_id AND h.status='current'
			AND h.certainty IN ('likely','confirmed')) AS settled
		FROM track_embeddings v JOIN tracks k ON k.id=v.track_id JOIN media_assets a ON a.id=k.asset_id
		WHERE v.created_at>=? AND COALESCE(a.start_at,0) BETWEEN ? AND ?
		GROUP BY v.track_id ORDER BY face DESC, settled`, since, r.from, r.to)
	return ids, err
}
