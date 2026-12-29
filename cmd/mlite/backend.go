//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	signallog "go.mau.fi/libsignal/logger"

	"lazyfmess/internal/meta"
	"lazyfmess/internal/session"
	"lazyfmess/internal/store"
)

type quietSignalLog struct{}

func (quietSignalLog) Debug(string, string)   {}
func (quietSignalLog) Info(string, string)    {}
func (quietSignalLog) Warning(string, string) {}
func (quietSignalLog) Error(caller, message string) {
	log.Error().Str("caller", caller).Msg(message)
}
func (quietSignalLog) Configure(string) {}

type backend struct {
	ctx    context.Context
	cancel context.CancelFunc
	dir    string
	db     *store.Store
	logW   io.Writer
	logF   *os.File

	mu     sync.Mutex
	client *meta.Client
	// unsentTo keeps who a message that failed was to tell, for sending it again.
	unsentTo map[string][]meta.Mention
	status   string
	// note is a short message shown instead of the connection state until noteUntil.
	note      string
	noteUntil time.Time

	people    []meta.Person
	peopleFor string
	searching string

	hwnd           atomic.Uintptr
	selfOverride   int64
	noRead         bool // never tell Messenger that something was read (for checks)
	refreshPending atomic.Bool
	refusedRead    sync.Map    // by conversation, the time of its newest message when marking it read was refused
	mediaRetry     atomic.Bool // pictures that failed may be tried again (the connection came back)
	here           atomic.Bool // something of the program is on the screen: encrypted chats are told
	armed          atomic.Bool

	noteMu sync.Mutex   // one look for gaps at a time
	drops  atomic.Int32 // how many times the connection was lost
	gapMu  sync.Mutex
	known  meta.Known // how far the conversations reached before the connection
	seen   meta.Known // how far they reached at the last snapshot of the inbox; under noteMu

	done chan struct{}
}

func newBackend(dir string) (*backend, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	f, err := os.OpenFile(filepath.Join(dir, logName), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open log file: %w", err)
	}
	zerolog.SetGlobalLevel(zerolog.WarnLevel)
	log.Logger = zerolog.New(f).With().Timestamp().Logger()
	var sl signallog.Loggable = quietSignalLog{}
	signallog.Setup(&sl)

	ctx, cancel := context.WithCancel(context.Background())
	db, err := store.Open(ctx, dir)
	if err != nil {
		cancel()
		f.Close()
		return nil, err
	}
	_ = db.RepairThreadActivity(ctx)
	return &backend{ctx: ctx, cancel: cancel, dir: dir, db: db, logW: f, logF: f, done: make(chan struct{}), status: "Uruchamianie…"}, nil
}

func (b *backend) start(hwnd uintptr) {
	b.hwnd.Store(hwnd)
	go func() {
		defer close(b.done)
		b.run()
	}()
}

func (b *backend) stop() {
	b.cancel()
	select {
	case <-b.done:
	case <-time.After(5 * time.Second):
	}
	b.mu.Lock()
	client := b.client
	b.client = nil
	b.mu.Unlock()
	if client != nil {
		client.Disconnect()
	}
	b.db.Close()
	b.logF.Close()
}

// historyChecks carries the answer of offerHistory to the window: "" when the PIN is what
// is needed next, otherwise what to say instead.
var historyChecks = make(chan string, 1)

// offerHistory asks Meta whether this account keeps a history backup at all. It runs only
// when the person asks for it from the settings, never by itself: registering a device for
// that history moments after a fresh sign-in has had an account locked by Meta as a
// break-in attempt.
func (b *backend) offerHistory() {
	msg := ""
	client := b.current()
	switch {
	case client == nil:
		msg = "Program nie jest połączony z Messengerem."
	default:
		need, err := client.NeedsHistoryPIN(b.ctx)
		switch {
		case err != nil:
			log.Warn().Err(err).Msg("check history backup")
			msg = "Nie można sprawdzić kopii historii: " + err.Error()
		case !need:
			msg = "To konto nie ma kopii historii chronionej PIN-em, więc nie ma czego wczytać."
		}
	}
	select {
	case historyChecks <- msg:
	default:
	}
	if h := b.hwnd.Load(); h != 0 {
		postMsg(h, wmAppHistory, 0, 0)
	}
}

// unlockHistory hands Messenger's PIN over once, to fetch the key to the stored history. The
// PIN goes to Meta and is kept nowhere on this computer.
func (b *backend) unlockHistory(pin string) {
	client := b.current()
	if client == nil || pin == "" {
		return
	}
	go func() {
		if err := client.UnlockHistory(b.ctx, pin); err != nil {
			log.Warn().Err(err).Msg("unlock history")
			b.notice("Nie udało się odblokować historii. Sprawdź PIN i spróbuj jeszcze raz.")
			return
		}
		b.notice("Historia odblokowana. Pobieram starsze wiadomości…")
		if err := client.SyncRecentEncrypted(b.ctx, b.db); err != nil {
			log.Warn().Err(err).Msg("sync recent encrypted after unlock")
		}
		_ = b.db.RepairThreadActivity(b.ctx)
		b.requestRefresh()
	}()
}

// signOut ends the connection but leaves the program running, so that the sign-in screen can
// come next. The conversations already on this computer stay where they are.
func (b *backend) signOut() {
	b.mu.Lock()
	client := b.client
	b.client = nil
	b.mu.Unlock()
	if client != nil {
		client.Disconnect()
	}
	b.armed.Store(false)
	b.setStatus("Wymagane logowanie")
}

func (b *backend) setStatus(s string) {
	b.mu.Lock()
	b.status = s
	b.mu.Unlock()
	if h := b.hwnd.Load(); h != 0 {
		postMsg(h, wmAppStatus, 0, 0)
	}
}

// askLogin tells the window to show the sign-in screen.
func (b *backend) askLogin(expired bool) {
	if h := b.hwnd.Load(); h != 0 {
		reason := uintptr(0)
		if expired {
			reason = loginExpired
		}
		postMsg(h, wmAppLogin, reason, 0)
	}
}

// setConnected says that the program is connected, or that it is and yet misses messages.
func (b *backend) setConnected() {
	if client := b.current(); client != nil && client.InboxRefused() {
		b.setStatus("Messenger wymaga sprawdzenia konta")
		return
	}
	b.setStatus("Połączono")
}

// notice shows a message about one failed action for a few seconds.
func (b *backend) notice(s string) {
	b.mu.Lock()
	b.note, b.noteUntil = s, time.Now().Add(8*time.Second)
	b.mu.Unlock()
	if h := b.hwnd.Load(); h != 0 {
		postMsg(h, wmAppStatus, 0, 0)
	}
}

// act runs one action on the connection in the background and reports a failure as a notice.
func (b *backend) act(failed string, fn func(c *meta.Client) error) bool {
	client := b.current()
	if client == nil {
		b.notice(failed + ": brak połączenia.")
		return false
	}
	go func() {
		if err := fn(client); err != nil {
			log.Warn().Err(err).Msg(failed)
			b.notice(failed + ": " + err.Error())
		}
		b.requestRefresh()
	}()
	return true
}

// react sets the account's reaction on a message; an empty emoji takes it back.
func (b *backend) react(thread store.Thread, m store.Message, emoji string) bool {
	return b.act("Nie udało się zmienić reakcji", func(c *meta.Client) error { return c.React(b.ctx, b.db, thread, m, emoji) })
}

func (b *backend) edit(thread store.Thread, m store.Message, text string) bool {
	return b.act("Nie udało się zmienić wiadomości", func(c *meta.Client) error { return c.Edit(b.ctx, b.db, thread, m, text) })
}

// unsend removes a message for everyone in the conversation.
func (b *backend) unsend(thread store.Thread, m store.Message) bool {
	return b.act("Nie udało się usunąć wiadomości", func(c *meta.Client) error { return c.Unsend(b.ctx, b.db, thread, m) })
}

// fetchEncrypted downloads and decrypts an attachment of an encrypted chat into a file.
func (b *backend) fetchEncrypted(ref, path string) error {
	client := b.current()
	if client == nil {
		return errors.New("no connection")
	}
	ctx, cancel := context.WithTimeout(b.ctx, 60*time.Second)
	defer cancel()
	data, err := client.DownloadEncryptedMedia(ctx, ref)
	if err != nil {
		log.Warn().Err(err).Msg("encrypted media")
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// dropLocal discards a message that never left this computer.
func (b *backend) dropLocal(m store.Message) {
	_ = b.db.DeleteMessage(b.ctx, m.ID)
	b.requestRefresh()
}

func (b *backend) getStatus() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.note != "" && time.Now().Before(b.noteUntil) {
		return b.note
	}
	return b.status
}

func (b *backend) requestRefresh() {
	if b.refreshPending.CompareAndSwap(false, true) {
		if h := b.hwnd.Load(); h != 0 {
			postMsg(h, wmAppRefresh, 0, 0)
		}
	}
}

func (b *backend) current() *meta.Client {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.client
}

func (b *backend) accountID() int64 {
	if c := b.current(); c != nil {
		return c.AccountID()
	}
	return b.selfOverride
}

// retry sends a failed message again and drops the failed copy.
func (b *backend) retry(thread store.Thread, m store.Message) {
	_ = b.db.DeleteMessage(b.ctx, m.ID)
	b.mu.Lock()
	people := b.unsentTo[m.ID]
	delete(b.unsentTo, m.ID)
	b.mu.Unlock()
	b.sendSized(thread, m.Text, store.Message{ID: m.ReplyToID, Text: m.ReplyText, SenderID: m.ReplySenderID}, 0, people...)
}

func (b *backend) run() {
	// Signing in again (after signing out, or after the session expired) starts this over.
	// Whatever was connected before has to go first: two clients on one account throw each
	// other's connection off, and the older one writes to a database it has already closed.
	if old := b.current(); old != nil {
		b.mu.Lock()
		b.client = nil
		b.mu.Unlock()
		b.armed.Store(false)
		old.Disconnect()
	}
	creds, err := session.LoadCookies(b.dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		b.setStatus("Wymagane logowanie")
		b.askLogin(false)
		return
	case err != nil:
		b.setStatus("Nie można odczytać sesji: " + err.Error())
		return
	}
	client, err := meta.New(creds, b.dir, b.logW, b.onEvent)
	if err != nil {
		b.setStatus("Sesja nie nadaje się do użycia: " + err.Error())
		return
	}
	b.mu.Lock()
	b.client = client
	b.mu.Unlock()
	_ = client.SetPresence(b.ctx, b.here.Load()) // remembered now, said once connected

	b.noteMu.Lock()
	b.seen = nil
	b.noteMu.Unlock()
	b.rememberKnown() // before the connection brings the last message of each conversation
	b.setStatus("Łączenie z Messengerem…")
	if err := client.Connect(b.ctx); err != nil {
		if meta.IsLoggedOut(err) {
			b.setStatus("Sesja wygasła")
			b.askLogin(true)
		} else {
			b.setStatus("Błąd połączenia: " + err.Error())
		}
		log.Error().Err(err).Msg("connect")
		return
	}
	if err := meta.ApplyTable(b.ctx, b.db, client.InitialTable()); err != nil {
		log.Error().Err(err).Msg("apply initial table")
	}
	// First how far everything reaches, then the gaps: what comes in between is noted twice
	// rather than not at all.
	b.noteMu.Lock()
	seen, err := meta.NewestKnown(b.ctx, b.db)
	if err != nil {
		log.Warn().Err(err).Msg("remember known messages")
	}
	b.noteGapsLocked(false)
	b.seen = seen
	b.noteMu.Unlock()
	b.requestRefresh()
	b.setStatus("Połączono · synchronizacja rozmów…")
	drops := b.drops.Load()
	err = client.SyncInboxThreads(b.ctx, b.db)
	if err != nil {
		log.Error().Err(err).Msg("sync inbox")
	}
	// Not whole, or broken off meanwhile: what was known is kept for the next connection.
	b.noteGaps(err == nil && drops == b.drops.Load())
	_ = b.db.RepairThreadActivity(b.ctx)
	b.armed.Store(true)
	b.requestRefresh()
	b.setConnected()
	// Encrypted chats: the server does not know their last message, so fetch the newest
	// page of each in the background and let the list reorder itself.
	if err := client.SyncRecentEncrypted(b.ctx, b.db); err != nil {
		log.Warn().Err(err).Msg("sync recent encrypted")
	}
	_ = b.db.RepairThreadActivity(b.ctx)
	b.requestRefresh()
	debug.FreeOSMemory() // the first synchronisation is over; hand its working memory back
}

func (b *backend) onEvent(ctx context.Context, evt meta.Event) {
	// Someone writing: the heads on the desktop show it. One's own typing is not news.
	typing, err := meta.TypingFromEvent(ctx, b.db, evt)
	if err != nil && typingDebug {
		log.Warn().Err(err).Str("source", evt.Type).Msg("typing: not understood")
	}
	if h := b.hwnd.Load(); h != 0 && err == nil {
		for _, t := range typing {
			own := t.SenderID == b.accountID()
			if typingDebug && !t.Ended { // no names and no numbers of people: only what kind of news it was
				log.Warn().Str("source", evt.Type).Bool("known", t.ThreadID != 0).Bool("own", own).Bool("writing", t.Active).Msg("typing")
			}
			if own || t.ThreadID == 0 {
				continue
			}
			if typingNote(t) {
				postMsg(h, wmAppTyping, 0, 0)
			}
		}
	}
	switch {
	case evt.Type == "permanent_error" && meta.IsLoggedOut(evt.Err):
		b.setStatus("Sesja wygasła")
		b.askLogin(true)
		return
	case evt.Type == "permanent_error" && evt.Err != nil:
		b.setStatus("Błąd: " + evt.Err.Error())
	case evt.Type == meta.InboxRefused:
		log.Error().Msg("inbox refused: the account has to be checked")
		b.setConnected()
		b.notice("Messenger wymaga sprawdzenia konta. Otwórz Messengera w przeglądarce i zrób, o co prosi, a potem uruchom Linneta ponownie. Do tego czasu nowe wiadomości z rozmów bez szyfrowania nie będą przychodzić.")
		return
	case evt.Type == "transient_disconnect":
		b.setStatus("Rozłączono, ponawiam…")
		b.drops.Add(1)
		b.rememberKnown()
	case evt.Type == "e2ee_connected":
		// Encrypted chats are back after a break: catch up on what arrived meanwhile and let
		// pictures that could not be fetched be tried again.
		log.Warn().Msg("encrypted chats reconnected")
		b.mediaRetry.Store(true)
		if client := b.current(); client != nil {
			go func() {
				if err := client.SyncRecentEncrypted(b.ctx, b.db); err != nil {
					log.Warn().Err(err).Msg("catch up after reconnect")
				}
				b.requestRefresh()
			}()
		}
		b.requestRefresh()
		return
	case evt.Type == "reconnected" || evt.Type == "connected":
		if b.armed.Load() {
			b.setConnected()
		}
		if evt.Type == "reconnected" { // what was read while the connection was down is told now
			b.mediaRetry.Store(true)
			b.requestRefresh()
		}
	}
	if evt.Type == "reconnected" {
		// This comes for the first connection too, before the start has brought the last
		// messages: what was known has to be kept until then.
		b.noteGaps(b.armed.Load())
	}
	if evt.Snapshot() {
		b.beforeSnapshot()
	}
	changed, err := meta.ApplyEvent(ctx, b.db, evt)
	if err != nil {
		log.Error().Err(err).Str("event", evt.Type).Msg("apply event")
		return
	}
	meta.Stored(ctx)
	if evt.Snapshot() {
		b.noteSnapshot(evt)
	}
	if changed {
		b.requestRefresh()
	}
}

// rememberKnown notes how far every conversation reaches at this moment. What is remembered
// already stays: a connection may bring messages and drop again before they were looked at.
func (b *backend) rememberKnown() {
	known, err := meta.NewestKnown(b.ctx, b.db)
	if err != nil {
		log.Warn().Err(err).Msg("remember known messages")
		return
	}
	b.gapMu.Lock()
	defer b.gapMu.Unlock()
	maps.Copy(known, b.known)
	b.known = known
}

// noteGaps notes the conversations that moved on while the program was not connected. With
// done the connection is complete, and what was remembered before it is let go.
func (b *backend) noteGaps(done bool) {
	b.noteMu.Lock()
	defer b.noteMu.Unlock()
	b.noteGapsLocked(done)
}

func (b *backend) noteGapsLocked(done bool) {
	b.gapMu.Lock()
	known := maps.Clone(b.known)
	b.gapMu.Unlock()
	noted, err := meta.NoteGaps(b.ctx, b.db, known)
	if err != nil { // remembered still, for the next time
		log.Warn().Err(err).Msg("note history gaps")
		return
	}
	b.gapMu.Lock()
	for _, id := range noted {
		delete(b.known, id)
	}
	if done {
		b.known = nil
	}
	b.gapMu.Unlock()
	b.tellGaps(noted)
}

// tellGaps has the conversations on the screen filled at once.
func (b *backend) tellGaps(noted []int64) {
	if h := b.hwnd.Load(); h != 0 && len(noted) > 0 {
		postMsg(h, wmAppGaps, 0, 0)
	}
}

// beforeSnapshot remembers how far the conversations reach that were not known at the start,
// such as those of the later pages of the list: a snapshot about to be stored may leave out
// messages of theirs too.
func (b *backend) beforeSnapshot() {
	b.noteMu.Lock()
	defer b.noteMu.Unlock()
	if b.seen == nil {
		return
	}
	now, err := meta.NewestKnown(b.ctx, b.db)
	if err != nil {
		log.Warn().Err(err).Msg("remember known messages")
		return
	}
	maps.Copy(now, b.seen) // what is remembered already stays
	b.seen = now
}

// noteSnapshot notes what a snapshot of the inbox, already stored, has left out. It looks
// from the snapshot before and not from the newest message stored: that may be one's own,
// written after a message of someone else that has not come yet.
func (b *backend) noteSnapshot(evt meta.Event) {
	b.noteMu.Lock()
	defer b.noteMu.Unlock()
	if b.seen == nil {
		return // still starting: the start notes the gaps itself
	}
	now, err := meta.NewestKnown(b.ctx, b.db)
	if err == nil {
		var noted []int64
		if noted, err = meta.NoteGaps(b.ctx, b.db, evt.Beyond(b.seen)); err == nil {
			b.seen = evt.Reached(b.seen, now)
			b.tellGaps(noted)
		}
	}
	if err != nil { // looked at again at the next snapshot
		log.Warn().Err(err).Msg("note history gaps")
	}
}

// fillGap fetches what a conversation on the screen is missing. It is for a conversation
// being opened, never for each message that arrives: every call may ask for several pages.
func (b *backend) fillGap(thread store.Thread) {
	client := b.current()
	if client == nil {
		return
	}
	go client.FillGap(b.ctx, b.db, thread.ID, func(err error) {
		if err != nil {
			log.Warn().Err(err).Msg("fill history gap")
		}
		b.requestRefresh()
	})
}

// openThread loads older history for a thread and marks it read.
func (b *backend) openThread(thread store.Thread, markRead bool) {
	client := b.current()
	if client == nil {
		return
	}
	go func() {
		if err := client.SyncThreadNewest(b.ctx, b.db, thread); err != nil {
			log.Warn().Err(err).Msg("sync thread history")
		}
		if markRead && !b.noRead {
			b.markRead(client, thread.ID)
		}
		b.requestRefresh()
	}()
}

// searchPeople asks Messenger for people and groups matching the query.
func (b *backend) searchPeople(q string) {
	client := b.current()
	if client == nil || !b.armed.Load() {
		return
	}
	b.mu.Lock()
	b.searching = q
	b.mu.Unlock()
	b.requestRefresh()
	go func() {
		ctx, cancel := context.WithTimeout(b.ctx, 20*time.Second)
		defer cancel()
		found, err := client.SearchPeople(ctx, q)
		if err != nil {
			log.Warn().Err(err).Msg("search people")
		}
		b.mu.Lock()
		if b.searching == q {
			b.people, b.peopleFor, b.searching = found, q, ""
		}
		b.mu.Unlock()
		b.requestRefresh()
	}()
}

// peopleResults returns the server results for q and whether a search for q is still running.
func (b *backend) peopleResults(q string) ([]meta.Person, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.peopleFor == q {
		return b.people, b.searching == q
	}
	return nil, b.searching == q
}

// openPerson creates or finds the conversation with a search result and asks the window to show it.
func (b *backend) openPerson(p meta.Person) {
	client := b.current()
	if client == nil {
		return
	}
	go func() {
		thread, err := client.OpenPerson(b.ctx, b.db, p)
		if err != nil {
			log.Warn().Err(err).Msg("open person")
			if thread.ID == 0 {
				b.notice("Nie udało się otworzyć rozmowy: " + err.Error())
				return
			}
		}
		if h := b.hwnd.Load(); h != 0 {
			postMsg(h, wmAppOpen, 0, uintptr(thread.ID))
		}
	}()
}

// send queues a text message; it reports false when nothing was sent or stored.
// replyTo is the message being answered; its zero value means a plain message.
func (b *backend) send(thread store.Thread, text string, replyTo store.Message) bool {
	return b.sendSized(thread, text, replyTo, 0, b.mentionsIn(thread, text)...)
}

// sendEmoji sends the emoji of the conversation's button, in the size it was held to.
func (b *backend) sendEmoji(thread store.Thread, size int64) bool {
	emoji := thread.Emoji
	if emoji == "" {
		emoji = meta.ThumbEmoji
	}
	return b.sendSized(thread, emoji, store.Message{}, size)
}

// setEmoji changes the emoji of the conversation's button, for everyone in it.
func (b *backend) setEmoji(thread store.Thread, emoji string) bool {
	return b.act("Nie udało się zmienić emotki rozmowy", func(c *meta.Client) error { return c.SetEmoji(b.ctx, b.db, thread, emoji) })
}

// replyWords is what is kept as the words of the message being answered: a recording or a
// picture has none, so its kind stands for it.
func replyWords(m store.Message) string {
	if m.Text == "" && m.MediaKind != "" {
		return "[" + m.MediaKind + "]"
	}
	return m.Text
}

func (b *backend) sendSized(thread store.Thread, text string, replyTo store.Message, size int64, people ...meta.Mention) bool {
	client := b.current()
	if client == nil {
		b.notice("Brak połączenia. Wiadomość nie została wysłana.")
		return false
	}
	pending := store.Message{
		ID:        fmt.Sprintf("pending-%d", time.Now().UnixNano()),
		ThreadID:  thread.ID,
		SenderID:  client.AccountID(),
		Text:      text,
		Timestamp: time.Now(),
		Pending:   true,
		EmojiSize: size,

		ReplyToID:     replyTo.ID,
		ReplyText:     replyWords(replyTo),
		ReplySenderID: replyTo.SenderID,
	}
	if err := b.db.UpsertMessage(b.ctx, pending); err != nil {
		b.notice("Błąd zapisu: " + err.Error())
		return false
	}
	b.requestRefresh()
	go func() {
		var result meta.SendResult
		var err error
		if size > 0 {
			result, err = client.SendEmoji(b.ctx, thread, text, size)
		} else {
			result, err = client.SendMentions(b.ctx, thread, text, replyTo, people)
		}
		if err != nil {
			pending.Pending = false
			pending.Error = err.Error()
			if len(people) > 0 {
				b.mu.Lock()
				if b.unsentTo == nil {
					b.unsentTo = map[string][]meta.Mention{}
				}
				b.unsentTo[pending.ID] = people
				b.mu.Unlock()
			}
			_ = b.db.UpsertMessage(b.ctx, pending)
			b.notice("Nie wysłano: " + err.Error())
			b.requestRefresh()
			return
		}
		_ = b.db.DeleteMessage(b.ctx, pending.ID)
		sent := pending
		sent.ID, sent.Timestamp, sent.Pending = result.MessageID, result.Timestamp, false
		_ = b.db.UpsertMessage(b.ctx, sent)
		thread.LastPreview = text
		thread.UpdatedAt = result.Timestamp
		_ = b.db.UpsertThread(b.ctx, thread)
		_ = b.db.SetLastRead(b.ctx, thread.ID, result.Timestamp)
		b.requestRefresh()
	}()
	return true
}
