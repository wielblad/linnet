package meta

import (
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waMediaTransport"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// Everything this program sends to an encrypted chat has to be readable by it as well.
func TestSentAttachmentIsReceived(t *testing.T) {
	t.Parallel()
	for sent, want := range map[string]string{"file": "file", "image": "image", "video": "video", "gif": "video"} {
		content, err := wrapMedia(attachment{name: "umowa.pdf", kind: sent}, &waMediaTransport.WAMediaTransport{
			Integral:  &waMediaTransport.WAMediaTransport_Integral{MediaKey: []byte("key"), DirectPath: proto.String("/v/file?x=1")},
			Ancillary: &waMediaTransport.WAMediaTransport_Ancillary{Mimetype: proto.String("application/pdf")},
		})
		if err != nil {
			t.Fatal(err)
		}
		live, ok := decodeLiveMessage(&events.FBMessage{Message: consumerContent(content), Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Chat:   types.JID{User: "2", Server: types.MessengerServer},
				Sender: types.JID{User: "2", Server: types.MessengerServer},
			},
			ID: "1", Timestamp: time.Unix(1_700_000_000, 0)}})
		m := live.message
		if !ok || m.MediaKind != want || m.MediaRef == "" || m.Text != "" {
			t.Errorf("%s: received %v, %+v", sent, ok, m)
		}
		if sent == "file" && (m.MediaName != "umowa.pdf" || m.MediaMime != "application/pdf") {
			t.Errorf("file: name %q, type %q", m.MediaName, m.MediaMime)
		}
	}
}
