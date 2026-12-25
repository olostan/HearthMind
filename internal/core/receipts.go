package core

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/olostan/HearthMind/internal/models"
)

const maxReceipt = 10 << 20

// PurchaseReceipt is an uploaded picture with the purchases proposed from it.
type PurchaseReceipt struct {
	ID          string        `json:"id"`
	State       string        `json:"state"` // pending | read | confirmed | failed
	Items       []ReceiptLine `json:"items"`
	PurchasedAt *string       `json:"purchased_at"`
	Author      string        `json:"author"`
	CreatedAt   string        `json:"created_at"`
	NoteID      *string       `json:"note_id"`
}

func imageType(b []byte) string {
	switch {
	case bytes.HasPrefix(b, []byte{0xff, 0xd8, 0xff}):
		return "image/jpeg"
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	}
	return ""
}

// AddReceipt stores the picture as evidence and queues it for reading.
func (c *Core) AddReceipt(ctx context.Context, userID string, r io.Reader) (string, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxReceipt+1))
	if err != nil {
		return "", invalid("upload interrupted")
	}
	kind := imageType(b)
	if kind == "" || len(b) > maxReceipt {
		return "", invalid("a JPEG or PNG image of at most 10 MB is required")
	}
	id := NewID()
	vol := c.Cfg.Volumes[0].Name
	key := "receipts/" + id + map[string]string{"image/jpeg": ".jpg", "image/png": ".png"}[kind]
	sha, _, err := c.Files.Put(vol, key, bytes.NewReader(b), "")
	if err != nil {
		return "", err
	}
	return id, c.tx(ctx, func(t *sql.Tx) error {
		return exec(ctx, t, "INSERT INTO receipts(id,author_id,volume,rel_key,sha256,content_type,created_at) VALUES(?,?,?,?,?,?,?)",
			id, userID, vol, key, sha, kind, c.now())
	})
}

// ReadReceipts runs text recognition on waiting receipts.
func (c *Core) ReadReceipts(ctx context.Context) error {
	type row struct{ id, vol, key, kind string }
	var rows []row
	if err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var x row
		err := r.Scan(&x.id, &x.vol, &x.key, &x.kind)
		rows = append(rows, x)
		return err
	}, "SELECT id,volume,rel_key,content_type FROM receipts WHERE state='pending' ORDER BY created_at LIMIT 10"); err != nil {
		return err
	}
	for _, x := range rows {
		f, err := c.Files.Open(x.vol, x.key)
		if err != nil {
			return err
		}
		b, err := io.ReadAll(f)
		f.Close()
		if err != nil {
			return err
		}
		lines, model, err := c.OCR.Read(ctx, x.kind, b)
		if errors.Is(err, models.ErrUnavailable) {
			return nil // wait for the service; no attempt is consumed
		}
		state, items, date := "read", []ReceiptLine{}, (*time.Time)(nil)
		if err != nil {
			state = "failed"
		} else {
			texts := make([]ocrText, len(lines))
			for i, l := range lines {
				texts[i] = ocrText{l.Text, l.Confidence}
			}
			items, date = parseReceipt(texts, c.Loc)
		}
		var at any
		if date != nil && !date.After(c.Now().Add(24*time.Hour)) {
			at = date.UnixMilli()
		}
		if err := c.tx(ctx, func(t *sql.Tx) error {
			// Deleted meanwhile: the update matches nothing and nothing is kept.
			if err := exec(ctx, t, "UPDATE receipts SET state=?, items=?, model=?, purchased_at=? WHERE id=? AND state='pending'",
				state, js(items), model, at, x.id); err != nil {
				return err
			}
			return c.emit(ctx, t, "receipt.updated", x.id, "")
		}); err != nil {
			return err
		}
	}
	return nil
}

// Receipts lists uploads, newest first.
func (c *Core) Receipts(ctx context.Context) ([]PurchaseReceipt, error) {
	out := []PurchaseReceipt{}
	err := each(ctx, c.DB.Read, func(r *sql.Rows) error {
		var x PurchaseReceipt
		var items string
		var at sql.NullInt64
		var created int64
		if err := r.Scan(&x.ID, &x.State, &items, &at, &x.Author, &created, &x.NoteID); err != nil {
			return err
		}
		x.PurchasedAt, x.CreatedAt = c.atPtr(at), c.At(created)
		if err := json.Unmarshal([]byte(items), &x.Items); err != nil {
			return err
		}
		out = append(out, x)
		return nil
	}, `SELECT r.id,r.state,r.items,r.purchased_at,u.name,r.created_at,r.note_id FROM receipts r JOIN users u ON u.id=r.author_id
		WHERE r.state<>'erasing' ORDER BY r.created_at DESC LIMIT 100`)
	return out, err
}

// ReceiptImage locates the stored picture.
func (c *Core) ReceiptImage(ctx context.Context, id string) (volume, key, contentType string, err error) {
	err = c.DB.Read.QueryRowContext(ctx, "SELECT volume,rel_key,content_type FROM receipts WHERE id=? AND state<>'erasing'", id).Scan(&volume, &key, &contentType)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return volume, key, contentType, err
}

// ConfirmReceipt records the checked list as a purchase the person asserts.
// Confirming again replaces that record with a new revision.
func (c *Core) ConfirmReceipt(ctx context.Context, userID, id string, items []Item, purchased *time.Time) (string, error) {
	items, err := cleanItems(items)
	if err != nil {
		return "", err
	}
	if len(items) == 0 {
		return "", invalid("at least one item is required")
	}
	noteID := NewID()
	return noteID, c.tx(ctx, func(t *sql.Tx) error {
		var state string
		var old sql.NullString
		var at sql.NullInt64
		var created int64
		err := t.QueryRowContext(ctx, "SELECT state,note_id,purchased_at,created_at FROM receipts WHERE id=?", id).Scan(&state, &old, &at, &created)
		if errors.Is(err, sql.ErrNoRows) || state == "erasing" {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		when := created
		if at.Valid {
			when = at.Int64
		}
		if purchased != nil {
			when = purchased.UnixMilli()
		}
		logical, revision := noteID, 1
		if old.Valid {
			if err := t.QueryRowContext(ctx, "SELECT logical_id,revision+1 FROM user_notes WHERE id=?", old.String).Scan(&logical, &revision); err != nil {
				return err
			}
			if err := exec(ctx, t, "UPDATE user_notes SET current=0 WHERE logical_id=?", logical); err != nil {
				return err
			}
		}
		if err := exec(ctx, t, "INSERT INTO user_notes(id,logical_id,revision,author_id,kind,text,items,occurred_at,created_at) VALUES(?,?,?,?,'receipt','',?,?,?)",
			noteID, logical, revision, userID, js(items), when, c.now()); err != nil {
			return err
		}
		if err := exec(ctx, t, "UPDATE receipts SET state='confirmed', note_id=?, purchased_at=? WHERE id=?", noteID, when, id); err != nil {
			return err
		}
		return c.emit(ctx, t, "receipt.updated", id, "")
	})
}

// DeleteReceipt removes the picture, the recognised text and the purchase
// record made from it.
func (c *Core) DeleteReceipt(ctx context.Context, actor, id string) error {
	vol, key, _, err := c.ReceiptImage(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return err
	} else if err != nil {
		return err
	}
	if err := c.appendLedger("receipt", id); err != nil {
		return err
	}
	if err := c.tx(ctx, func(t *sql.Tx) error {
		if err := exec(ctx, t, "DELETE FROM user_notes WHERE logical_id IN (SELECT n.logical_id FROM user_notes n JOIN receipts r ON r.note_id=n.id WHERE r.id=?)", id); err != nil {
			return err
		}
		if err := exec(ctx, t, "UPDATE receipts SET state='erasing', items='[]', note_id=NULL WHERE id=?", id); err != nil {
			return err
		}
		if err := purgeChat(ctx, t); err != nil {
			return err
		}
		if err := c.emit(ctx, t, "receipt.updated", id, ""); err != nil {
			return err
		}
		return c.audit(ctx, t, actor, "receipt.delete", map[string]any{"receipt": id})
	}); err != nil {
		return err
	}
	if err := c.Files.Remove(vol, key); err != nil {
		return err
	}
	if err := c.tx(ctx, func(t *sql.Tx) error { return exec(ctx, t, "DELETE FROM receipts WHERE id=?", id) }); err != nil {
		return err
	}
	return c.truncateWAL(ctx)
}
