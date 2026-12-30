package meta

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"go.mau.fi/mautrix-meta/pkg/messagix/graphql"

	"lazyfmess/internal/session"
)

// However long someone goes on writing, the inbox is asked for only so often.
func TestMailboxPace(t *testing.T) {
	t.Parallel()
	start := time.Unix(1_700_000_000, 0)
	var p mailboxPace
	var asked []time.Time
	for now := start; now.Before(start.Add(6 * time.Hour)); {
		wait := p.turn(now).Sub(now)
		if wait < 0 || wait > mailboxApartMost {
			t.Fatalf("question %d has to wait %v", len(asked), wait)
		}
		now = now.Add(wait)
		asked = append(asked, now)
		p.news()
		now = now.Add(time.Second) // the next one is wanted at once
	}
	if !asked[0].Equal(start) {
		t.Error("the first question had to wait")
	}
	most := 0
	for i, from := range asked {
		n := 0
		for _, at := range asked[i:] {
			if at.Sub(from) < time.Hour {
				n++
			}
		}
		most = max(most, n)
	}
	if most > 57 {
		t.Errorf("%d questions in an hour", most)
	}
	if n := len(asked); n > 6*50 {
		t.Errorf("%d questions in six hours", n)
	}
	quiet := asked[len(asked)-1].Add(2 * time.Hour)
	if at := p.turn(quiet); !at.Equal(quiet) {
		t.Errorf("after a quiet time the question waits %v", at.Sub(quiet))
	}
}

// Questions that bring nothing, one after another, must not go on at that pace day and night.
func TestMailboxPaceInVain(t *testing.T) {
	t.Parallel()
	var p mailboxPace
	now := time.Unix(1_700_000_000, 0)
	for range mailboxVainMax {
		now = p.turn(now)
	}
	if at := p.turn(now); at.Sub(now) != mailboxVainApart {
		t.Errorf("in vain: waits %v", at.Sub(now))
	} else {
		now = at
	}
	p.news()
	if at := p.turn(now); at.Sub(now) > mailboxApartMost {
		t.Errorf("after news: waits %v", at.Sub(now))
	}
}

// Sent to a page where the account has to be checked, the program stops asking, says so once,
// and leaves its other requests alone.
func TestInboxRefused(t *testing.T) {
	t.Parallel()
	for path, stops := range map[string]bool{"/checkpoint/1/": true, "/login.php?next=x": true, "/consent/": true, "/api/graphql/": false} {
		sent, told := 0, 0
		tr := &pacedTransport{refused: func() { told++ }, next: roundTrip(func(r *http.Request) (*http.Response, error) {
			sent++
			return &http.Response{StatusCode: 302, Header: http.Header{"Location": {path}}, Body: http.NoBody, Request: r}, nil
		})}
		tr.open.Store(true)
		r, _ := http.NewRequest(http.MethodPost, "https://www.messenger.com/api/graphql/", nil)
		if _, err := tr.RoundTrip(r); err != nil || tr.stopped.Load() {
			t.Errorf("%s: another request: %v, stopped %v", path, err, tr.stopped.Load())
		}
		r.Header.Set("x-fb-friendly-name", mailboxQuery)
		_, _ = tr.RoundTrip(r)
		if tr.stopped.Load() != stops {
			t.Errorf("%s: stopped %v", path, tr.stopped.Load())
		}
		if stops {
			if _, err := tr.RoundTrip(r); !errors.Is(err, errInboxRefused) || sent != 2 || told != 1 {
				t.Errorf("%s: %v, sent %d, told %d", path, err, sent, told)
			}
		}
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type fakeTransport struct{ sent int }

func (f *fakeTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	f.sent++
	if _, ok := r.Context().Deadline(); !ok {
		return nil, errors.New("no time limit")
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("answer")), Request: r}, nil
}

// Only questions about the inbox wait, only once the connection is open, and one that waits
// ends with its context, without having been sent.
func TestPacedTransport(t *testing.T) {
	t.Parallel()
	next := &fakeTransport{}
	tr := &pacedTransport{next: next}
	ask := func(name string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		r, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://www.messenger.com/api/graphql/", nil)
		r.Header.Set("x-fb-friendly-name", name)
		resp, err := tr.RoundTrip(r)
		if err != nil {
			return err
		}
		body, err := io.ReadAll(resp.Body)
		if string(body) != "answer" {
			t.Errorf("answer %q", body)
		}
		return errors.Join(err, resp.Body.Close())
	}
	inbox := graphql.GraphQLDocs[mailboxQuery].FriendlyName
	if inbox == "" {
		t.Fatal("the library no longer has the question about the inbox")
	}
	for range 3 { // signing in asks several times in a row
		if err := ask(inbox); err != nil {
			t.Fatal(err)
		}
	}
	tr.open.Store(true)
	if err := ask(inbox); err != nil {
		t.Fatal(err)
	}
	sent := next.sent
	if err := ask(inbox); !errors.Is(err, context.DeadlineExceeded) || next.sent != sent {
		t.Errorf("a second question right after the first: %v, sent %d", err, next.sent-sent)
	}
	if n := len(tr.pace.asked); n != 1 {
		t.Errorf("the question that was never sent keeps its place: %d", n)
	}
	if err := ask("SomethingElse"); err != nil {
		t.Errorf("another request was held back: %v", err)
	}
}

// The library really does send its requests through the transport.
func TestClientIsPaced(t *testing.T) {
	t.Parallel()
	c, err := New(&session.Cookies{Platform: "messenger", Values: map[string]string{"c_user": "1", "xs": "x", "datr": "d"}}, t.TempDir(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	next := &fakeTransport{}
	c.requests.next = next
	_, _, _ = c.mx.GetHTTP().MakeRequestOnce(context.Background(), "https://www.messenger.com/", http.MethodGet, http.Header{}, nil, "")
	if next.sent != 1 {
		t.Errorf("%d requests came through", next.sent)
	}
}
