package store

import (
	"context"
	"slices"
	"testing"
	"time"
)

func TestParticipants(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, err := Open(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.EnsureThread(ctx, 9))
	for id, name := range map[int64]string{1: "Me", 2: "Anna", 3: "Dana", 4: "Ewa", 7: "Nowa", 6: "Elsewhere"} {
		must(s.UpsertContact(ctx, id, name))
	}
	must(s.SetParticipantRead(ctx, 9, 1, time.UnixMilli(900)))
	must(s.SetParticipantRead(ctx, 9, 2, time.UnixMilli(100)))
	must(s.SetParticipantRead(ctx, 9, 3, time.UnixMilli(200)))
	must(s.SetParticipantRead(ctx, 9, 5, time.UnixMilli(300))) // nobody knows this name
	must(s.SetParticipantRead(ctx, 8, 6, time.UnixMilli(300)))
	must(s.AddParticipant(ctx, 9, 7)) // has read nothing yet
	must(s.AddParticipant(ctx, 9, 3)) // keeps the mark
	must(s.SetNickname(ctx, 9, 2, "Ania"))
	must(s.UpsertMessage(ctx, Message{ID: "a", ThreadID: 9, SenderID: 4, Text: "x", Timestamp: time.UnixMilli(5)}))
	must(s.UpsertMessage(ctx, Message{ID: "b", ThreadID: 9, SenderID: 2, Text: "y", Timestamp: time.UnixMilli(6)}))
	got, err := s.Participants(ctx, 9, 1)
	must(err)
	want := []Person{{ID: 3, Name: "Dana"}, {ID: 2, Name: "Anna", Nickname: "Ania"}, {ID: 4, Name: "Ewa"}, {ID: 7, Name: "Nowa"}}
	if !slices.Equal(got, want) {
		t.Fatalf("got %+v", got)
	}
}
