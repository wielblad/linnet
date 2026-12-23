//go:build windows

package main

import (
	"errors"
	"time"

	"github.com/rs/zerolog/log"

	"lazyfmess/internal/meta"
	"lazyfmess/internal/store"
)

// refused reports whether Messenger has already said no to marking the conversation read as
// it stands now. It is asked again once there is a newer message.
func (b *backend) refused(t store.Thread) bool {
	at, ok := b.refusedRead.Load(t.ID)
	return ok && at == t.UpdatedAt.UnixMilli()
}

// markReadAgain are the waits before asking again when marking read failed on the way.
var markReadAgain = []time.Duration{5 * time.Second, 30 * time.Second}

// markRead marks the conversation read as it stands now. A failure on the way is tried again
// a few times, a refusal is not. A message that comes meanwhile ends it: whether that one
// was seen is not known here.
func (b *backend) markRead(client *meta.Client, id int64) {
	var seen time.Time
	for try := 0; ; try++ {
		fresh, err := b.db.GetThread(b.ctx, id)
		if err != nil || b.refused(fresh) || (try > 0 && !fresh.UpdatedAt.Equal(seen)) {
			return
		}
		seen = fresh.UpdatedAt
		if err = client.MarkRead(b.ctx, b.db, fresh); err == nil {
			return
		}
		log.Warn().Err(err).Msg("mark read")
		if errors.Is(err, meta.ErrRefused) {
			b.refusedRead.Store(fresh.ID, fresh.UpdatedAt.UnixMilli())
			return
		}
		if try == len(markReadAgain) {
			return
		}
		b.requestRefresh()
		select {
		case <-b.ctx.Done():
			return
		case <-time.After(markReadAgain[try]):
		}
		if b.current() != client {
			return // logged in again since: a new connection asks for itself
		}
	}
}
