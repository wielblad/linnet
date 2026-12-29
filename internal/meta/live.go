package meta

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"lazyfmess/internal/store"
)

// InboxRefused is the type of the event that says Messenger wants the account checked, and
// that messages of conversations that are not encrypted no longer come until a restart.
const InboxRefused = "inbox_refused"

type Event struct {
	Type     string
	Table    *table.LSTable
	self     int64 // the account the table was sent to
	Err      error
	live     *liveMessage
	reaction *store.Reaction
	change   *messageChange
	receipt  *liveReceipt
	typing   []Typing
	resent   string // an encrypted event that is not a message: nothing has to stand for it
}

type liveReceipt struct {
	threadID int64
	readerID int64
	at       time.Time
	self     bool
	// delivered marks a delivery receipt: the message reached the device but was not read yet.
	delivered bool
}

type liveMessage struct {
	message    store.Message
	threadType table.ThreadType
	fromMe     bool
	standIn    bool // it only stands for a message that could not be read
}

func (c *Client) onE2EEEvent(ctx context.Context, evt any) {
	if _, ok := evt.(*events.Connected); ok && c.here.Load() {
		// A new connection knows nothing of the last one: say again that the person is here.
		go func() { _ = c.sendPresence(ctx) }()
	}
	if c.handler == nil {
		return
	}
	switch e := evt.(type) {
	case *events.UndecryptableMessage:
		if live, ok := decodeMissed(e); ok {
			c.missed.wait(e.Info.ID, missedWait, func() {
				c.handler(ctx, Event{Type: "e2ee_missed", live: &live})
			})
		}
	case *events.FBMessage:
		c.missed.came(e.Info.ID)
		if live, ok := decodeLiveMessage(e); ok {
			c.handler(ctx, Event{Type: "e2ee_message", live: &live})
		} else if reaction, ok := decodeLiveReaction(e); ok {
			c.handler(ctx, Event{Type: "e2ee_reaction", reaction: &reaction, resent: e.Info.ID})
		} else if change, ok := decodeLiveChange(e); ok {
			c.handler(ctx, Event{Type: "e2ee_change", change: &change, resent: e.Info.ID})
		} else {
			c.handler(ctx, Event{Type: "e2ee_other", resent: e.Info.ID})
		}
	case *events.ChatPresence:
		if typing, ok := decodeChatPresence(e); ok {
			c.handler(ctx, Event{Type: "e2ee_typing", typing: []Typing{typing}})
		}
	case *events.Receipt:
		if receipt, ok := decodeReceipt(e); ok {
			c.handler(ctx, Event{Type: "e2ee_receipt", receipt: &receipt})
		}
	case *events.Disconnected:
		c.handler(ctx, Event{Type: "e2ee_disconnected", Err: fmt.Errorf("encrypted chats disconnected")})
	}
}

func decodeLiveMessage(evt *events.FBMessage) (liveMessage, bool) {
	body, ok := encryptedContent(evt.Message, nil)
	if !ok {
		return liveMessage{}, false
	}
	att, link := body.Att, body.Link
	threadID, senderID, threadType, ok := livePlace(evt.Info)
	if !ok {
		return liveMessage{}, false
	}
	return liveMessage{
		message: store.Message{
			ID:              evt.Info.ID,
			ThreadID:        threadID,
			SenderID:        senderID,
			Text:            body.Text,
			EmojiSize:       body.Size,
			Timestamp:       evt.Info.Timestamp,
			ReplyToID:       evt.FBApplication.GetMetadata().GetQuotedMessage().GetStanzaID(),
			MediaKind:       att.Kind,
			MediaMime:       att.Mime,
			MediaName:       att.Name,
			MediaRef:        att.Ref,
			MediaDurationMs: att.DurationMs,
			LinkURL:         link.URL,
			LinkTitle:       link.Title,
			LinkRef:         link.Ref,
		},
		threadType: threadType,
		fromMe:     evt.Info.IsFromMe,
	}, true
}

// livePlace reads from which conversation and from whom an encrypted message came.
func livePlace(info types.MessageInfo) (threadID, senderID int64, kind table.ThreadType, ok bool) {
	threadID, err := strconv.ParseInt(info.Chat.User, 10, 64)
	if err != nil {
		return 0, 0, 0, false
	}
	senderID, err = strconv.ParseInt(info.Sender.User, 10, 64)
	if err != nil {
		return 0, 0, 0, false
	}
	kind = table.ENCRYPTED_OVER_WA_ONE_TO_ONE
	if info.Chat.Server == types.GroupServer {
		kind = table.ENCRYPTED_OVER_WA_GROUP
	}
	return threadID, senderID, kind, true
}

func decodeReceipt(evt *events.Receipt) (liveReceipt, bool) {
	if evt.Type != types.ReceiptTypeRead && evt.Type != types.ReceiptTypeReadSelf && evt.Type != types.ReceiptTypeDelivered {
		return liveReceipt{}, false
	}
	threadID, err := strconv.ParseInt(evt.Chat.User, 10, 64)
	if err != nil {
		return liveReceipt{}, false
	}
	readerID, err := strconv.ParseInt(evt.Sender.User, 10, 64)
	if err != nil {
		return liveReceipt{}, false
	}
	return liveReceipt{threadID: threadID, readerID: readerID, at: evt.Timestamp,
		self: evt.Type == types.ReceiptTypeReadSelf, delivered: evt.Type == types.ReceiptTypeDelivered}, true
}

func ApplyEvent(ctx context.Context, s *store.Store, evt Event) (bool, error) {
	if evt.resent != "" {
		// What could not be read before turned out to be no message.
		gone, err := s.DropStandIn(ctx, evt.resent, MissedText)
		if err != nil || (evt.reaction == nil && evt.change == nil) {
			return gone, err
		}
	}
	if evt.live != nil && evt.live.standIn {
		return applyStandIn(ctx, s, *evt.live)
	}
	switch {
	case evt.Table != nil:
		return true, applyLiveTable(ctx, s, evt.Table, evt.self)
	case evt.live != nil:
		// Whole or not at all: a stand-in must not come between the conversation and the message.
		return true, s.InTx(ctx, func(s *store.Store) error { return applyLiveMessage(ctx, s, *evt.live) })
	case evt.reaction != nil:
		return true, s.SetReaction(ctx, *evt.reaction)
	case evt.change != nil:
		return true, applyChange(ctx, s, *evt.change)
	case evt.receipt != nil && evt.receipt.delivered:
		return true, s.SetParticipantDelivered(ctx, evt.receipt.threadID, evt.receipt.readerID, evt.receipt.at)
	case evt.receipt != nil && evt.receipt.self:
		return true, s.SetLastRead(ctx, evt.receipt.threadID, evt.receipt.at)
	case evt.receipt != nil:
		return true, s.SetParticipantRead(ctx, evt.receipt.threadID, evt.receipt.readerID, evt.receipt.at)
	}
	return false, nil
}

func applyLiveMessage(ctx context.Context, s *store.Store, live liveMessage) error {
	msg := live.message
	preview := msg.Text
	if preview == "" && msg.MediaKind != "" {
		preview = "[" + msg.MediaKind + "]"
	}
	if err := s.UpsertThread(ctx, store.Thread{
		ID:          msg.ThreadID,
		LastPreview: preview,
		ThreadType:  int64(live.threadType),
		UpdatedAt:   msg.Timestamp,
	}); err != nil {
		return err
	}
	if err := s.UpsertMessage(ctx, msg); err != nil {
		return err
	}
	if live.fromMe {
		return s.SetLastRead(ctx, msg.ThreadID, msg.Timestamp)
	}
	return nil
}
