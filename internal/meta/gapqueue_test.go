package meta

import (
	"testing"
	"time"
)

func TestGapQueue(t *testing.T) {
	t.Parallel()
	var q gapQueue
	now := time.UnixMilli(1_700_000_000_000)
	if !q.enter(1, now) {
		t.Fatal("the first does not start")
	}
	for _, id := range []int64{1, 2, 3, 4, 5, 6, 3} { // the current one again, too many, one twice
		if q.enter(id, now) {
			t.Fatalf("%d started beside another", id)
		}
	}
	var order []int64
	for id := q.next(now.Add(gapRest)); id != 0; id = q.next(time.Time{}) {
		order = append(order, id)
	}
	if want := []int64{3, 6, 5, 4}; len(order) != 4 || order[0] != want[0] || order[1] != want[1] || order[2] != want[2] || order[3] != want[3] {
		t.Errorf("order %v", order)
	}
	if q.enter(1, now.Add(gapRest/2)) {
		t.Error("asked again while resting")
	}
	if !q.enter(1, now.Add(gapRest)) {
		t.Error("not asked after the rest")
	}
}

func TestGapPagesPerHour(t *testing.T) {
	t.Parallel()
	var q gapQueue
	now := time.UnixMilli(1_700_000_000_000)
	for i := range gapHourPages {
		if !q.page(now.Add(time.Duration(i) * time.Second)) {
			t.Fatalf("page %d refused", i)
		}
	}
	if q.page(now.Add(59 * time.Minute)) {
		t.Error("too many in an hour")
	}
	if !q.page(now.Add(time.Hour)) {
		t.Error("refused after an hour")
	}
}
