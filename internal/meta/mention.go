package meta

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"go.mau.fi/mautrix-meta/pkg/messagix/socket"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"

	"lazyfmess/internal/store"
)

// Mention is a person named in a message with "@" and the name, so that they are told.
type Mention struct {
	ID   int64
	Name string
}

// SendMentions sends a text message that names people. Encrypted chats carry mentions in
// another way, which the program does not know: there the names go as plain words.
func (c *Client) SendMentions(ctx context.Context, thread store.Thread, text string, replyTo store.Message, people []Mention) (SendResult, error) {
	if len(people) == 0 || table.ThreadType(thread.ThreadType).IsWhatsApp() {
		return c.SendText(ctx, thread, text, replyTo)
	}
	if err := c.waitReady(ctx); err != nil {
		return SendResult{}, err
	}
	text = trimMessage(text)
	if text == "" {
		return SendResult{}, fmt.Errorf("message is empty")
	}
	task := textTask(thread.ID, text, replyTo)
	task.MentionData = FindMentions(text, people).ToData()
	return c.sendLightspeed(ctx, task)
}

// FindMentions finds where a text names the people chosen for it. Places are counted the
// way Messenger counts them, in units of UTF-16. A name that has been changed since it was
// chosen is an ordinary word again. Longer names go first, so that one name beginning like
// another is not taken for it.
func FindMentions(text string, people []Mention) socket.Mentions {
	people = slices.Clone(people)
	slices.SortStableFunc(people, func(a, b Mention) int { return len(b.Name) - len(a.Name) })
	var out socket.Mentions
	for at := 0; at < len(text); {
		if text[at] != '@' || !startsWord(text, at) {
			at++
			continue
		}
		step := 1
		for _, p := range people {
			name := "@" + p.Name
			if p.Name == "" || !strings.HasPrefix(text[at:], name) || !endsWord(text, at+len(name)) {
				continue
			}
			out = append(out, socket.Mention{ID: p.ID, Offset: units(text[:at]), Length: units(name), Type: socket.MentionTypePerson})
			step = len(name)
			break
		}
		at += step
	}
	return out
}

func units(s string) int { return len(utf16.Encode([]rune(s))) }

func startsWord(text string, at int) bool {
	r, _ := utf8.DecodeLastRuneInString(text[:at])
	return at == 0 || !unicode.IsLetter(r) && !unicode.IsDigit(r)
}

func endsWord(text string, at int) bool {
	r, _ := utf8.DecodeRuneInString(text[at:])
	return at == len(text) || !unicode.IsLetter(r) && !unicode.IsDigit(r)
}
