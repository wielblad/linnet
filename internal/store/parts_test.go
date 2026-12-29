package store

import (
	"context"
	"testing"
	"time"
)

func TestParts(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	m := Message{ID: "m", ThreadID: 7, SenderID: 1, Text: "words", Timestamp: time.UnixMilli(1000), ReplyText: "quote",
		MediaKind: "image", MediaURL: "1", More: []Attachment{{Kind: "image", URL: "2"}, {Kind: "file", URL: "3", Name: "a.pdf"}}}
	if err := s.UpsertMessage(ctx, m); err != nil {
		t.Fatal(err)
	}
	read := func() []Message {
		t.Helper()
		msgs, err := s.ListMessages(ctx, 7)
		if err != nil || len(msgs) != 1 {
			t.Fatalf("%d messages, %v", len(msgs), err)
		}
		return msgs[0].Parts()
	}
	parts := read()
	if len(parts) != 3 {
		t.Fatalf("%d parts", len(parts))
	}
	ids := map[string]bool{}
	for i, p := range parts {
		ids[p.ID] = true
		if p.Whole().ID != "m" || p.PartFollows != (i < 2) || (p.Text != "") != (i == 0) || (p.ReplyText != "") != (i == 0) {
			t.Errorf("part %d: %+v", i, p)
		}
	}
	if len(ids) != 3 || parts[0].ID != "m" || parts[2].MediaName != "a.pdf" {
		t.Errorf("parts %+v", parts)
	}
	if err := s.UnsendMessage(ctx, "m"); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertMessage(ctx, m); err != nil { // an older copy must not bring the pictures back
		t.Fatal(err)
	}
	if parts := read(); len(parts) != 1 || len(parts[0].More) != 0 {
		t.Errorf("after unsending: %+v", parts)
	}
}
