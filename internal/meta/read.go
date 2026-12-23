package meta

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/rs/zerolog/log"
	"go.mau.fi/mautrix-meta/pkg/messagix/socket"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/whatsmeow/types"

	"lazyfmess/internal/store"
)

func (c *Client) MarkRead(ctx context.Context, s *store.Store, thread store.Thread) error {
	if err := c.waitReady(ctx); err != nil {
		return err
	}
	if !thread.Unread() {
		return nil
	}
	if table.ThreadType(thread.ThreadType).IsWhatsApp() {
		if err := c.markE2EERead(ctx, s, thread); err != nil {
			return err
		}
	} else if resp, err := c.mx.ExecuteTasks(ctx, &socket.ThreadMarkReadTask{
		ThreadId:            thread.ID,
		LastReadWatermarkTs: thread.UpdatedAt.UnixMilli(),
		SyncGroup:           1,
	}); err != nil {
		return fmt.Errorf("mark thread read: %w", err)
	} else if err := failedTask(resp); err != nil {
		return fmt.Errorf("mark thread read: %w", err)
	}
	return s.SetLastRead(ctx, thread.ID, thread.UpdatedAt)
}

// ErrRefused says that Messenger answered and said no: asking the same again is no use.
var ErrRefused = errors.New("refused by Messenger")

// failedTask returns the server's refusal of a task: it comes inside an answer that is
// otherwise in order.
func failedTask(resp *table.LSTable) error {
	if resp == nil {
		return nil
	}
	for _, failed := range resp.LSHandleFailedTask {
		if failed != nil {
			return fmt.Errorf("%w: %s", ErrRefused, failed.Message)
		}
	}
	return nil
}

func (c *Client) markE2EERead(ctx context.Context, s *store.Store, thread store.Thread) error {
	if c.e2ee == nil {
		return fmt.Errorf("e2ee client is not connected")
	}
	unread, err := s.UnreadMessageIDs(ctx, thread.ID, c.AccountID())
	if err != nil {
		return err
	}
	if len(unread) == 0 {
		// The newest message never reached the store (it could not be decrypted or fetched):
		// there is nothing to name in a receipt, so other devices keep showing it as unread.
		log.Warn().Msg("mark read: no stored message to confirm in an encrypted chat")
	}
	chat := chatJID(thread)
	for senderID, ids := range unread {
		var sender types.JID
		if chat.Server == types.GroupServer {
			sender = types.JID{User: strconv.FormatInt(senderID, 10), Server: types.MessengerServer}
		}
		if err := c.e2ee.MarkRead(ctx, ids, time.Now(), chat, sender); err != nil {
			return fmt.Errorf("send e2ee read receipt: %w", err)
		}
	}
	return nil
}

func chatJID(thread store.Thread) types.JID {
	server := types.MessengerServer
	if table.ThreadType(thread.ThreadType) == table.ENCRYPTED_OVER_WA_GROUP {
		server = types.GroupServer
	}
	return types.JID{User: strconv.FormatInt(thread.ID, 10), Server: server}
}
