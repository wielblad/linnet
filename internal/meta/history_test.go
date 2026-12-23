package meta

import (
	"errors"
	"testing"

	"go.mau.fi/mautrix-meta/pkg/messagix/securehistory"
)

// A page of older encrypted messages ends the conversation only when the server says so.
// A page that brought nothing to show, with more behind it, is followed at once.
func TestOlderVerdict(t *testing.T) {
	cases := []struct {
		name        string
		more        bool
		next, asked int64
		moved       bool
		verdict     bool
		cursor      int64
		again       bool
	}{
		{"the server has no more", false, 0, 1000, true, false, 0, false},
		{"no more, nothing new either", false, 0, 1000, false, false, 0, false},
		{"older messages arrived", true, 500, 1000, true, true, 500, false},
		{"nothing to show, more behind", true, 500, 1000, false, true, 500, true},
		{"the server stood still, nothing new", true, 1000, 1000, false, true, 999, true},
		{"the server stood still, but messages came", true, 1200, 1000, true, true, 0, false},
		{"no place named for the next page", true, 0, 1000, false, true, 999, true},
	}
	for _, c := range cases {
		verdict, cursor, again := olderVerdict(c.more, c.next, c.asked, c.moved)
		if verdict != c.verdict || cursor != c.cursor || again != c.again {
			t.Errorf("%s: got (%v, %d, %v), want (%v, %d, %v)", c.name, verdict, cursor, again, c.verdict, c.cursor, c.again)
		}
	}
}

// One message that cannot be opened must not take the rest of its page with it.
func TestDecryptPage(t *testing.T) {
	broken := errors.New("broken")
	bad := map[*securehistory.ArchiveMessage]bool{}
	open := func(p *securehistory.MessageRange) ([]*securehistory.DecryptedMessage, error) {
		var out []*securehistory.DecryptedMessage
		for _, m := range p.Messages {
			if bad[m] {
				return nil, broken
			}
			out = append(out, &securehistory.DecryptedMessage{})
		}
		return out, nil
	}
	page := &securehistory.MessageRange{Messages: []*securehistory.ArchiveMessage{{}, {}, {}, {}}}
	for n, want := range []int{4, 3, 2, 1, 0} {
		if n > 0 {
			bad[page.Messages[n-1]] = true
		}
		got, err := decryptPage(page, open)
		if len(got) != want || (err != nil) != (want == 0) {
			t.Errorf("%d broken: %d opened, err %v", n, len(got), err)
		}
	}
	if len(page.Messages) != 4 {
		t.Error("the page itself was changed")
	}
	// The last page of a conversation may hold one message only.
	if got, err := decryptPage(&securehistory.MessageRange{Messages: page.Messages[:1]}, open); len(got) != 0 || err != nil {
		t.Errorf("a single broken message: %d opened, err %v", len(got), err)
	}
}
