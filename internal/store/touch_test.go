package store

import (
	"context"
	"testing"
	"time"
)

func TestFailedMessageDoesNotMoveThread(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, err := Open(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()
	if err := s.UpsertThread(ctx, Thread{ID: 5, LastPreview: "old", UpdatedAt: time.UnixMilli(1000)}); err != nil {
		t.Fatalf("UpsertThread: %v", err)
	}
	for _, m := range []Message{
		{ID: "in", ThreadID: 5, SenderID: 7, Text: "hello", Timestamp: time.UnixMilli(2000)},
		{ID: "failed", ThreadID: 5, SenderID: 1, Text: "lost", Timestamp: time.UnixMilli(3000), Error: "no connection"},
	} {
		if err := s.UpsertMessage(ctx, m); err != nil {
			t.Fatalf("UpsertMessage: %v", err)
		}
	}
	if err := s.TouchThread(ctx, 5); err != nil {
		t.Fatalf("TouchThread: %v", err)
	}
	got, err := s.GetThread(ctx, 5)
	if err != nil || got.LastPreview != "hello" || got.UpdatedAt.UnixMilli() != 2000 {
		t.Fatalf("thread: %+v err=%v", got, err)
	}
}
