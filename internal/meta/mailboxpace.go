package meta

// Since December 2026 Messenger no longer sends the messages of conversations that are not
// encrypted over the open connection, only word that something has changed. The library then
// asks for the state of the whole inbox, up to twice a minute for as long as anyone writes.
// Messenger may lock an account that asks too much, so these questions wait for their turn
// here. One that waits is not lost: when it goes, it brings everything that came meanwhile.

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/imroc/req/v3"
	"go.mau.fi/mautrix-meta/pkg/messagix/graphql"
	"go.mau.fi/mautrix-meta/pkg/messagix/httpclient"
)

// mailboxSteps is how far apart the questions are, by how many were asked in the last hour.
// Together they make at most 57 in an hour, and about 40 when it goes on for longer.
var mailboxSteps = []struct {
	below int
	apart time.Duration
}{
	{12, 30 * time.Second},
	{40, time.Minute},
}

const mailboxApartMost = 2 * time.Minute

// Many questions in a row that brought no news mean that something other than messages, or
// the asking itself, keeps calling for them: then they are asked seldom until news comes.
const (
	mailboxVainMax   = 10
	mailboxVainApart = 5 * time.Minute
)

type mailboxPace struct {
	mu    sync.Mutex
	asked []time.Time // of the last hour, the ones still waiting too
	vain  int         // since the last one that brought news
}

// turn takes the next free place and tells when it is.
func (p *mailboxPace) turn(now time.Time) time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	for len(p.asked) > 0 && now.Sub(p.asked[0]) >= time.Hour {
		p.asked = p.asked[1:]
	}
	at := now
	if n := len(p.asked); n > 0 {
		apart := mailboxApartMost
		for _, step := range mailboxSteps {
			if n < step.below {
				apart = step.apart
				break
			}
		}
		if p.vain >= mailboxVainMax {
			apart = mailboxVainApart
		}
		if next := p.asked[n-1].Add(apart); next.After(at) {
			at = next
		}
	}
	p.asked = append(p.asked, at)
	p.vain++
	return at
}

// leave gives back a place whose question was never sent, as when the connection drops while
// it waits. Otherwise a few drops in a row would push the next question many minutes away.
func (p *mailboxPace) leave(at time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if i := slices.IndexFunc(p.asked, at.Equal); i >= 0 {
		p.asked = slices.Delete(p.asked, i, i+1)
		p.vain = max(0, p.vain-1)
	}
}

// news notes that a question brought something new.
func (p *mailboxPace) news() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.vain = 0
}

// Time limits of the library, which does not apply its own once its transport is replaced.
const (
	requestTimeout = 60 * time.Second
	mailboxQuery   = "LSPlatformGraphQLLightspeedRequestQuery"
	uploadHost     = "rupload"
	uploadPath     = "/upload.php"
)

// pacedTransport carries the requests of the library, and holds back the questions about the
// inbox. The first ones, asked before the connection is open, go at once.
type pacedTransport struct {
	next http.RoundTripper
	open atomic.Bool // the connection is being opened, or has been
	pace mailboxPace

	stopped atomic.Bool // Messenger wants the account checked: the inbox is not asked for again
	refused func()      // told once when that happens
}

// InboxRefused reports whether Messenger wants the account checked, see the event of that name.
func (c *Client) InboxRefused() bool { return c.requests.stopped.Load() }

// paceMailbox makes the library send its requests through a pacedTransport.
func paceMailbox(h *httpclient.HTTPClient) *pacedTransport {
	t := &pacedTransport{next: h.HTTP.Transport}
	if own, ok := t.next.(*req.Transport); ok {
		own.SetResponseHeaderTimeout(0) // the limits below take its place
	}
	h.SetTransportOverride(t)
	return t
}

func (t *pacedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	limit := requestTimeout
	inbox := false
	switch {
	case r.Header.Get("x-fb-friendly-name") == graphql.GraphQLDocs[mailboxQuery].FriendlyName:
		limit = httpclient.LightspeedSyncTimeout
		if inbox = t.open.Load(); inbox {
			if t.stopped.Load() {
				return nil, errInboxRefused
			}
			at := t.pace.turn(time.Now())
			if err := sleep(r.Context(), time.Until(at)); err != nil {
				t.pace.leave(at)
				return nil, err
			}
		}
	case strings.HasPrefix(r.URL.Host, uploadHost), strings.HasSuffix(strings.TrimSuffix(r.URL.Path, "/"), uploadPath):
		limit = httpclient.MediaUploadTimeout
	}
	ctx, cancel := context.WithTimeout(r.Context(), limit)
	resp, err := t.next.RoundTrip(r.WithContext(ctx))
	if err != nil || resp.Body == nil {
		cancel()
		return resp, err
	}
	resp.Body = &limitedBody{resp.Body, cancel}
	if inbox && wantsCheck(resp) && t.stopped.CompareAndSwap(false, true) && t.refused != nil {
		t.refused()
	}
	return resp, nil
}

var errInboxRefused = errors.New("the inbox is not asked for: Messenger wants the account checked first")

// wantsCheck reports whether an answer sends to a page where a person has to sign in or
// confirm something. Asking on, as the library would, could only make things worse.
func wantsCheck(resp *http.Response) bool {
	if resp.StatusCode < 300 || resp.StatusCode > 399 {
		return false
	}
	to, err := resp.Location()
	if err != nil {
		return false
	}
	for _, page := range []string{"/checkpoint", "/challenge", "/auth_platform", "/login", "/consent", "/privacy/consent", "/terms/unblock", "/accounts/"} {
		if strings.HasPrefix(to.Path, page) {
			return true
		}
	}
	return false
}

// limitedBody lets the time limit of its request go once it has been read.
type limitedBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *limitedBody) Close() error {
	defer b.cancel()
	return b.ReadCloser.Close()
}

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
