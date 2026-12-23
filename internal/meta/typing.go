package meta

import (
	"context"
	"fmt"
	"strconv"

	"go.mau.fi/mautrix-meta/pkg/messagix/socket"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"lazyfmess/internal/store"
)

type Typing struct {
	ThreadID int64
	SenderID int64
	Active   bool
	Ended    bool // a message of theirs arrived
}

func (c *Client) SetTyping(ctx context.Context, thread store.Thread, active bool) error {
	if err := c.waitReady(ctx); err != nil {
		return err
	}
	threadType := table.ThreadType(thread.ThreadType)
	if threadType.IsWhatsApp() {
		if c.e2ee == nil {
			return fmt.Errorf("e2ee client is not connected")
		}
		state := types.ChatPresencePaused
		if active {
			state = types.ChatPresenceComposing
		}
		if err := c.e2ee.SendChatPresence(ctx, chatJID(thread), state, types.ChatPresenceMediaText); err != nil {
			return fmt.Errorf("send e2ee typing: %w", err)
		}
		return nil
	}
	task := &socket.UpdatePresenceTask{
		ThreadKey:     thread.ID,
		IsGroupThread: 1,
		SyncGroup:     1,
		ThreadType:    thread.ThreadType,
	}
	if threadType.IsOneToOne() {
		task.IsGroupThread = 0
	}
	if active {
		task.IsTyping = 1
	}
	if err := c.mx.ExecuteStatelessTask(ctx, task); err != nil {
		return fmt.Errorf("send typing: %w", err)
	}
	return nil
}

// SetPresence says to the encrypted chats that the person is here, or no longer is. The
// servers of those chats send "is writing" only to those who are here, so without this no
// such news ever arrives. What was asked for is remembered and said again whenever the
// connection comes back.
func (c *Client) SetPresence(ctx context.Context, here bool) error {
	c.here.Store(here)
	return c.sendPresence(ctx)
}

func (c *Client) sendPresence(ctx context.Context) error {
	if c.e2ee == nil || !c.e2ee.IsConnected() || !c.e2ee.IsLoggedIn() {
		return nil // said when the connection is there
	}
	state := types.PresenceUnavailable
	if c.here.Load() {
		state = types.PresenceAvailable
	}
	if err := c.e2ee.SendPresence(ctx, state); err != nil {
		return fmt.Errorf("send e2ee presence: %w", err)
	}
	return nil
}

// TypingFromEvent reads who has started or stopped writing. A message arriving says so too:
// whoever wrote it has finished, and Messenger does not always tell that apart.
func TypingFromEvent(ctx context.Context, s *store.Store, evt Event) ([]Typing, error) {
	if evt.live != nil {
		return []Typing{{ThreadID: evt.live.message.ThreadID, SenderID: evt.live.message.SenderID, Ended: true}}, nil
	}
	if evt.Table == nil {
		return evt.typing, nil
	}
	out := make([]Typing, 0, len(evt.Table.LSUpdateTypingIndicator))
	// The messages first: who is said to be writing in the same news has started again.
	for _, msg := range evt.Table.LSInsertMessage {
		if msg == nil {
			continue
		}
		key, err := resolveThreadKey(ctx, s, msg.ThreadKey)
		if err != nil {
			return nil, err
		}
		// Called before the message is stored. One not newer than what is known of that
		// person comes from history, and says nothing about this moment.
		if newest, err := s.NewestFrom(ctx, key, msg.SenderId); err != nil {
			return nil, err
		} else if msg.TimestampMs > newest {
			out = append(out, Typing{ThreadID: key, SenderID: msg.SenderId, Ended: true})
		}
	}
	for _, indicator := range evt.Table.LSUpdateTypingIndicator {
		key, err := resolveThreadKey(ctx, s, indicator.ThreadKey)
		if err != nil {
			return nil, err
		}
		out = append(out, Typing{ThreadID: key, SenderID: indicator.SenderId, Active: indicator.IsTyping})
	}
	return out, nil
}

func decodeChatPresence(evt *events.ChatPresence) (Typing, bool) {
	threadID, err := strconv.ParseInt(evt.Chat.User, 10, 64)
	if err != nil {
		return Typing{}, false
	}
	senderID, err := strconv.ParseInt(evt.Sender.User, 10, 64)
	if err != nil {
		return Typing{}, false
	}
	return Typing{ThreadID: threadID, SenderID: senderID, Active: evt.State == types.ChatPresenceComposing}, true
}
