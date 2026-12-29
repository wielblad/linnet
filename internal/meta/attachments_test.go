package meta

import (
	"context"
	"testing"

	"go.mau.fi/mautrix-meta/pkg/messagix/table"

	"lazyfmess/internal/store"
)

// Photos sent together from Messenger are one message with several attachments.
func TestAllAttachmentsAreKept(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, err := store.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	blob := func(id string, index int64) *table.LSInsertBlobAttachment {
		return &table.LSInsertBlobAttachment{MessageId: "m", ThreadKey: 7, AttachmentFbid: id, AttachmentIndex: index,
			AttachmentType: table.AttachmentTypeImage, PreviewUrl: "https://example.test/" + id, AttachmentMimeType: "image/jpeg"}
	}
	msg := &table.LSInsertMessage{MessageId: "m", ThreadKey: 7, SenderId: 2, TimestampMs: 1000}
	tbl := &table.LSTable{
		LSInsertMessage:        []*table.LSInsertMessage{msg},
		LSInsertBlobAttachment: []*table.LSInsertBlobAttachment{blob("b", 1), blob("a", 0), blob("c", 2), blob("d", 3), blob("d", 3)},
	}
	if err := ApplyTable(ctx, s, tbl); err != nil {
		t.Fatal(err)
	}
	// the same message without its attachments, as it often comes again
	if err := ApplyTable(ctx, s, &table.LSTable{LSInsertMessage: []*table.LSInsertMessage{msg}}); err != nil {
		t.Fatal(err)
	}
	msgs, err := s.ListMessages(ctx, 7)
	if err != nil || len(msgs) != 1 {
		t.Fatalf("%d messages, %v", len(msgs), err)
	}
	got := ""
	for _, p := range msgs[0].Parts() {
		got += p.MediaURL[len("https://example.test/"):]
	}
	if got != "abcd" {
		t.Errorf("shown: %q", got)
	}
}
