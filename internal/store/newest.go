package store

import (
	"context"
	"database/sql"
)

// NewestFrom is when the last stored message of a person in a conversation was sent, in
// milliseconds; 0 when there is none.
func (s *Store) NewestFrom(ctx context.Context, threadID, senderID int64) (int64, error) {
	var at int64
	err := s.q.QueryRowContext(ctx, `
SELECT timestamp_ms FROM messages
WHERE thread_id = ? AND sender_id = ?
ORDER BY timestamp_ms DESC
LIMIT 1
`, threadID, senderID).Scan(&at)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return at, err
}
