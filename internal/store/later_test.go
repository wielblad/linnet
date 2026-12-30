package store

import (
	"testing"
	"time"
)

// A message read by its whole-second time is not new again when the list of conversations
// gives the same message to the millisecond.
func TestLater(t *testing.T) {
	for _, c := range []struct {
		at, than int64
		want     bool
	}{
		{5432, 5000, false},
		{5000, 5000, false},
		{6000, 5000, true},
		{6001, 5000, true},
		{4999, 5000, false},
		{5433, 5432, true}, // both exact
		{5000, 5432, false},
		{1700000000000, 0, true}, // never read
	} {
		if got := Later(c.at, c.than); got != c.want {
			t.Errorf("Later(%d, %d) = %v, want %v", c.at, c.than, got, c.want)
		}
	}
	read := Thread{UpdatedAt: time.UnixMilli(1700000005432), LastRead: time.UnixMilli(1700000005000)}
	if read.Unread() {
		t.Error("a conversation read to its whole second counts as unread")
	}
}
