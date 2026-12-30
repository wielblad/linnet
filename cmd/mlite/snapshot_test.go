//go:build windows

package main

import (
	"context"
	"testing"

	"go.mau.fi/mautrix-meta/pkg/messagix/table"

	"lazyfmess/internal/meta"
	"lazyfmess/internal/store"
)

// Messages written between two snapshots are noted as missing, also when one's own message
// sent meanwhile is already stored.
func TestSnapshotNotesGap(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	b := &backend{ctx: ctx, db: db}
	b.refreshPending.Store(true) // there is no window to refresh
	bring := func(id string, sender, at int64) {
		b.onEvent(ctx, meta.Event{Type: "table", Table: &table.LSTable{
			LSDeleteThenInsertThread: []*table.LSDeleteThenInsertThread{{ThreadKey: 7, ThreadType: table.GROUP_THREAD, LastActivityTimestampMs: at}},
			LSInsertMessage:          []*table.LSInsertMessage{{MessageId: id, ThreadKey: 7, SenderId: sender, Text: id, TimestampMs: at}},
		}})
	}
	bring("first", 2, 1000)
	if _, ok, _ := db.ThreadGap(ctx, 7); ok {
		t.Fatal("a gap was noted while starting")
	}
	b.seen = meta.Known{7: 1000}
	own := &table.LSTable{LSInsertMessage: []*table.LSInsertMessage{{MessageId: "own", ThreadKey: 7, SenderId: 1, Text: "own", TimestampMs: 3000}}}
	if err := meta.ApplyTable(ctx, db, own); err != nil {
		t.Fatal(err)
	}
	bring("own", 1, 3000)
	if gap, ok, err := db.ThreadGap(ctx, 7); err != nil || !ok || gap.AfterMS != 1000 || gap.BeforeMS != 3000 {
		t.Errorf("gap %+v %v %v", gap, ok, err)
	}
	if b.seen[7] != 3000 {
		t.Errorf("seen up to %d", b.seen[7])
	}
	if err := db.CloseGap(ctx, store.Gap{ThreadID: 7, BeforeID: "own"}); err != nil {
		t.Fatal(err)
	}
	b.seen = meta.Known{} // the conversation was brought only by a later page of the list
	bring("later", 2, 5000)
	if gap, ok, err := db.ThreadGap(ctx, 7); err != nil || !ok || gap.AfterMS != 3000 || gap.BeforeMS != 5000 {
		t.Errorf("not known at the start: gap %+v %v %v", gap, ok, err)
	}
	if th, err := db.GetThread(ctx, 7); err != nil || th.UpdatedAt.UnixMilli() != 5000 {
		t.Errorf("thread %+v %v", th, err)
	}
}
