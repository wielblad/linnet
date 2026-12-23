package meta

import (
	"slices"
	"sync"
	"time"
)

const (
	// However many conversations are opened one after another, only the last few wait to have
	// their gaps filled; the others are filled when opened again.
	gapMaxWaiting = 4
	// gapHourPages is the most that is asked for in an hour, over all conversations. An account
	// that asks for too much gets locked.
	gapHourPages = 60
	// How long a conversation rests when its gap is still open: after a turn with more left,
	// and after a failure.
	gapRest       = time.Minute
	gapRestFailed = 10 * time.Minute
)

// gapQueue decides whose gap is filled and when: one conversation at a time, the one opened
// last first.
type gapQueue struct {
	mu      sync.Mutex
	current int64
	waiting []int64
	rest    map[int64]time.Time // not before
	pages   []time.Time         // when the pages of the last hour were asked for
}

// enter puts a conversation in the queue. It reports true when nothing is being filled: the
// caller then has to fill it, and go on for as long as next gives another.
func (q *gapQueue) enter(id int64, now time.Time) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if id == q.current || now.Before(q.rest[id]) {
		return false
	}
	if q.current == 0 {
		q.current = id
		return true
	}
	q.waiting = append(slices.DeleteFunc(q.waiting, func(w int64) bool { return w == id }), id)
	q.waiting = q.waiting[max(0, len(q.waiting)-gapMaxWaiting):]
	return false
}

// next ends the turn of the current conversation, which is left alone until the given time,
// and returns the one to fill now, or 0.
func (q *gapQueue) next(until time.Time) int64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.rest == nil {
		q.rest = map[int64]time.Time{}
	}
	q.rest[q.current] = until
	q.current = 0
	if n := len(q.waiting); n > 0 {
		q.current, q.waiting = q.waiting[n-1], q.waiting[:n-1]
	}
	return q.current
}

// page counts one more page asked for; it reports false when there were enough in this hour.
func (q *gapQueue) page(now time.Time) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.pages = slices.DeleteFunc(q.pages, func(at time.Time) bool { return now.Sub(at) >= time.Hour })
	if len(q.pages) >= gapHourPages {
		return false
	}
	q.pages = append(q.pages, now)
	return true
}
