package meta

// Since December 2026 Messenger no longer sends the messages of conversations that are not
// encrypted over the open connection, only word that something has changed. The library then
// asks for the state of the whole inbox, up to twice a minute for as long as anyone writes.
// Messenger may lock an account that asks too much, so these questions wait for their turn
// here. One that waits is not lost: when it goes, it brings everything that came meanwhile.

import (
	"context"
	"io"
	"net/http"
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

type mailboxPace struct {
	mu    sync.Mutex
	asked []time.Time // of the last hour, the ones still waiting too
}

// turn takes the next free place and tells how long to wait for it.
func (p *mailboxPace) turn(now time.Time) time.Duration {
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
		if next := p.asked[n-1].Add(apart); next.After(at) {
			at = next
		}
	}
	p.asked = append(p.asked, at)
	return at.Sub(now)
}

// Time limits of the library, which does not apply its own once its transport is replaced.
const (
	requestTimeout = 60 * time.Second
	mailboxQuery   = "LSPlatformGraphQLLightspeedRequestQuery"
	uploadHost     = "rupload"
)

// pacedTransport carries the requests of the library, and holds back the questions about the
// inbox. The first ones, asked before the connection is open, go at once.
type pacedTransport struct {
	next http.RoundTripper
	open atomic.Bool // the connection has been opened
	pace mailboxPace
}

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
	switch {
	case r.Header.Get("x-fb-friendly-name") == graphql.GraphQLDocs[mailboxQuery].FriendlyName:
		limit = httpclient.LightspeedSyncTimeout
		if t.open.Load() {
			if err := sleep(r.Context(), t.pace.turn(time.Now())); err != nil {
				return nil, err
			}
		}
	case strings.HasPrefix(r.URL.Host, uploadHost):
		limit = httpclient.MediaUploadTimeout
	}
	ctx, cancel := context.WithTimeout(r.Context(), limit)
	resp, err := t.next.RoundTrip(r.WithContext(ctx))
	if err != nil || resp.Body == nil {
		cancel()
		return resp, err
	}
	resp.Body = &limitedBody{resp.Body, cancel}
	return resp, nil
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
