package store

import (
	"context"
	"testing"
	"time"
)

// A database from before gaps were noted: every plain conversation is gone through once.
func TestMigrateGaps(t *testing.T) {
	t.Parallel()
	ctx, dir := context.Background(), t.TempDir()
	s, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	for id, kind := range map[int64]int64{1: 2, 2: 15, 3: 2} {
		if err := s.UpsertThread(ctx, Thread{ID: id, ThreadType: kind}); err != nil {
			t.Fatal(err)
		}
	}
	for _, m := range []Message{
		{ID: "a", ThreadID: 1, Timestamp: time.UnixMilli(10)}, {ID: "b", ThreadID: 1, Timestamp: time.UnixMilli(20)},
		{ID: "pending-1", ThreadID: 1, Timestamp: time.UnixMilli(30)},
		{ID: "c", ThreadID: 2, Timestamp: time.UnixMilli(10)}, {ID: "d", ThreadID: 2, Timestamp: time.UnixMilli(20)},
		{ID: "e", ThreadID: 3, Timestamp: time.UnixMilli(10)},
	} {
		if err := s.UpsertMessage(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.ExecContext(ctx, `DROP TABLE history_gaps`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	for round := 1; round <= 2; round++ { // the second opening must not bring a closed gap back
		s, err := Open(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		g, ok, err := s.ThreadGap(ctx, 1)
		if err != nil || ok != (round == 1) {
			t.Fatalf("round %d: gap %v, %v", round, ok, err)
		}
		if ok && g != (Gap{ThreadID: 1, AfterMS: 10, BeforeMS: 20, BeforeID: "b"}) {
			t.Errorf("gap %+v", g)
		}
		for _, id := range []int64{2, 3} {
			if _, ok, _ := s.ThreadGap(ctx, id); ok {
				t.Errorf("thread %d has a gap", id)
			}
		}
		if ok {
			if err := s.CloseGap(ctx, g); err != nil {
				t.Fatal(err)
			}
		}
		s.Close()
	}
}

func TestJoinedGapKeepsItsUpperEnd(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, err := Open(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()
	for _, g := range []Gap{{5, 100, 300, "c"}, {5, 50, 200, "b"}} {
		if err := s.AddGap(ctx, g); err != nil {
			t.Fatalf("AddGap: %v", err)
		}
	}
	if g, _, err := s.ThreadGap(ctx, 5); err != nil || g != (Gap{5, 50, 300, "c"}) {
		t.Fatalf("gap %+v err=%v", g, err)
	}
	if err := s.AddGap(ctx, Gap{5, 300, 400, "d"}); err != nil {
		t.Fatalf("AddGap: %v", err)
	}
	if g, _, err := s.ThreadGap(ctx, 5); err != nil || g != (Gap{5, 50, 400, "d"}) {
		t.Fatalf("gap %+v err=%v", g, err)
	}
}
