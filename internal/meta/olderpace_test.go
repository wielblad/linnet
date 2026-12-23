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
