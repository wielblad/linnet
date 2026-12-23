package meta

import (
	"context"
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
)

// olderRests is how long a conversation is left alone after the first asking in a row that
// failed or brought nothing to show, the second, and so on. The top of a conversation that is
// on the screen asks by itself, so without this pages of nothing would follow without end.
var olderRests = []time.Duration{20 * time.Second, time.Minute, 5 * time.Minute, 15 * time.Minute}

// errOlderRest says that nothing was asked: it is too soon.
var errOlderRest = errors.New("older encrypted messages: resting before the next question")

type olderPace struct {
	mu    sync.Mutex
	pages []time.Time   // of the last hour
	vain  map[int64]int // askings in a row that brought nothing
	until map[int64]time.Time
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

// leave notes how the asking ended: with messages, or in vain.
func (p *olderPace) leave(id int64, now time.Time, vain bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.until == nil {
		p.until, p.vain = map[int64]time.Time{}, map[int64]int{}
	}
	if !vain {
		delete(p.vain, id)
		delete(p.until, id)
		return
	}
	p.until[id] = now.Add(olderRests[min(p.vain[id], len(olderRests)-1)])
	p.vain[id]++
}

// The newest pages are fetched by themselves: when a conversation is opened, when something
// in it is still unread, and for every chat after each return of the connection. A receipt
// that is refused, or a connection that keeps breaking, must not make that go on and on.
const (
	newestThreadRest = 15 * time.Second // between two looks at one conversation
	newestAllRest    = 5 * time.Minute  // between two rounds of all of them
)

type newestPace struct {
	mu      sync.Mutex
	threads map[int64]time.Time
	round   time.Time
	waiting bool
}

// thread reports whether the newest page of a conversation may be asked for now.
func (p *newestPace) thread(id int64, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if last, ok := p.threads[id]; ok && now.Sub(last) < newestThreadRest {
		return false
	}
	if p.threads == nil {
		p.threads = map[int64]time.Time{}
	}
	p.threads[id] = now
	return true
}

// all tells how long to wait before a round of all conversations. It reports false when
// another round is waiting already: that one will bring the same.
func (p *newestPace) all(now time.Time) (time.Duration, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.waiting {
		return 0, false
	}
	wait := time.Duration(0)
	if next := p.round.Add(newestAllRest); !p.round.IsZero() && next.After(now) {
		wait, p.waiting = next.Sub(now), true
	}
	p.round = now.Add(wait)
	return wait, true
}

// waitAll waits for the turn of a round; false when there is to be none.
func (p *newestPace) waitAll(ctx context.Context) bool {
	wait, ok := p.all(time.Now())
	if !ok {
		return false
	}
	if wait == 0 {
		return true
	}
	defer func() {
		p.mu.Lock()
		p.waiting = false
		p.mu.Unlock()
	}()
	select {
	case <-ctx.Done():
		return false
	case <-time.After(wait):
		return true
	}
}
