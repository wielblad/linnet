package meta

import (
	"context"
	"testing"
	"time"

	"go.mau.fi/mautrix-meta/pkg/messagix"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"lazyfmess/internal/store"
)

// The command goes through the library's own decoder, the way it arrives.
func TestReadOnAnotherDeviceIsUnderstood(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, err := store.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()
	const at = 1_700_000_000_000
	if err := s.UpsertThread(ctx, store.Thread{ID: 7, Title: "Dana", UpdatedAt: time.UnixMilli(at)}); err != nil {
		t.Fatalf("UpsertThread: %v", err)
	}
	payload := `{"name":null,"step":[1,[5,"receiveMarkThreadReadNative",[19,"7"],[19,"1700000000000"]]]}`
	tbl, err := (&messagix.PublishResponseData{Sp: []string{"receiveMarkThreadReadNative"}, Payload: payload}).Parse(ctx)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if err := ApplyTable(ctx, s, tbl); err != nil {
		t.Fatalf("ApplyTable: %v", err)
	}
	thread, err := s.GetThread(ctx, 7)
	if err != nil || thread.Unread() {
		t.Fatalf("still unread: %+v err=%v", thread, err)
	}
}

func undecryptable(id string) *events.UndecryptableMessage {
	chat := types.JID{User: "100", Server: types.MessengerServer}
	return &events.UndecryptableMessage{Info: types.MessageInfo{ID: id, Timestamp: time.UnixMilli(1_700_000_000_000),
		MessageSource: types.MessageSource{Chat: chat, Sender: chat}}}
}

func TestStandInForUnreadableMessage(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, err := store.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()
	live, ok := decodeMissed(undecryptable("wa-1"))
	if !ok {
		t.Fatal("no stand-in")
	}
	apply := func(evt Event, want bool) {
		t.Helper()
		if changed, err := ApplyEvent(ctx, s, evt); err != nil || changed != want {
			t.Fatalf("ApplyEvent: changed=%v err=%v", changed, err)
		}
	}
	texts := func(want ...string) {
		t.Helper()
		msgs, err := s.ListMessages(ctx, 100)
		if err != nil || len(msgs) != len(want) {
			t.Fatalf("messages: %+v err=%v", msgs, err)
		}
		for i, m := range msgs {
			if m.Text != want[i] {
				t.Fatalf("message %d: %q, want %q", i, m.Text, want[i])
			}
		}
	}
	apply(Event{live: &live}, true)
	texts(MissedText)
	if thread, err := s.GetThread(ctx, 100); err != nil || !thread.Unread() {
		t.Fatalf("not unread: %+v err=%v", thread, err)
	}
	if ids, err := s.UnreadMessageIDs(ctx, 100, 1); err != nil || len(ids[100]) != 1 {
		t.Fatalf("nothing to confirm as read: %v err=%v", ids, err)
	}

	// The message sent again takes the place of the stand-in, and is not covered by a late one.
	evt := fbMessage(types.JID{User: "100", Server: types.MessengerServer}, "100", consumerTextMessage("hi"))
	evt.Info.Timestamp = live.message.Timestamp
	real, ok := decodeLiveMessage(evt)
	if !ok {
		t.Fatal("decode failed")
	}
	apply(Event{live: &real}, true)
	texts("hi")
	apply(Event{live: &live}, false)
	texts("hi")
	if thread, err := s.GetThread(ctx, 100); err != nil || thread.LastPreview != "hi" {
		t.Fatalf("thread: %+v err=%v", thread, err)
	}

	// A stand-in for something that was no message goes away; a real message never does.
	other, _ := decodeMissed(undecryptable("wa-2"))
	other.message.Timestamp = other.message.Timestamp.Add(time.Hour)
	if err := s.SetLastRead(ctx, 100, live.message.Timestamp); err != nil {
		t.Fatalf("SetLastRead: %v", err)
	}
	apply(Event{live: &other}, true)
	apply(Event{resent: "wa-2"}, true)
	apply(Event{resent: "wa-1"}, false)
	texts("hi")
	if thread, err := s.GetThread(ctx, 100); err != nil || thread.LastPreview != "hi" || thread.Unread() {
		t.Fatalf("thread after: %+v err=%v", thread, err)
	}
}

func TestSilentFailuresHaveNoStandIn(t *testing.T) {
	t.Parallel()
	hidden, own, edit, heart := undecryptable("a"), undecryptable("b"), undecryptable("c"), undecryptable("d")
	heart.Info.Type = "reaction"
	hidden.DecryptFailMode = events.DecryptFailHide
	own.Info.IsFromMe = true
	edit.Info.Edit = types.EditAttributeMessageEdit
	for i, evt := range []*events.UndecryptableMessage{hidden, own, edit, heart} {
		if _, ok := decodeMissed(evt); ok {
			t.Errorf("case %d has a stand-in", i)
		}
	}
}

func TestMissedWaitsForTheMessage(t *testing.T) {
	t.Parallel()
	var m missed
	shown := make(chan string, 4)
	m.wait("came", 100*time.Millisecond, func() { shown <- "came" })
	m.wait("lost", 100*time.Millisecond, func() { shown <- "lost" })
	m.wait("lost", 100*time.Millisecond, func() { shown <- "lost twice" })
	m.came("came")
	if got := <-shown; got != "lost" {
		t.Fatalf("shown %q", got)
	}
	m.wait("late", 50*time.Millisecond, func() { shown <- "late" })
	m.stop()
	m.wait("after", time.Millisecond, func() { shown <- "after" })
	select {
	case got := <-shown:
		t.Fatalf("shown %q", got)
	case <-time.After(200 * time.Millisecond):
	}
}
