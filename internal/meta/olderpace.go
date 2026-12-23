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
