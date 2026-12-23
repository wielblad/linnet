package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// gapLookBack is how far back gaps left by earlier versions are looked for.
const gapLookBack = 14 * 24 * time.Hour

// Gap is a stretch of a conversation the store may be missing messages from: what was
// written while the program was not connected. Everything up to AfterMS and from BeforeMS
// on is known; BeforeID is the message at BeforeMS, from which older pages are asked for.
type Gap struct {
	ThreadID int64
	AfterMS  int64
	BeforeMS int64
	BeforeID string
}

// Newest is the newest message the server has given for a thread.
type Newest struct {
	ThreadType  int64
	TimestampMS int64
	MessageID   string
}

// migrateGaps makes the table of gaps. Versions before it left gaps without noting them,
// so the first time every conversation that is not encrypted (types 15 and 16 are, and have
// a history of their own) gets one over what it has stored of the last gapLookBack.
func (s *Store) migrateGaps(ctx context.Context) error {
	var there int
	if err := s.q.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'history_gaps'`).Scan(&there); err != nil {
		return fmt.Errorf("migrate history gaps: %w", err)
	}
	if there != 0 {
		return nil
	}
	return s.InTx(ctx, func(s *Store) error {
		if _, err := s.q.ExecContext(ctx, `
CREATE TABLE history_gaps (
	thread_id INTEGER PRIMARY KEY,
	after_ms INTEGER NOT NULL,
	before_ms INTEGER NOT NULL,
	before_id TEXT NOT NULL
);
INSERT INTO history_gaps (thread_id, after_ms, before_ms, before_id)
SELECT m.thread_id, MAX(MIN(m.timestamp_ms), MAX(m.timestamp_ms) - ?), MAX(m.timestamp_ms), (
	SELECT n.id FROM messages n WHERE n.thread_id = m.thread_id AND n.id NOT LIKE 'pending-%'
	ORDER BY n.timestamp_ms DESC, n.id DESC LIMIT 1)
FROM messages m JOIN threads t ON t.id = m.thread_id
WHERE t.thread_type NOT IN (15, 16) AND m.id NOT LIKE 'pending-%'
GROUP BY m.thread_id
HAVING MIN(m.timestamp_ms) < MAX(m.timestamp_ms);
`, gapLookBack.Milliseconds()); err != nil {
			return fmt.Errorf("migrate history gaps: %w", err)
		}
		return nil
	})
}

// NewestMessages returns the newest message of every thread. Messages that never left this
// computer are not counted: the server cannot page back from them.
func (s *Store) NewestMessages(ctx context.Context) (map[int64]Newest, error) {
	rows, err := s.q.QueryContext(ctx, `
SELECT t.id, t.thread_type, m.timestamp_ms, m.id
FROM threads t JOIN messages m ON m.id = (
	SELECT n.id FROM messages n WHERE n.thread_id = t.id AND n.id NOT LIKE 'pending-%'
	ORDER BY n.timestamp_ms DESC, n.id DESC LIMIT 1)
`)
	if err != nil {
		return nil, fmt.Errorf("newest messages: %w", err)
	}
	defer rows.Close()
	out := map[int64]Newest{}
	for rows.Next() {
		var id int64
		var n Newest
		if err := rows.Scan(&id, &n.ThreadType, &n.TimestampMS, &n.MessageID); err != nil {
			return nil, fmt.Errorf("scan newest message: %w", err)
		}
		out[id] = n
	}
	return out, rows.Err()
}

// HasMessage reports whether a message is stored.
func (s *Store) HasMessage(ctx context.Context, id string) (bool, error) {
	var n int
	if err := s.q.QueryRowContext(ctx, `SELECT COUNT(*) FROM messages WHERE id = ?`, id).Scan(&n); err != nil {
		return false, fmt.Errorf("has message: %w", err)
	}
	return n > 0, nil
}

// AddGap notes a gap. One that is still open in the same thread is joined with it.
func (s *Store) AddGap(ctx context.Context, g Gap) error {
	_, err := s.q.ExecContext(ctx, `
INSERT INTO history_gaps (thread_id, after_ms, before_ms, before_id) VALUES (?, ?, ?, ?)
ON CONFLICT(thread_id) DO UPDATE SET
	after_ms = MIN(after_ms, excluded.after_ms),
	before_ms = MAX(before_ms, excluded.before_ms),
	before_id = CASE WHEN excluded.before_ms > before_ms THEN excluded.before_id ELSE before_id END
`, g.ThreadID, g.AfterMS, g.BeforeMS, g.BeforeID)
	if err != nil {
		return fmt.Errorf("add history gap: %w", err)
	}
	return nil
}

// ThreadGap returns the gap of a thread and whether it has one.
func (s *Store) ThreadGap(ctx context.Context, threadID int64) (Gap, bool, error) {
	g := Gap{ThreadID: threadID}
	err := s.q.QueryRowContext(ctx, `SELECT after_ms, before_ms, before_id FROM history_gaps WHERE thread_id = ?`, threadID).
		Scan(&g.AfterMS, &g.BeforeMS, &g.BeforeID)
	if err == sql.ErrNoRows {
		return Gap{}, false, nil
	}
	if err != nil {
		return Gap{}, false, fmt.Errorf("history gap: %w", err)
	}
	return g, true, nil
}

// ShrinkGap moves the upper end of a gap back to an older message. It does nothing when the
// gap has been noted anew since it was read.
func (s *Store) ShrinkGap(ctx context.Context, g Gap, beforeMS int64, beforeID string) error {
	_, err := s.q.ExecContext(ctx, `UPDATE history_gaps SET before_ms = ?, before_id = ? WHERE thread_id = ? AND before_id = ?`,
		beforeMS, beforeID, g.ThreadID, g.BeforeID)
	if err != nil {
		return fmt.Errorf("shrink history gap: %w", err)
	}
	return nil
}

// CloseGap forgets a gap that has been filled, unless it has been noted anew meanwhile.
func (s *Store) CloseGap(ctx context.Context, g Gap) error {
	_, err := s.q.ExecContext(ctx, `DELETE FROM history_gaps WHERE thread_id = ? AND before_id = ?`, g.ThreadID, g.BeforeID)
	if err != nil {
		return fmt.Errorf("close history gap: %w", err)
	}
	return nil
}
