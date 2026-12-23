package meta

import (
	"context"
	"testing"
	"time"

	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"lazyfmess/internal/store"
)

func TestTypingFromEvent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, err := store.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()
	if err := s.UpsertThread(ctx, store.Thread{ID: 42, ThreadType: 1}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertMessage(ctx, store.Message{ID: "stored", ThreadID: 42, SenderID: 7, Text: "x", Timestamp: time.UnixMilli(2000)}); err != nil {
		t.Fatal(err)
	}
	presence, ok := decodeChatPresence(&events.ChatPresence{
		MessageSource: types.MessageSource{
			Chat:   types.JID{User: "900", Server: types.GroupServer},
			Sender: types.JID{User: "200", Server: types.MessengerServer},
		},
		State: types.ChatPresenceComposing,
	})
	if !ok {
		t.Fatal("decodeChatPresence failed")
	}
	tests := []struct {
		name string
		evt  Event
		want []Typing
	}{
		{"lightspeed", Event{Table: &table.LSTable{LSUpdateTypingIndicator: []*table.LSUpdateTypingIndicator{
			{ThreadKey: 42, SenderId: 7, IsTyping: true},
		}}}, []Typing{{ThreadID: 42, SenderID: 7, Active: true}}},
		{"e2ee", Event{typing: []Typing{presence}}, []Typing{{ThreadID: 900, SenderID: 200, Active: true}}},
		{"a message ends it", Event{Table: &table.LSTable{LSInsertMessage: []*table.LSInsertMessage{
			{ThreadKey: 42, SenderId: 7, MessageId: "m", TimestampMs: 3000},
		}}}, []Typing{{ThreadID: 42, SenderID: 7, Ended: true}}},
		{"an old message does not", Event{Table: &table.LSTable{LSInsertMessage: []*table.LSInsertMessage{
			{ThreadKey: 42, SenderId: 7, MessageId: "m", TimestampMs: 1000},
		}}}, []Typing{}},
		{"a message and writing again", Event{Table: &table.LSTable{
			LSInsertMessage:         []*table.LSInsertMessage{{ThreadKey: 42, SenderId: 7, MessageId: "m", TimestampMs: 3000}},
			LSUpdateTypingIndicator: []*table.LSUpdateTypingIndicator{{ThreadKey: 42, SenderId: 7, IsTyping: true}},
		}}, []Typing{{ThreadID: 42, SenderID: 7, Ended: true}, {ThreadID: 42, SenderID: 7, Active: true}}},
		{"an encrypted message ends it", Event{live: &liveMessage{message: store.Message{ThreadID: 900, SenderID: 200}}},
			[]Typing{{ThreadID: 900, SenderID: 200, Ended: true}}},
		{"none", Event{Type: "connected"}, nil},
	}
	for _, tt := range tests {
		got, err := TypingFromEvent(ctx, s, tt.evt)
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if len(got) != len(tt.want) || (len(got) > 0 && got[0] != tt.want[0]) {
			t.Errorf("%s: got %+v want %+v", tt.name, got, tt.want)
		}
	}
}
