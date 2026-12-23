package meta

import (
	"context"
	"sync"
	"time"

	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/whatsmeow/types/events"

	"lazyfmess/internal/store"
)

func init() {
	// Messenger tells of a conversation read on another device with this command, which the
	// library does not know and drops. Its first two values are the conversation and the time
	// up to which it was read, the same as in the command below.
	if _, known := table.SPTable["receiveMarkThreadReadNative"]; !known {
		table.SPTable["receiveMarkThreadReadNative"] = "LSMarkThreadReadV2"
	}
}

// MissedText stands for an encrypted message this device could not read. Without it the
// conversation looked read here and stayed unread in Messenger, with nothing to open.
const MissedText = "Nie udało się odczytać tej wiadomości. Zobacz ją w Messengerze."

// missedWait is the time for the sender's device to send the message again, which it is asked
// to do at once. Most come back within seconds, and then nothing needs to stand for them.
const missedWait = 15 * time.Second

// missed keeps the messages that are waited for, by their ID.
type missed struct {
	mu      sync.Mutex
	waiting map[string]*time.Timer
	stopped bool
}

func (m *missed) wait(id string, after time.Duration, then func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopped || m.waiting[id] != nil {
		return // asked again and still not readable: the first wait goes on
	}
	if m.waiting == nil {
		m.waiting = make(map[string]*time.Timer)
	}
	m.waiting[id] = time.AfterFunc(after, func() {
		// Kept locked to the end: the message or a disconnection that comes now has to wait
		// until the stand-in is in its place, or it would miss it.
		m.mu.Lock()
		defer m.mu.Unlock()
		if _, still := m.waiting[id]; still {
			delete(m.waiting, id)
			then()
		}
	})
}

func (m *missed) came(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t := m.waiting[id]; t != nil {
		t.Stop()
		delete(m.waiting, id)
	}
}

func (m *missed) stop() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.waiting {
		t.Stop()
	}
	m.waiting, m.stopped = nil, true
}

// decodeMissed makes the message that stands for an unreadable one. What Messenger itself does
// not show when it fails, such as a reaction, stays silent, and so do one's own messages.
func decodeMissed(evt *events.UndecryptableMessage) (liveMessage, bool) {
	if evt.DecryptFailMode == events.DecryptFailHide || evt.Info.IsFromMe || evt.Info.Type == "reaction" || evt.Info.Edit != "" || evt.Info.ID == "" {
		return liveMessage{}, false
	}
	threadID, senderID, threadType, ok := livePlace(evt.Info)
	if !ok {
		return liveMessage{}, false
	}
	return liveMessage{
		message: store.Message{ID: evt.Info.ID, ThreadID: threadID, SenderID: senderID,
			Text: MissedText, Timestamp: evt.Info.Timestamp},
		threadType: threadType,
		standIn:    true,
	}, true
}

// applyStandIn keeps the stand-in unless the message itself came in the meantime.
func applyStandIn(ctx context.Context, s *store.Store, live liveMessage) (bool, error) {
	var added bool
	err := s.InTx(ctx, func(s *store.Store) error {
		known, err := s.Knows(ctx, live.message.ID)
		if err != nil || known {
			return err
		}
		added = true
		return applyLiveMessage(ctx, s, live)
	})
	return added && err == nil, err
}
