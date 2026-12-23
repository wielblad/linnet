package meta

import (
	"context"
	"errors"
	"testing"

	"go.mau.fi/mautrix-meta/pkg/messagix/table"

	"lazyfmess/internal/store"
)

// A message that arrives while the program runs comes without the row of its conversation.
// It has to make the conversation unread by itself, unless this account wrote it.
func TestLiveMessageMovesThread(t *testing.T) {
	t.Parallel()
	const self, other, start = int64(1), int64(99), int64(1_700_000_000_000)
	insert := func(id string, sender, at int64) *table.LSTable {
		return &table.LSTable{LSInsertMessage: []*table.LSInsertMessage{
			{MessageId: id, ThreadKey: 42, SenderId: sender, Text: id, TimestampMs: at}}}
	}
	tests := []struct {
		name    string
		tbl     *table.LSTable
		unread  bool
		updated int64
		preview string
	}{
		{"from someone else", insert("new", other, start+60_000), true, start + 60_000, "new"},
		{"own, from another device", insert("mine", self, start+60_000), false, start + 60_000, "mine"},
		{"older page", insert("old", other, start-60_000), false, start, "first"},
		{"replaced row", &table.LSTable{LSDeleteThenInsertMessage: []*table.LSDeleteThenInsertMessage{
			{MessageId: "new", ThreadKey: 42, SenderId: other, Text: "new", TimestampMs: start + 60_000}}}, true, start + 60_000, "new"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			s, err := store.Open(ctx, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			first := insert("first", other, start)
			first.LSDeleteThenInsertThread = []*table.LSDeleteThenInsertThread{
				{ThreadKey: 42, ThreadName: "Group", Snippet: "first", LastActivityTimestampMs: start, LastReadWatermarkTimestampMs: start},
				{ThreadKey: 43, ThreadName: "Other", LastActivityTimestampMs: start, LastReadWatermarkTimestampMs: start}}
			if err := ApplyTable(ctx, s, first); err != nil {
				t.Fatal(err)
			}
			if _, err := ApplyEvent(ctx, s, Event{Type: "table", Table: tt.tbl, self: self}); err != nil {
				t.Fatal(err)
			}
			th, err := s.GetThread(ctx, 42)
			if err != nil {
				t.Fatal(err)
			}
			if th.Unread() != tt.unread || th.UpdatedAt.UnixMilli() != tt.updated || th.LastPreview != tt.preview {
				t.Errorf("unread=%v updated=%d preview=%q, want %v %d %q", th.Unread(), th.UpdatedAt.UnixMilli(), th.LastPreview, tt.unread, tt.updated, tt.preview)
			}
			if th, _ := s.GetThread(ctx, 43); th.Unread() || th.UpdatedAt.UnixMilli() != start {
				t.Errorf("another conversation moved: %+v", th)
			}
		})
	}
}

func TestFailedTask(t *testing.T) {
	t.Parallel()
	if err := failedTask(nil); err != nil {
		t.Errorf("no answer: %v", err)
	}
	if err := failedTask(&table.LSTable{}); err != nil {
		t.Errorf("answer in order: %v", err)
	}
	if err := failedTask(&table.LSTable{LSHandleFailedTask: []*table.LSHandleFailedTask{{Message: "no"}}}); !errors.Is(err, ErrRefused) {
		t.Error("a refusal was taken for success")
	}
}
