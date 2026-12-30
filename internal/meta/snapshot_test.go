package meta

import (
	"context"
	"testing"

	"go.mau.fi/mautrix-meta/pkg/messagix/securehistory"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
)

func snapshotOf(thread, activity int64, page *table.LSInsertNewMessageRange) Event {
	tbl := &table.LSTable{LSDeleteThenInsertThread: []*table.LSDeleteThenInsertThread{{ThreadKey: thread, LastActivityTimestampMs: activity}}}
	if page != nil {
		tbl.LSInsertNewMessageRange = []*table.LSInsertNewMessageRange{page}
	}
	return Event{Type: "table", Table: tbl}
}

func TestSnapshot(t *testing.T) {
	t.Parallel()
	if !snapshotOf(7, 100, nil).Snapshot() {
		t.Error("a snapshot is not recognised")
	}
	synced := snapshotOf(7, 100, nil)
	synced.Table.LSExecuteFirstBlockForSyncTransaction = []*table.LSExecuteFirstBlockForSyncTransaction{{DatabaseID: 1}}
	if synced.Snapshot() || (Event{Type: "connected"}).Snapshot() || (Event{Type: "table", Table: &table.LSTable{}}).Snapshot() {
		t.Error("something else passes for a snapshot")
	}

	known := Known{7: 50, 8: 60}
	for _, c := range []struct {
		name string
		page *table.LSInsertNewMessageRange
		gap  bool
	}{
		{"no page", nil, true},
		{"the page does not reach", &table.LSInsertNewMessageRange{ThreadKey: 7, MinTimestampMs: 90, MaxTimestampMs: 100}, true},
		{"the page reaches", &table.LSInsertNewMessageRange{ThreadKey: 7, MinTimestampMs: 50, MaxTimestampMs: 100}, false},
		{"a page of another", &table.LSInsertNewMessageRange{ThreadKey: 8, MinTimestampMs: 10, MaxTimestampMs: 100}, true},
	} {
		beyond := snapshotOf(7, 100, c.page).Beyond(known)
		if _, gap := beyond[7]; gap != c.gap || len(beyond) > 1 {
			t.Errorf("%s: %v", c.name, beyond)
		}
	}

	// One's own message of 120 is stored, but the snapshot was taken at 100: what others wrote
	// in between is still to come.
	if got := snapshotOf(7, 100, nil).Reached(known, Known{7: 120, 8: 130}); got[7] != 100 || got[8] != 60 {
		t.Errorf("reached %v", got)
	}
	if got := snapshotOf(7, 200, nil).Reached(known, Known{7: 120}); got[7] != 120 || known[7] != 50 {
		t.Errorf("reached %v", got)
	}
}

// The library only logs why a message stayed shut; a missing key must still be told apart.
func TestOpenArchiveTellsWhy(t *testing.T) {
	t.Parallel()
	page := &securehistory.MessageRange{Messages: []*securehistory.ArchiveMessage{
		{ID: "shut", Protobufs: &securehistory.ArchiveProtobufs{Message: &securehistory.ArchiveProtobuf{EpochID: "gone"}}}}}
	open := func(p *securehistory.MessageRange) ([]*securehistory.DecryptedMessage, error) {
		return openArchive(context.Background(), p, &securehistory.Device{}, "2", 1, false)
	}
	if got, noKey := decryptPage(page, open); len(got) != 0 || noKey == nil {
		t.Errorf("without its key: %d opened, %v", len(got), noKey)
	}
	page.Messages[0].Protobufs.Message = nil
	if got, noKey := decryptPage(page, open); len(got) != 0 || noKey != nil {
		t.Errorf("broken: %d opened, %v", len(got), noKey)
	}
	if _, err := open(page); err == nil {
		t.Error("a message left out is not reported")
	}
}
