//go:build windows

package main

// Someone is writing. Messenger says so as it happens; the program shows it wherever the
// conversation can be seen: three dots under the last message of every open view of it,
// and the same three dots on its head, whether the conversation is open or not.
//
// Encrypted chats tell about writing only those who have said they are there. So while a
// window of the program or a head is on the screen, the program says it is there, and
// takes it back when nothing of it is left to look at.

import (
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/rs/zerolog/log"

	"lazyfmess/internal/meta"
)

const (
	itTyping  = 100             // the dots under the last message: not a message, only a state
	typingFor = 5 * time.Second // the news is repeated every 3 seconds while it lasts
)

var (
	typingDebug  = os.Getenv("MLITE_TYPING_DEBUG") != ""
	typingShow   = os.Getenv("MLITE_TYPING") // for looking at the dots only: a conversation, or "all"
	presenceSent bool                        // what Messenger was last told: here, or away
)

// typingNews is what has arrived and not been taken by the window yet.
var typingNews struct {
	sync.Mutex
	list    []meta.Typing
	writing map[[2]int64]bool // conversation and person: who has been said to write, and not to stop
}

// typingNote keeps a piece of news for the window. It reports false for the end of writing
// where nobody was: every message that arrives says as much.
func typingNote(t meta.Typing) bool {
	typingNews.Lock()
	defer typingNews.Unlock()
	who := [2]int64{t.ThreadID, t.SenderID}
	if t.Active {
		if typingNews.writing == nil {
			typingNews.writing = map[[2]int64]bool{}
		}
		typingNews.writing[who] = true
	} else if !typingNews.writing[who] {
		return false
	} else {
		delete(typingNews.writing, who)
	}
	typingNews.list = append(typingNews.list, t)
	return true
}

// typingTake brings the news to the window.
func typingTake() {
	typingNews.Lock()
	list := typingNews.list
	typingNews.list = nil
	typingNews.Unlock()
	show := false
	for _, t := range list {
		typingArrived(t.ThreadID, t.SenderID, t.Active)
		show = show || !t.Ended // the message itself is about to be shown, and the dots go with it
	}
	if show {
		typingSync()
	}
}

// typingQuiet is how long someone must not have been writing for the sound to come again.
const typingQuiet = 15 * time.Second

var typingHeardAt = map[int64]time.Time{}

// typingHeard makes the quiet sound of someone starting to write, when it is wanted, in the
// conversation being looked at. It is told of every piece of news, not only of the first.
func typingHeard(id int64, began bool) {
	last := typingHeardAt[id]
	typingHeardAt[id] = time.Now()
	if !began || time.Since(last) < typingQuiet { // the dots only went out for a moment
		return
	}
	if t, ok := threadByID(id); ok && t.Muted(time.Now()) {
		return
	}
	if !quietThread(id) && cfg.TypingSound && !cfg.DND && (paneShown(id) || (isForeground() && conversationShown(id))) {
		playTyping()
	}
}

// typingWriter is who is writing in the conversation; of several, the one heard of last.
func typingWriter(id int64) int64 {
	var who int64
	var last time.Time
	for w, until := range typingUntil[id] {
		if until.After(last) {
			who, last = w, until
		}
	}
	return who
}

// typingNow reports whether someone is writing in the conversation at this moment.
func typingNow(id int64) bool {
	if id == 0 || cfg.NoTyping {
		return false
	}
	if typingShow == "all" || (typingShow != "" && typingShow == strconv.FormatInt(id, 10)) {
		return true
	}
	now := time.Now()
	for who, until := range typingUntil[id] {
		if !now.Before(until) {
			delete(typingUntil[id], who)
		}
	}
	if len(typingUntil[id]) > 0 {
		return true
	}
	delete(typingUntil, id)
	return false
}

// typingAny reports whether the dots have to be kept turning anywhere.
func typingAny() bool {
	if typingShow != "" && !cfg.NoTyping {
		return true
	}
	for id := range typingUntil {
		if typingNow(id) {
			return true
		}
	}
	return false
}

// typingBanks runs fn in every view of a conversation there is: the window's own and each
// conversation open beside the heads.
func typingBanks(fn func()) {
	leave := enterBank(&mainBank)
	fn()
	leave()
	for _, p := range panes {
		if p.bank == nil {
			continue
		}
		leave := enterBank(p.bank)
		fn()
		leave()
	}
}

func typingHeight() int32 { return dp(8) + dp(34) }

// typingLay puts the dots under the last message of the view being laid out.
func typingLay() {
	if !mv.has || !typingNow(mv.thread.ID) {
		return
	}
	mv.items = append(mv.items, vitem{kind: itTyping, y: mv.total - dp(12), h: typingHeight()})
	mv.total += typingHeight()
}

// typingView brings one view in line with what is known: the dots come, go, or turn. A
// reader at the newest message stays there; one reading further up is not moved.
func typingView() {
	if mv.hwnd == 0 {
		return
	}
	n := len(mv.items)
	has := n > 0 && mv.items[n-1].kind == itTyping
	want := mv.has && typingNow(mv.thread.ID)
	switch {
	case has == want:
		if !want {
			return
		}
	case want:
		atBottom := mv.scroll >= mv.total-mv.h-dp(48)
		typingLay()
		if atBottom {
			mv.scroll = mv.total - mv.h
		}
	default:
		mv.items = mv.items[:n-1]
		mv.total -= typingHeight()
	}
	clampScroll()
	invalidate(mv.hwnd)
}

// typingSync shows the present state everywhere: in the views and on the heads.
func typingSync() {
	typingBanks(typingView)
	headsSync(false)
	headDotsTimer()
}

// paintTyping draws the dots as a bubble of the other person, at y on the screen.
func paintTyping(g gfx, y int32, shadow uint32) {
	x, by := dp(16), y+dp(8)
	w, h := dp(54), dp(34)
	if mv.group { // whose bubble it is, where their picture stands beside their messages
		id := typingWriter(mv.thread.ID)
		if id == 0 || !g.avatar(id, dp(16), by+h-dp(28), dp(28)) {
			g.ellipse(dp(16), by+h-dp(28), dp(28), dp(28), avatarColor(id))
		}
		x += dp(36)
	}
	r := h / 2
	g.round(x, by+1, w, h, r, r, r, r, shadow)
	g.round(x, by, w, h, r, r, r, r, pal.bubble)
	d := dp(7)
	for k := int32(0); k < 3; k++ {
		col, lift := mix(pal.fg2, pal.bubble, 45), int32(0)
		if int32(headPhase%3) == k { // one after another darker and a little higher
			col, lift = pal.fg2, dp(2)
		}
		g.ellipse(x+w/2-d/2+(k-1)*dp(11), by+(h-d)/2-lift, d, d, col)
	}
}

// presenceWanted reports whether there is anything of the program on the screen that
// could show someone writing.
func presenceWanted() bool {
	if cfg.NoTyping || hMain == 0 {
		return false
	}
	if len(panes) > 0 {
		return true
	}
	for _, h := range heads {
		if !h.hidden {
			return true
		}
	}
	vis, _, _ := pIsWindowVisible.Call(hMain)
	min, _, _ := pIsIconic.Call(hMain)
	return vis != 0 && min == 0
}

// presenceSync tells Messenger when that changes.
func presenceSync() {
	if want := presenceWanted(); want != presenceSent {
		presenceSent = want
		be.setPresence(want)
	}
}

// setPresence says to the encrypted chats that the person is here, or no longer is.
func (b *backend) setPresence(here bool) {
	b.here.Store(here)
	client := b.current()
	if client == nil {
		return
	}
	go func() {
		err := client.SetPresence(b.ctx, here)
		if err != nil {
			log.Warn().Err(err).Bool("here", here).Msg("tell encrypted chats whether the person is here")
		} else if typingDebug {
			log.Warn().Bool("here", here).Msg("typing: presence told")
		}
	}()
}
