package meta

import (
	"testing"
	"time"
)

func TestOlderPace(t *testing.T) {
	now := time.UnixMilli(1_000_000)
	var p olderPace
	for i := range olderHourMax {
		wait, ok := p.page(now)
		if !ok || wait != time.Duration(i)*olderPageDelay {
			t.Fatalf("page %d: wait %v, %v", i, wait, ok)
		}
	}
	if _, ok := p.page(now.Add(30 * time.Minute)); ok {
		t.Error("more pages than an hour may have")
	}
	if _, ok := p.page(now.Add(2 * time.Hour)); !ok {
		t.Error("the next hour is closed too")
	}

	for i, rest := range append(olderRests, olderRests[len(olderRests)-1]) {
		p.leave(1, now, true)
		if p.enter(1, now.Add(rest-1)) || !p.enter(1, now.Add(rest)) {
			t.Errorf("failure %d: not a rest of %v", i+1, rest)
		}
	}
	if !p.enter(2, now) {
		t.Error("another conversation rests too")
	}
	p.leave(1, now, false)
	if !p.enter(1, now) {
		t.Error("a rest after messages came")
	}
	p.leave(1, now, true)
	if !p.enter(1, now.Add(olderRests[0])) {
		t.Error("old failures still count after messages came")
	}
}

func TestNewestPace(t *testing.T) {
	now := time.UnixMilli(1_000_000)
	var p newestPace
	if !p.thread(1, now) || p.thread(1, now.Add(newestThreadRest-1)) || !p.thread(2, now) || !p.thread(1, now.Add(newestThreadRest)) {
		t.Error("one conversation: wrong rests")
	}
	if wait, ok := p.all(now); !ok || wait != 0 {
		t.Errorf("the first round waits %v, %v", wait, ok)
	}
	if wait, ok := p.all(now.Add(time.Minute)); !ok || wait != newestAllRest-time.Minute {
		t.Errorf("the second round waits %v, %v", wait, ok)
	}
	if _, ok := p.all(now.Add(2 * time.Minute)); ok {
		t.Error("a third round beside one that waits")
	}
	p.waiting = false // the second one has had its turn
	if wait, ok := p.all(now.Add(newestAllRest)); !ok || wait != newestAllRest {
		t.Errorf("the round after it waits %v, %v", wait, ok)
	}
}
