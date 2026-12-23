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
// text, and gives its conversation back the line of the newest message left. Any other
// message with this ID stays. It reports whether something was removed.
func (s *Store) DropStandIn(ctx context.Context, id, text string) (bool, error) {
	var gone bool
	err := s.InTx(ctx, func(s *Store) error {
		var threads []int64
		rows, err := s.q.QueryContext(ctx, `DELETE FROM messages WHERE id = ? AND text = ? RETURNING thread_id`, id, text)
		if err != nil {
			return err
		}
		for rows.Next() {
			var thread int64
			if err := rows.Scan(&thread); err != nil {
				rows.Close()
				return err
			}
			threads = append(threads, thread)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, thread := range threads {
			gone = true
			if _, err := s.q.ExecContext(ctx, `
UPDATE threads SET last_preview = COALESCE((
	SELECT CASE WHEN text = '' AND media_kind != '' THEN '[' || media_kind || ']' ELSE text END
	FROM messages WHERE thread_id = threads.id ORDER BY timestamp_ms DESC LIMIT 1), '')
WHERE id = ? AND last_preview = ?`, thread, text); err != nil {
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
