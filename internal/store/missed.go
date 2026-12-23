package store

import (
	"context"
	"fmt"
)

// Knows tells whether a message with this ID is kept already.
func (s *Store) Knows(ctx context.Context, id string) (bool, error) {
	var n int
	if err := s.q.QueryRowContext(ctx, `SELECT COUNT(*) FROM messages WHERE id = ?`, id).Scan(&n); err != nil {
		return false, fmt.Errorf("look for message: %w", err)
	}
	return n > 0, nil
}

// DropStandIn removes a message which only stood for one that could not be read, known by its
// text, and gives its conversation back the line and the time of the newest message left.
// Any other message with this ID stays. It reports whether something was removed.
func (s *Store) DropStandIn(ctx context.Context, id, text string) (bool, error) {
	var gone bool
	err := s.InTx(ctx, func(s *Store) error {
		type place struct{ thread, at int64 }
		var places []place
		rows, err := s.q.QueryContext(ctx, `DELETE FROM messages WHERE id = ? AND text = ? RETURNING thread_id, timestamp_ms`, id, text)
		if err != nil {
			return err
		}
		for rows.Next() {
			var p place
			if err := rows.Scan(&p.thread, &p.at); err != nil {
				rows.Close()
				return err
			}
			places = append(places, p)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, p := range places {
			gone = true
			if _, err := s.q.ExecContext(ctx, `
UPDATE threads SET last_preview = COALESCE((
	SELECT CASE WHEN text = '' AND media_kind != '' THEN '[' || media_kind || ']' ELSE text END
	FROM messages WHERE thread_id = threads.id ORDER BY timestamp_ms DESC LIMIT 1), '')
WHERE id = ? AND last_preview = ?`, p.thread, text); err != nil {
				return err
			}
			if _, err := s.q.ExecContext(ctx, `
UPDATE threads SET updated_at_ms = COALESCE(
	(SELECT MAX(timestamp_ms) FROM messages WHERE thread_id = threads.id), MIN(updated_at_ms, last_read_ms))
WHERE id = ? AND updated_at_ms = ?`, p.thread, p.at); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("drop stand-in message: %w", err)
	}
	return gone, nil
}
