package meta

import (
	"context"
	"strings"
	"time"

	"go.mau.fi/mautrix-meta/pkg/messagix/table"

	"lazyfmess/internal/store"
)

func ApplyTable(ctx context.Context, s *store.Store, tbl *table.LSTable) error {
	if s == nil || tbl == nil {
		return nil
	}
	return s.InTx(ctx, func(s *store.Store) error {
		return applyTable(ctx, s, tbl)
	})
}

// applyLiveTable applies a table that arrived over the open connection. Messenger sends the
// row of a conversation when the program connects, not with every message, so the messages
// themselves have to move their conversation forward: its time decides whether it is unread.
func applyLiveTable(ctx context.Context, s *store.Store, tbl *table.LSTable, self int64) error {
	if s == nil || tbl == nil {
		return nil
	}
	return s.InTx(ctx, func(s *store.Store) error {
		if err := applyTable(ctx, s, tbl); err != nil {
			return err
		}
		// Each conversation once, however many of its messages came: a page may hold many.
		own := map[int64]int64{} // by conversation, the time of the newest message of this account
		note := func(threadKey, sender, timestampMS int64) {
			if self == 0 || sender != self {
				timestampMS = 0
			}
			own[threadKey] = max(own[threadKey], timestampMS)
		}
		upsert, insert := tbl.WrapMessages()
		for _, um := range upsert {
			insert = append(insert, um.Messages...)
		}
		for _, msg := range insert {
			if msg != nil && msg.LSInsertMessage != nil && msg.MessageId != "" {
				note(msg.ThreadKey, msg.SenderId, msg.TimestampMs)
			}
		}
		for _, msg := range tbl.LSDeleteThenInsertMessage {
			if msg != nil && msg.MessageId != "" {
				note(msg.ThreadKey, msg.SenderId, msg.TimestampMs)
			}
		}
		for threadKey, ownMS := range own {
			key, err := resolveThreadKey(ctx, s, threadKey)
			if err != nil {
				return err
			}
			if err := s.TouchThread(ctx, key); err != nil {
				return err
			}
			// Written by this account, here or on another device: nothing up to it is news.
			// (Without such a message the time is 0, which SetLastRead leaves alone.)
			if err := s.SetLastRead(ctx, key, time.UnixMilli(ownMS)); err != nil {
				return err
			}
		}
		return nil
	})
}

func applyTable(ctx context.Context, s *store.Store, tbl *table.LSTable) error {
	if err := applyContacts(ctx, s, tbl); err != nil {
		return err
	}
	if err := applyHybridMappings(ctx, s, tbl); err != nil {
		return err
	}
	for _, thread := range tbl.LSDeleteThenInsertThread {
		if err := upsertThread(ctx, s, thread); err != nil {
			return err
		}
	}
	for _, thread := range tbl.LSUpdateOrInsertThread {
		if err := upsertThread(ctx, s, thread); err != nil {
			return err
		}
	}
	upsert, insert := tbl.WrapMessages()
	for _, um := range upsert {
		for _, msg := range um.Messages {
			if err := upsertWrapped(ctx, s, msg); err != nil {
				return err
			}
		}
	}
	for _, msg := range insert {
		if err := upsertWrapped(ctx, s, msg); err != nil {
			return err
		}
	}
	for _, msg := range tbl.LSDeleteThenInsertMessage {
		if err := upsertDeletedMessage(ctx, s, msg); err != nil {
			return err
		}
	}
	if err := applyReactions(ctx, s, tbl); err != nil {
		return err
	}
	if err := applyEdits(ctx, s, tbl); err != nil {
		return err
	}
	if err := applyReceipts(ctx, s, tbl); err != nil {
		return err
	}
	if err := applyMuteSettings(ctx, s, tbl); err != nil {
		return err
	}
	return applyReadMarks(ctx, s, tbl)
}

func applyReceipts(ctx context.Context, s *store.Store, tbl *table.LSTable) error {
	type receipt struct {
		threadKey, contactID, readMS, deliveredMS int64
		nickname                                  string
		member                                    bool
	}
	var receipts []receipt
	for _, p := range tbl.LSAddParticipantIdToGroupThread {
		if p == nil {
			continue
		}
		receipts = append(receipts, receipt{p.ThreadKey, p.ContactId, p.ReadWatermarkTimestampMs, p.DeliveredWatermarkTimestampMs, p.Nickname, true})
	}
	for _, r := range tbl.LSUpdateReadReceipt {
		receipts = append(receipts, receipt{threadKey: r.ThreadKey, contactID: r.ContactId, readMS: r.ReadWatermarkTimestampMs})
	}
	for _, r := range tbl.LSUpdateDeliveryReceipt {
		if r == nil {
			continue
		}
		receipts = append(receipts, receipt{threadKey: r.ThreadKey, contactID: r.ContactId, deliveredMS: r.DeliveredWatermarkTimestampMs})
	}
	for _, r := range receipts {
		key, err := resolveThreadKey(ctx, s, r.threadKey)
		if err != nil {
			return err
		}
		if r.member {
			if err := s.AddParticipant(ctx, key, r.contactID); err != nil {
				return err
			}
		}
		if err := s.SetParticipantRead(ctx, key, r.contactID, time.UnixMilli(r.readMS)); err != nil {
			return err
		}
		if err := s.SetParticipantDelivered(ctx, key, r.contactID, time.UnixMilli(r.deliveredMS)); err != nil {
			return err
		}
		// A nickname belongs to one thread; the contact keeps its real name.
		if err := s.SetNickname(ctx, key, r.contactID, r.nickname); err != nil {
			return err
		}
	}
	return nil
}

func applyContacts(ctx context.Context, s *store.Store, tbl *table.LSTable) error {
	for _, contact := range tbl.LSDeleteThenInsertContact {
		if contact != nil {
			if err := s.SetPicture(ctx, contact.GetFBID(), contact.GetAvatarURL()); err != nil {
				return err
			}
		}
	}
	for _, contact := range tbl.LSVerifyContactRowExists {
		if contact != nil {
			if err := s.SetPicture(ctx, contact.GetFBID(), contact.GetAvatarURL()); err != nil {
				return err
			}
		}
	}
	for _, contact := range tbl.LSVerifyContactParticipantExist {
		if contact == nil {
			continue
		}
		if err := s.UpsertContact(ctx, contact.ContactID, contact.Name); err != nil {
			return err
		}
	}
	for _, contact := range tbl.LSDeleteThenInsertContact {
		if contact == nil {
			continue
		}
		if err := s.UpsertContact(ctx, contact.GetFBID(), contact.GetName()); err != nil {
			return err
		}
	}
	for _, contact := range tbl.LSVerifyContactRowExists {
		if contact == nil {
			continue
		}
		if err := s.UpsertContact(ctx, contact.GetFBID(), contact.GetName()); err != nil {
			return err
		}
	}
	return nil
}

func applyHybridMappings(ctx context.Context, s *store.Store, tbl *table.LSTable) error {
	for _, mapping := range tbl.LSUpdateThreadAuthorityAndMappingWithOTIDFromJID {
		if mapping == nil {
			continue
		}
		if err := s.PutHybridThread(ctx, mapping.ThreadKey, mapping.ThreadJID, 0); err != nil {
			return err
		}
	}
	for _, hybrid := range tbl.LSVerifyHybridThreadExists {
		if hybrid == nil {
			continue
		}
		if err := s.PutHybridThread(ctx, hybrid.ThreadKey, hybrid.ThreadJID, int64(hybrid.ThreadType)); err != nil {
			return err
		}
		title, err := s.ContactName(ctx, hybrid.ThreadJID)
		if err != nil {
			return err
		}
		if err := s.UpsertThread(ctx, store.Thread{
			ID:         hybrid.ThreadJID,
			Title:      title,
			ThreadType: int64(hybrid.ThreadType),
			UpdatedAt:  time.UnixMilli(hybrid.LastActivityTimestampMS),
		}); err != nil {
			return err
		}
	}
	return nil
}

func resolveThreadKey(ctx context.Context, s *store.Store, key int64) (int64, error) {
	jid, err := s.HybridThreadJID(ctx, key)
	if err != nil {
		return 0, err
	}
	if jid != 0 {
		return jid, nil
	}
	return key, nil
}

// threadEmojiOf picks the emoji of a conversation out of a thread row. Messenger has moved
// the fields of some rows one place on from where the library reads them: there the emoji
// arrives in the place of its picture's address, and the address is lost. Whatever is in
// that place and is not an address is the emoji.
func threadEmojiOf(emoji, picture string) *string {
	if emoji == "" && picture != "" && !strings.HasPrefix(picture, "http") {
		emoji = picture
	}
	return &emoji
}

func upsertThread(ctx context.Context, s *store.Store, thread table.ThreadInfo) error {
	if thread == nil {
		return nil
	}
	key, err := resolveThreadKey(ctx, s, thread.GetThreadKey())
	if err != nil {
		return err
	}
	title := thread.GetThreadName()
	if title == "" {
		title = thread.GetThreadDescription()
	}
	if title == "" {
		name, err := s.ContactName(ctx, key)
		if err != nil {
			return err
		}
		title = name
	}
	var updatedAt time.Time
	var preview string
	var threadType int64
	var muteUntil *int64
	var emoji *string
	switch t := thread.(type) {
	case *table.LSDeleteThenInsertThread:
		updatedAt = time.UnixMilli(t.LastActivityTimestampMs)
		preview = t.Snippet
		threadType = int64(t.ThreadType)
		muteUntil = &t.MuteExpireTimeMs
		emoji = threadEmojiOf(t.CustomEmoji, t.CustomEmojiImageUrl)
	case *table.LSUpdateOrInsertThread:
		updatedAt = time.UnixMilli(t.LastActivityTimestampMs)
		preview = t.Snippet
		threadType = int64(t.ThreadType)
		muteUntil = &t.MuteExpireTimeMs
		emoji = threadEmojiOf(t.CustomEmoji, t.CustomEmojiImageUrl)
	default:
		threadType = int64(thread.GetThreadType())
	}
	if err := s.UpsertThread(ctx, store.Thread{
		ID:          key,
		Title:       title,
		LastPreview: preview,
		ThreadType:  threadType,
		UpdatedAt:   updatedAt,
	}); err != nil {
		return err
	}
	if emoji != nil {
		if err := s.SetThreadEmoji(ctx, key, *emoji); err != nil {
			return err
		}
	}
	if muteUntil != nil {
		if err := s.SetMute(ctx, key, *muteUntil); err != nil {
			return err
		}
	}
	if err := s.SetPicture(ctx, key, thread.GetThreadPictureUrl()); err != nil {
		return err
	}
	return s.SetLastRead(ctx, key, time.UnixMilli(thread.GetLastReadWatermarkTimestampMs()))
}

func applyMuteSettings(ctx context.Context, s *store.Store, tbl *table.LSTable) error {
	for _, setting := range tbl.LSUpdateThreadMuteSetting {
		key, err := resolveThreadKey(ctx, s, setting.ThreadKey)
		if err != nil {
			return err
		}
		if err := s.SetMute(ctx, key, setting.MuteExpireTimeMS); err != nil {
			return err
		}
	}
	return nil
}

func applyReadMarks(ctx context.Context, s *store.Store, tbl *table.LSTable) error {
	marks := make(map[int64]int64)
	for _, mark := range tbl.LSMarkThreadRead {
		marks[mark.ThreadKey] = max(marks[mark.ThreadKey], mark.LastReadWatermarkTimestampMs)
	}
	for _, mark := range tbl.LSMarkThreadReadV2 {
		marks[mark.ThreadKey] = max(marks[mark.ThreadKey], mark.LastReadWatermarkTimestampMs)
	}
	for threadKey, watermark := range marks {
		key, err := resolveThreadKey(ctx, s, threadKey)
		if err != nil {
			return err
		}
		if err := s.SetLastRead(ctx, key, time.UnixMilli(watermark)); err != nil {
			return err
		}
	}
	return nil
}

func upsertWrapped(ctx context.Context, s *store.Store, msg *table.WrappedMessage) error {
	if msg == nil || msg.LSInsertMessage == nil || msg.MessageId == "" {
		return nil
	}
	key, err := resolveThreadKey(ctx, s, msg.ThreadKey)
	if err != nil {
		return err
	}
	if err := s.EnsureThread(ctx, key); err != nil {
		return err
	}
	atts := attachmentsFromWrapped(msg)
	link := linkFromWrapped(msg)
	text := msg.Text
	if text == "" {
		text = link.URL // a share without words is still shown
	}
	size := min(max(msg.HotEmojiSize, 0), 3)
	if !EmojiOnly(text) {
		size = 0
	}
	if thumb := thumbSize(msg.StickerId); thumb != 0 {
		// The thumb of the button is sent as a sticker of three sizes. It is kept as what
		// it means, an emoji of that size, the way encrypted chats carry it.
		text, size = ThumbEmoji, thumb
		atts = nil
	}
	var first store.Attachment
	var more []store.Attachment
	if len(atts) > 0 {
		first, more = atts[0], atts[1:]
	}
	return s.UpsertMessage(ctx, store.Message{
		EmojiSize:       size,
		ID:              msg.MessageId,
		ThreadID:        key,
		SenderID:        msg.SenderId,
		Text:            text,
		Timestamp:       time.UnixMilli(msg.TimestampMs),
		MediaKind:       first.Kind,
		MediaURL:        first.URL,
		MediaMime:       first.Mime,
		MediaName:       first.Name,
		MediaDurationMs: first.DurationMs,
		More:            more,
		LinkURL:         link.URL,
		LinkTitle:       link.Title,
		LinkImage:       link.Image,
		ReplyToID:       msg.ReplySourceId,
		ReplyText:       msg.ReplyMessageText,
		ReplySenderID:   msg.ReplyToUserId,
		Edited:          msg.EditCount > 0,
		Unsent:          msg.IsUnsent,
	})
}

func upsertDeletedMessage(ctx context.Context, s *store.Store, msg *table.LSDeleteThenInsertMessage) error {
	if msg == nil || msg.MessageId == "" {
		return nil
	}
	key, err := resolveThreadKey(ctx, s, msg.ThreadKey)
	if err != nil {
		return err
	}
	if err := s.EnsureThread(ctx, key); err != nil {
		return err
	}
	return s.UpsertMessage(ctx, store.Message{
		ID:            msg.MessageId,
		ThreadID:      key,
		SenderID:      msg.SenderId,
		Text:          msg.Text,
		Timestamp:     time.UnixMilli(msg.TimestampMs),
		ReplyToID:     msg.ReplySourceId,
		ReplyText:     msg.ReplyMessageText,
		ReplySenderID: msg.ReplyToUserId,
		Edited:        msg.EditCount > 0,
		Unsent:        msg.IsUnsent,
	})
}
