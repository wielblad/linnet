package store

import (
	"context"
	"fmt"
)

// Person is someone taking part in a conversation.
type Person struct {
	ID       int64
	Name     string // as in their profile
	Nickname string // as in this conversation, if they have one there
}

// AddParticipant keeps that someone takes part in a conversation, though they have not read
// or received anything in it yet.
func (s *Store) AddParticipant(ctx context.Context, threadID, contactID int64) error {
	if threadID == 0 || contactID == 0 {
		return nil
	}
	if _, err := s.q.ExecContext(ctx, `INSERT OR IGNORE INTO participant_reads (thread_id, contact_id) VALUES (?, ?)`, threadID, contactID); err != nil {
		return fmt.Errorf("add participant: %w", err)
	}
	return nil
}

// Participants returns the people of a conversation whose names are known, without the
// account itself, those who read it last first. Whoever has written
// counts too: earlier versions did not keep people without a mark.
func (s *Store) Participants(ctx context.Context, threadID, selfID int64) ([]Person, error) {
	rows, err := s.q.QueryContext(ctx, `
SELECT p.id, COALESCE(c.name, ''), COALESCE(n.nickname, '')
FROM (
	SELECT id, MAX(read_ms) AS read_ms FROM (
		SELECT contact_id AS id, read_ms FROM participant_reads WHERE thread_id = ?1
		UNION ALL
		SELECT DISTINCT sender_id, 0 FROM messages WHERE thread_id = ?1
	) GROUP BY id
) p
LEFT JOIN contacts c ON c.id = p.id
LEFT JOIN nicknames n ON n.thread_id = ?1 AND n.contact_id = p.id
WHERE p.id NOT IN (0, ?2)
ORDER BY p.read_ms DESC, p.id
`, threadID, selfID)
	if err != nil {
		return nil, fmt.Errorf("participants: %w", err)
	}
	defer rows.Close()
	var out []Person
	for rows.Next() {
		var p Person
		if err := rows.Scan(&p.ID, &p.Name, &p.Nickname); err != nil {
			return nil, fmt.Errorf("scan participant: %w", err)
		}
		if p.Name == "" {
			p.Name = p.Nickname
		}
		if p.Name != "" {
			out = append(out, p)
		}
	}
	return out, rows.Err()
}
