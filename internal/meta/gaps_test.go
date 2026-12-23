package meta

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"go.mau.fi/mautrix-meta/pkg/messagix/table"

	"lazyfmess/internal/store"
)

const gapStart = int64(1_700_000_000_000)

func gapStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func gapTable(kind table.ThreadType, thread int64, minutes ...int64) *table.LSTable {
	tbl := &table.LSTable{LSDeleteThenInsertThread: []*table.LSDeleteThenInsertThread{{ThreadKey: thread, ThreadType: kind}}}
	for _, m := range minutes {
		tbl.LSInsertMessage = append(tbl.LSInsertMessage, &table.LSInsertMessage{
			MessageId: fmt.Sprintf("%d-m%d", thread, m), ThreadKey: thread, SenderId: 9, Text: "x", TimestampMs: gapStart + m*60_000})
	}
	return tbl
}

// A group got five messages while the program was off, and the connection brought only the
// last. The four before it are fetched, page by page, and the rest is left alone.
func TestGapInGroupIsFilled(t *testing.T) {
	t.Parallel()
	ctx, s := context.Background(), gapStore(t)
	const group, quiet, encrypted = 42, 43, 44
	for _, tbl := range []*table.LSTable{gapTable(table.GROUP_THREAD, group, 1, 2), gapTable(table.GROUP_THREAD, quiet, 1), gapTable(table.ENCRYPTED_OVER_WA_GROUP, encrypted, 1)} {
		if err := ApplyTable(ctx, s, tbl); err != nil {
			t.Fatal(err)
		}
	}
	known, err := NewestKnown(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	for _, tbl := range []*table.LSTable{gapTable(table.GROUP_THREAD, group, 7), gapTable(table.ENCRYPTED_OVER_WA_GROUP, encrypted, 7)} {
		if err := ApplyTable(ctx, s, tbl); err != nil {
			t.Fatal(err)
		}
	}
	if noted, err := NoteGaps(ctx, s, known); err != nil || len(noted) != 1 || noted[0] != group {
		t.Fatalf("noted %v, %v", noted, err)
	}
	for _, id := range []int64{quiet, encrypted} {
		if _, ok, _ := s.ThreadGap(ctx, id); ok {
			t.Errorf("a gap was noted in %d", id)
		}
	}
	gap, ok, err := s.ThreadGap(ctx, group)
	if err != nil || !ok {
		t.Fatalf("no gap noted: %v", err)
	}

	var asked []string
	fetch := func(beforeMS int64, beforeID string) (historyPage, error) { // two messages a page
		asked = append(asked, beforeID)
		m := (beforeMS - gapStart) / 60_000
		if err := ApplyTable(ctx, s, gapTable(table.GROUP_THREAD, group, m-1, m-2)); err != nil {
			return historyPage{}, err
		}
		return historyPage{minMS: gapStart + (m-2)*60_000, minID: fmt.Sprintf("%d-m%d", group, m-2), more: true}, nil
	}
	if err := fillGap(ctx, s, gap, 0, fetch); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(asked); got != "[42-m7 42-m5 42-m3]" {
		t.Errorf("asked before %s", got)
	}
	msgs, _ := s.ListMessages(ctx, group)
	if len(msgs) != 7 {
		t.Errorf("%d messages stored, want 7", len(msgs))
	}
	if _, ok, _ := s.ThreadGap(ctx, group); ok {
		t.Error("the gap is still open")
	}
}

func TestGapSurvivesFailure(t *testing.T) {
	t.Parallel()
	ctx, s := context.Background(), gapStore(t)
	gap := store.Gap{ThreadID: 42, AfterMS: 10, BeforeMS: 100, BeforeID: "a"}
	if err := s.AddGap(ctx, gap); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"b", "c"} {
		if err := s.EnsureThread(ctx, 42); err != nil {
			t.Fatal(err)
		}
		if err := s.UpsertMessage(ctx, store.Message{ID: id, ThreadID: 42, Timestamp: time.UnixMilli(int64(50 + 150*i))}); err != nil {
			t.Fatal(err)
		}
	}
	calls := 0
	err := fillGap(ctx, s, gap, 0, func(int64, string) (historyPage, error) {
		if calls++; calls == 1 {
			return historyPage{minMS: 50, minID: "b", more: true}, nil
		}
		return historyPage{}, errors.New("down")
	})
	if err == nil {
		t.Fatal("the failure was lost")
	}
	if got, ok, _ := s.ThreadGap(ctx, 42); !ok || got.AfterMS != 10 || got.BeforeMS != 50 || got.BeforeID != "b" {
		t.Errorf("gap after the failure: %+v %v", got, ok)
	}
	// The next time the program was off: one gap, reaching over both.
	if err := s.AddGap(ctx, store.Gap{ThreadID: 42, AfterMS: 120, BeforeMS: 200, BeforeID: "c"}); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.ThreadGap(ctx, 42); got.AfterMS != 10 || got.BeforeMS != 200 {
		t.Errorf("joined gap: %+v", got)
	}
	// A page that does not move back must not be asked for over and over.
	calls = 0
	got, _, _ := s.ThreadGap(ctx, 42)
	if err := fillGap(ctx, s, got, 0, func(int64, string) (historyPage, error) {
		calls++
		return historyPage{minMS: 200, minID: "c", more: true}, nil
	}); err == nil || calls != 1 {
		t.Errorf("err=%v after %d calls", err, calls)
	}
	// A page that never reached the store does not close the gap.
	if err := fillGap(ctx, s, got, 0, func(int64, string) (historyPage, error) {
		return historyPage{minMS: 5, minID: "lost"}, nil
	}); err == nil {
		t.Error("a page that was not stored was taken for fetched")
	}
	if _, ok, _ := s.ThreadGap(ctx, 42); !ok {
		t.Error("the gap was closed")
	}
}

// Pages for the reader scrolling back, and late copies of the page before, come the same
// way as the one asked for.
func TestOnlyTheRightPageAnswers(t *testing.T) {
	t.Parallel()
	const oldest = 100 // the gap may begin above it, at 200
	for _, tt := range []struct {
		name string
		page historyPage
		want bool
	}{
		{"asked for", historyPage{minMS: 300, maxMS: 490, more: true}, true},
		{"reaches past the gap", historyPage{minMS: 50, maxMS: 490, more: true}, true},
		{"below the gap, which was empty", historyPage{minMS: 50, maxMS: 150, more: true}, true},
		{"before the oldest stored", historyPage{minMS: 20, maxMS: 90, more: true}, false},
		{"before the oldest stored, the first of all", historyPage{minMS: 20, maxMS: 90}, false},
		{"the page before, again", historyPage{minMS: 500, maxMS: 700, more: true}, false},
		{"nothing older", historyPage{at: 500}, true},
		{"nothing older than another message", historyPage{at: 90}, false},
	} {
		if got := tt.page.answers(oldest, 500); got != tt.want {
			t.Errorf("%s: %v", tt.name, got)
		}
	}
}

// A page that came by itself counts only after the handler says that it was stored.
func TestPageIsToldOnceStored(t *testing.T) {
	t.Parallel()
	fails := true
	c := &Client{handler: func(ctx context.Context, _ Event) {
		if !fails {
			Stored(ctx)
		}
	}}
	pages, _ := c.watchPages(42)
	tbl := &table.LSTable{LSInsertNewMessageRange: []*table.LSInsertNewMessageRange{{ThreadKey: 42, MinTimestampMs: 5, MinMessageId: "m"}}}
	c.onEvent(context.Background(), tbl)
	if len(pages) != 0 {
		t.Error("told of a page that was not stored")
	}
	fails = false
	c.onEvent(context.Background(), tbl)
	if len(pages) != 1 {
		t.Error("not told of a stored page")
	}
}

func TestPagesAreToldToTheOneWaiting(t *testing.T) {
	t.Parallel()
	c := &Client{}
	pages, ok := c.watchPages(42)
	if !ok {
		t.Fatal("not watched")
	}
	if _, twice := c.watchPages(42); twice {
		t.Error("the same gap is filled twice at once")
	}
	c.tellPages(&table.LSTable{LSInsertNewMessageRange: []*table.LSInsertNewMessageRange{
		{ThreadKey: 7, MinTimestampMs: 1}, {ThreadKey: 42, MinTimestampMs: 5, MinMessageId: "m", HasMoreBefore: true}}})
	if len(pages) != 1 {
		t.Fatalf("%d pages told", len(pages))
	}
	if p := <-pages; p != (historyPage{minMS: 5, minID: "m", more: true}) {
		t.Errorf("page %+v", p)
	}
	c.tellPages(&table.LSTable{LSUpdateExistingMessageRange: []*table.LSUpdateExistingMessageRange{{ThreadKey: 42, TimestampMS: 5}}})
	if p := <-pages; p.more || !p.answers(0, 5) || p.answers(0, 9) {
		t.Errorf("end of the conversation, asked before 5: %+v", p)
	}
	c.unwatchPages(42)
	if _, ok := c.watchPages(42); !ok {
		t.Error("still taken")
	}
}
