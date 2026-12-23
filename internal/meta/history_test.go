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

// One message that cannot be opened must not take the rest of its page with it, and a
// missing key is told apart from a broken message.
func TestDecryptPage(t *testing.T) {
	bad := map[*securehistory.ArchiveMessage]error{}
	open := func(p *securehistory.MessageRange) ([]*securehistory.DecryptedMessage, error) {
		var out []*securehistory.DecryptedMessage
		for _, m := range p.Messages {
			if bad[m] != nil {
				return nil, bad[m]
			}
			out = append(out, &securehistory.DecryptedMessage{})
		}
		return out, nil
	}
	page := &securehistory.MessageRange{Messages: []*securehistory.ArchiveMessage{{}, {}, {}}}
	check := func(what string, want int, noKey bool) {
		t.Helper()
		got, err := decryptPage(page, open)
		if len(got) != want || (err != nil) != noKey {
			t.Errorf("%s: %d opened, err %v", what, len(got), err)
		}
	}
	check("whole", 3, false)
	bad[page.Messages[0]] = errors.New("invalid Messenger Minos message: broken")
	check("one broken", 2, false)
	bad[page.Messages[1]] = errors.New("missing Messenger archive message epoch")
	check("one broken, one without its period", 1, true)
	bad[page.Messages[1]] = errors.New("missing or mismatched Messenger Minos message key")
	check("one broken, one without its key", 1, true)
	bad[page.Messages[1]], bad[page.Messages[2]] = bad[page.Messages[0]], bad[page.Messages[0]]
	check("all broken", 0, false)
	bad[page.Messages[1]] = errors.New("invalid Minos signing key or signature")
	check("broken, though it speaks of a key", 0, false)
	var c Client
	if c.olderKeyTry(1, 500) != 1 || c.olderKeyTry(1, 500) != 2 || c.olderKeyTry(1, 400) != 1 {
		t.Error("another page does not get attempts of its own")
	}
	if len(page.Messages) != 3 {
		t.Error("the page itself was changed")
	}
}
