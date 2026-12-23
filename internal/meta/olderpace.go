package meta

import (
	"errors"
	"sync"
	"time"
)

// Older encrypted messages are asked for by scrolling, by the pictures of the panel and by
// the viewer. Messenger may lock an account that asks too much, so however they are called
// for, they all pass here.
const (
	olderPageDelay = time.Second // between two pages, of whichever conversation
	olderHourMax   = 100         // pages in an hour, all conversations together
	olderRestEmpty = 20 * time.Second
)

// olderRestFailed is how long a conversation is left alone after its first failure in a row,
// the second, and so on.
var olderRestFailed = []time.Duration{20 * time.Second, time.Minute, 5 * time.Minute, 15 * time.Minute}

// errOlderRest says that nothing was asked: it is too soon.
var errOlderRest = errors.New("older encrypted messages: resting before the next question")

type olderPace struct {
	mu     sync.Mutex
	pages  []time.Time // of the last hour
	failed map[int64]int
	until  map[int64]time.Time
}

// enter reports whether the conversation may be asked about now.
func (p *olderPace) enter(id int64, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return !now.Before(p.until[id])
}

// page takes the place of one page, and tells how long to wait before asking for it; false
// when the hour is full.
func (p *olderPace) page(now time.Time) (time.Duration, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for len(p.pages) > 0 && now.Sub(p.pages[0]) >= time.Hour {
		p.pages = p.pages[1:]
	}
	if len(p.pages) >= olderHourMax {
		return 0, false
	}
	at := now
	if n := len(p.pages); n > 0 && p.pages[n-1].Add(olderPageDelay).After(at) {
		at = p.pages[n-1].Add(olderPageDelay)
	}
	p.pages = append(p.pages, at)
	return at.Sub(now), true
}

// leave notes how the asking ended: failed, with nothing to show, or with messages.
func (p *olderPace) leave(id int64, now time.Time, failed, empty bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.until == nil {
		p.until, p.failed = map[int64]time.Time{}, map[int64]int{}
	}
	switch {
	case failed:
		n := min(p.failed[id], len(olderRestFailed)-1)
		p.failed[id]++
		p.until[id] = now.Add(olderRestFailed[n])
	case empty:
		p.until[id] = now.Add(olderRestEmpty)
	default:
		delete(p.failed, id)
		delete(p.until, id)
	}
}
