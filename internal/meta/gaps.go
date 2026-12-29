package meta

// Conversations that are not encrypted: what was written while the program was not
// connected. On connecting, Messenger gives the last message of each, not the ones before
// it, and asking for older messages starts from the oldest one stored. So the stretch in
// between is noted as a gap, and filled when the conversation is opened.

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"time"

	"go.mau.fi/mautrix-meta/pkg/messagix/socket"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"

	"lazyfmess/internal/store"
)

const (
	// gapMaxPages is how much of a long gap is filled at one opening; the rest waits for the next.
	gapMaxPages  = 5
	gapPageDelay = time.Second
	gapPageWait  = 10 * time.Second
)

// Known holds the time of the newest message stored for each conversation at some moment.
type Known map[int64]int64

// NewestKnown remembers how far every conversation reaches, before a connection brings
// anything new.
func NewestKnown(ctx context.Context, s *store.Store) (Known, error) {
	newest, err := s.NewestMessages(ctx)
	if err != nil {
		return nil, err
	}
	known := make(Known, len(newest))
	for id, n := range newest {
		known[id] = n.TimestampMS
	}
	return known, nil
}

// NoteGaps notes a gap in every conversation that has moved on since known was taken, and
// returns those conversations.
func NoteGaps(ctx context.Context, s *store.Store, known Known) ([]int64, error) {
	if len(known) == 0 {
		return nil, nil
	}
	newest, err := s.NewestMessages(ctx)
	if err != nil {
		return nil, err
	}
	var noted []int64
	err = s.InTx(ctx, func(s *store.Store) error {
		for id, n := range newest {
			was, ok := known[id]
			if !ok || n.TimestampMS <= was || table.ThreadType(n.ThreadType).IsWhatsApp() {
				continue
			}
			if err := s.AddGap(ctx, store.Gap{ThreadID: id, AfterMS: was, BeforeMS: n.TimestampMS, BeforeID: n.MessageID}); err != nil {
				return err
			}
			noted = append(noted, id)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return noted, nil
}

// Snapshot reports whether the event brings the state of the inbox the library asked for, on
// hearing that something has changed: for every conversation that moved on, its row and its
// last messages, but not the ones before them.
func (e Event) Snapshot() bool {
	return e.Table != nil && len(e.Table.LSDeleteThenInsertThread) > 0 && len(e.Table.GetLSExecuteFirstBlockForSyncTransactionV4()) == 0
}

// Beyond returns the conversations of a snapshot that may be missing messages: those whose
// messages it brought do not reach back to what was known.
func (e Event) Beyond(known Known) Known {
	out := Known{}
	for _, thread := range e.Table.LSDeleteThenInsertThread {
		was, ok := known[thread.ThreadKey]
		if !ok {
			continue
		}
		if page, ok := pageOf(e.Table, thread.ThreadKey); ok && page.at == 0 && page.minMS > 0 && page.minMS <= was {
			continue
		}
		out[thread.ThreadKey] = was
	}
	return out
}

// Reached says how far the conversations of a snapshot are known after it, given how far they
// were before it and are now. Nothing is said beyond the last activity the snapshot knew of:
// what is stored from after it may have come around messages that are still missing.
func (e Event) Reached(before, now Known) Known {
	out := maps.Clone(before)
	for _, thread := range e.Table.LSDeleteThenInsertThread {
		if at, ok := now[thread.ThreadKey]; ok {
			out[thread.ThreadKey] = max(before[thread.ThreadKey], min(at, thread.LastActivityTimestampMs))
		}
	}
	return out
}

// historyPage is what the server says about one page of messages.
type historyPage struct {
	minMS int64
	minID string
	maxMS int64
	more  bool
	at    int64 // when nothing older was found: the time that was asked about
}

// FillGap fetches the messages missing from a conversation that has just been opened. When
// another is being filled it only waits for its turn, and that call takes care of it. After
// each conversation done is told what came of it.
func (c *Client) FillGap(ctx context.Context, s *store.Store, threadID int64, done func(error)) {
	if _, ok, err := s.ThreadGap(ctx, threadID); err != nil || !ok {
		return // nothing to ask for, so nothing to wait for
	}
	if err := c.waitReady(ctx); err != nil || !c.gaps.enter(threadID, time.Now()) {
		return
	}
	for id := threadID; id != 0; {
		err := c.fillThread(ctx, s, id)
		done(err)
		var until time.Time
		if err != nil {
			until = time.Now().Add(gapRestFailed)
		} else if _, open, err := s.ThreadGap(ctx, id); err != nil || open {
			until = time.Now().Add(gapRest)
		}
		id = c.gaps.next(until)
		if id != 0 {
			select {
			case <-ctx.Done(): // the rest fail at once
			case <-time.After(gapPageDelay):
			}
		}
	}
}

func (c *Client) fillThread(ctx context.Context, s *store.Store, threadID int64) error {
	gap, ok, err := s.ThreadGap(ctx, threadID)
	if err != nil || !ok {
		return err
	}
	pages := c.watchPages(threadID)
	defer c.unwatchPages(threadID)
	oldest, err := s.OldestMessage(ctx, threadID)
	if err != nil {
		return err
	}
	floor := min(gap.AfterMS, oldest.Timestamp.UnixMilli())
	return fillGap(ctx, s, gap, gapPageDelay, func(beforeMS int64, beforeID string) (historyPage, error) {
		if err := ctx.Err(); err != nil {
			return historyPage{}, err
		}
		if !c.gaps.page(time.Now()) {
			return historyPage{}, errors.New("fill history gap: enough asked for in this hour")
		}
		return c.fetchPage(ctx, s, threadID, floor, beforeMS, beforeID, pages)
	})
}

// fillGap pages back from the upper end of a gap until it meets what was known before it.
func fillGap(ctx context.Context, s *store.Store, gap store.Gap, delay time.Duration, fetch func(beforeMS int64, beforeID string) (historyPage, error)) error {
	for page := 0; page < gapMaxPages; page++ {
		if page > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(delay):
			}
		}
		got, err := fetch(gap.BeforeMS, gap.BeforeID)
		if err != nil {
			return err // the gap stays, to be tried at the next opening
		}
		if got.minID != "" { // a page that could not be stored must not count as fetched
			if ok, err := s.HasMessage(ctx, got.minID); err != nil {
				return err
			} else if !ok {
				return errors.New("fill history gap: the page was not stored")
			}
		}
		if !got.more || got.minMS <= gap.AfterMS {
			return s.CloseGap(ctx, gap)
		}
		if got.minID == "" || got.minID == gap.BeforeID || got.minMS > gap.BeforeMS {
			return errors.New("fill history gap: the server did not move back")
		}
		if err := s.ShrinkGap(ctx, gap, got.minMS, got.minID); err != nil {
			return err
		}
		gap.BeforeMS, gap.BeforeID = got.minMS, got.minID
	}
	return nil
}

// fetchPage asks for one page of messages older than the given one and stores it. The page
// comes in the answer, or by itself over the connection a moment later.
func (c *Client) fetchPage(ctx context.Context, s *store.Store, threadID, floor, beforeMS int64, beforeID string, pages <-chan historyPage) (historyPage, error) {
	for len(pages) > 0 { // left from the page before
		<-pages
	}
	resp, err := c.mx.ExecuteTasks(ctx, &socket.FetchMessagesTask{
		ThreadKey:            threadID,
		Direction:            0,
		ReferenceTimestampMs: beforeMS,
		ReferenceMessageId:   beforeID,
		SyncGroup:            1,
		Cursor:               c.mx.GetCursor(1),
	})
	if err != nil {
		return historyPage{}, fmt.Errorf("fetch missing messages %d: %w", threadID, err)
	}
	if resp != nil {
		for _, failed := range resp.LSHandleFailedTask {
			if failed != nil {
				return historyPage{}, fmt.Errorf("fetch missing messages %d: %s", threadID, failed.Message)
			}
		}
	}
	if err := ApplyTable(ctx, s, resp); err != nil {
		return historyPage{}, err
	}
	if page, ok := pageOf(resp, threadID); ok && page.answers(floor, beforeMS) {
		return page, nil
	}
	timeout := time.NewTimer(gapPageWait)
	defer timeout.Stop()
	for {
		select {
		case <-ctx.Done():
			return historyPage{}, ctx.Err()
		case <-timeout.C:
			return historyPage{}, fmt.Errorf("fetch missing messages %d: no page came", threadID)
		case page := <-pages:
			if page.answers(floor, beforeMS) {
				return page, nil
			}
		}
	}
}

// answers reports whether a page is the one asked for: it ends where the question began, and
// not below floor, the oldest message stored when the filling began. The reader scrolling
// back at the same time brings pages from before that one, and none of those must pass for
// the end of the gap. A page may well lie below the gap: then the gap was empty.
func (p historyPage) answers(floor, beforeMS int64) bool {
	if p.at != 0 {
		return p.at == beforeMS
	}
	return p.maxMS <= beforeMS && p.maxMS >= floor && (p.minMS < beforeMS || !p.more)
}

// pageOf finds what a table says about a page of one conversation.
func pageOf(tbl *table.LSTable, threadID int64) (historyPage, bool) {
	if tbl == nil {
		return historyPage{}, false
	}
	for _, r := range tbl.LSInsertNewMessageRange {
		if r != nil && r.ThreadKey == threadID {
			return historyPage{minMS: r.MinTimestampMs, minID: r.MinMessageId, maxMS: r.MaxTimestampMs, more: r.HasMoreBefore}, true
		}
	}
	for _, r := range tbl.LSUpdateExistingMessageRange { // nothing older was found
		if r != nil && r.ThreadKey == threadID {
			return historyPage{at: r.TimestampMS}, true
		}
	}
	return historyPage{}, false
}

func (c *Client) watchPages(threadID int64) <-chan historyPage {
	c.pagesMu.Lock()
	defer c.pagesMu.Unlock()
	if c.pages == nil {
		c.pages = map[int64]chan historyPage{}
	}
	ch := make(chan historyPage, 8)
	c.pages[threadID] = ch
	return ch
}

func (c *Client) unwatchPages(threadID int64) {
	c.pagesMu.Lock()
	defer c.pagesMu.Unlock()
	delete(c.pages, threadID)
}

type storedKey struct{}

func whenStored(ctx context.Context, then func()) context.Context {
	return context.WithValue(ctx, storedKey{}, then)
}

// Stored is called by the event handler, with the context it was given, once what the event
// brought is kept. A page that failed to be stored must not count as fetched.
func Stored(ctx context.Context) {
	if then, ok := ctx.Value(storedKey{}).(func()); ok {
		then()
	}
}

// tellPages passes on the pages of a table that came by itself, once it has been stored.
func (c *Client) tellPages(tbl *table.LSTable) {
	c.pagesMu.Lock()
	defer c.pagesMu.Unlock()
	for id, ch := range c.pages {
		if page, ok := pageOf(tbl, id); ok {
			select {
			case ch <- page:
			default:
			}
		}
	}
}
