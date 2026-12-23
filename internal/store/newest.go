package store

import "context"

// NewestAt is when the newest stored message of a conversation was sent, in milliseconds;
// 0 when there is none.
func (s *Store) NewestAt(ctx context.Context, threadID int64) (int64, error) {
	var at int64
	err := s.q.QueryRowContext(ctx, `SELECT COALESCE(MAX(timestamp_ms), 0) FROM messages WHERE thread_id = ?`, threadID).Scan(&at)
	return at, err
}
