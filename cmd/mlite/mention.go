//go:build windows

package main

// Naming people with "@": while a name is being typed in a group, the people it may mean
// are listed above the field. The one chosen is written out and told about the message.

import (
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unsafe"

	"lazyfmess/internal/meta"
	"lazyfmess/internal/store"
)

const (
	emGetSel       = 0x00B0
	emReplaceSel   = 0x00C2
	mentionRows    = 6
	mentionLongest = 40 // units of text after "@" in which a name is still looked for
)

var ment struct {
	hwnd    uintptr
	input   uintptr // the field it was opened for
	bank    *viewBank
	thread  int64
	people  []store.Person
	at      int // where the "@" is
	caret   int
	hot     int
	w, h    int32
	all     []store.Person // everyone in the conversation allFor, as read at allAt
	allFor  int64
	allAt   time.Time
	setting bool // a chosen name is being written: not typing

	// a list closed with Escape does not come back for the same "@"
	hushInput uintptr
	hushAt    int
}

// mentionQuery finds the name being typed: from an "@" that begins a word to the caret.
func mentionQuery(text []uint16, caret int, chosen []meta.Mention) (at int, query string, ok bool) {
	caret = min(caret, len(text))
	for at = caret - 1; at >= 0 && caret-at <= mentionLongest; at-- {
		switch text[at] {
		case '\r', '\n':
			return 0, "", false
		case '@':
			if at > 0 && (unicode.IsLetter(rune(text[at-1])) || unicode.IsDigit(rune(text[at-1]))) {
				return 0, "", false // an address
			}
			query = string(utf16.Decode(text[at+1 : caret]))
			for _, m := range chosen {
				if rest, is := strings.CutPrefix(query, m.Name); is && rest == " " { // written out already
					return 0, "", false
				}
			}
			return at, query, !strings.HasPrefix(query, " ")
		}
	}
	return 0, "", false
}

var plainLetters = strings.NewReplacer("ą", "a", "ć", "c", "ę", "e", "ł", "l", "ń", "n", "ó", "o", "ś", "s", "ź", "z", "ż", "z")

func plainName(s string) string { return plainLetters.Replace(strings.ToLower(s)) }

// mentionMatches picks the people a query may mean: each of its words begins a word of the
// name or of the nickname. Polish letters may be typed without their marks.
func mentionMatches(people []store.Person, query string) []store.Person {
	words := strings.Fields(plainName(query))
	var out []store.Person
	for _, p := range people {
		of := strings.Fields(plainName(p.Name + " " + p.Nickname))
		fits := true
		for _, w := range words {
			fits = fits && slices.ContainsFunc(of, func(part string) bool { return strings.HasPrefix(part, w) })
		}
		if fits {
			out = append(out, p)
		}
	}
	return out[:min(len(out), mentionRows)]
}

// mentionUpdate follows what is typed into the field of the bank entered.
func mentionUpdate() {
	input := hostInput()
	if ment.setting {
		return
	}
	text := utf16.Encode([]rune(getText(input)))
	if len(text) == 0 {
		curBank.mentions = nil
	}
	t, ok := threadByID(hostThreadID())
	if !ok || !isGroup(t) || isE2EE(t) || compose.mode == cmEdit {
		mentionClose()
		return
	}
	var from, to uint32
	sendMsg(input, emGetSel, uintptr(unsafe.Pointer(&from)), uintptr(unsafe.Pointer(&to)))
	at, query, ok := mentionQuery(text, int(to), curBank.mentions)
	if !ok || from != to {
		ment.hushInput = 0
		mentionClose()
		return
	}
	if ment.hushInput == input && ment.hushAt == at {
		return
	}
	if ment.allFor != t.ID || time.Since(ment.allAt) > 30*time.Second { // not for every letter
		all, err := be.db.Participants(be.ctx, t.ID, be.accountID())
		if err != nil {
			mentionClose()
			return
		}
		ment.all, ment.allFor, ment.allAt = all, t.ID, time.Now()
	}
	people := slices.DeleteFunc(mentionMatches(ment.all, query), func(p store.Person) bool {
		return strings.HasPrefix(query, p.Name+" ") // written out, and the sentence goes on
	})
	if len(people) == 0 {
		mentionClose()
		return
	}
	mentionShow(input, people, at, int(to))
}

func mentionRowH() int32 { return dp(44) }

func mentionShow(input uintptr, people []store.Person, at, caret int) {
	if ment.input != input {
		mentionClose()
	}
	if ment.hwnd == 0 || ment.at != at || !slices.Equal(ment.people, people) {
		ment.hot = 0
	}
	ment.input, ment.bank, ment.thread, ment.people, ment.at, ment.caret = input, curBank, hostThreadID(), people, at, caret
	ment.w, ment.h = dp(280), int32(len(people))*mentionRowH()+dp(8)
	if ment.hwnd == 0 {
		ment.hwnd = createWindow(wsExTopmost|wsExToolWindow|wsExNoActivate, "MliteMention", "Osoby w rozmowie", wsPopup, 0, 0)
		if ment.hwnd == 0 {
			return
		}
	}
	var field rect
	pGetWindowRect.Call(input, uintptr(unsafe.Pointer(&field)))
	work := workAt(field)
	x := max(min(field.left, work.right-dp(8)-ment.w), work.left+dp(8))
	y := field.top - dp(16) - ment.h
	if y < work.top+dp(8) {
		y = field.bottom + dp(16)
	}
	r := dp(8)
	rgn, _, _ := pCreateRoundRectRgn.Call(0, 0, uintptr(ment.w+1), uintptr(ment.h+1), uintptr(2*r), uintptr(2*r))
	pSetWindowRgn.Call(ment.hwnd, rgn, 0)
	pSetWindowPos.Call(ment.hwnd, ^uintptr(0), uintptr(x), uintptr(y), uintptr(ment.w), uintptr(ment.h), 0x0010) // topmost, not activated
	pShowWindow.Call(ment.hwnd, swShowNA)
	invalidate(ment.hwnd)
}

// mentionPress closes the list when the mouse is pressed anywhere else: the conversation may
// change, the window may move or the caret go to another place.
func mentionPress(m *msgT) {
	switch m.message {
	case 0x00A1, 0x00A4, 0x0201, 0x0204: // the left and right button, on the frame and inside
		if ment.hwnd != 0 && m.hwnd != ment.hwnd {
			mentionClose()
		}
	}
}

func mentionClose() {
	if h := ment.hwnd; h != 0 {
		ment.hwnd = 0
		pDestroyWindow.Call(h)
	}
	ment.people, ment.bank, ment.input = nil, nil, 0
}

// mentionKey gives the open list its keys; it reports whether the key was one of them.
func mentionKey(m *msgT) bool {
	if ment.hwnd == 0 || m.hwnd != ment.input {
		return false
	}
	n := len(ment.people)
	switch m.wParam {
	case vkUp:
		ment.hot = (ment.hot + n - 1) % n
	case vkDown:
		ment.hot = (ment.hot + 1) % n
	case vkReturn, 0x09: // Tab as well
		if keyDown(vkShift) || keyDown(vkControl) {
			return false
		}
		mentionChoose(ment.hot)
		return true
	case vkEscape:
		ment.hushInput, ment.hushAt = ment.input, ment.at
		mentionClose()
		return true
	case vkLeft, vkRight, 0x23, 0x24: // the caret leaves the name; End and Home
		mentionClose()
		return false
	default:
		return false
	}
	invalidate(ment.hwnd)
	return true
}

// mentionChoose writes a person's name in place of what was typed of it.
func mentionChoose(i int) {
	if i < 0 || i >= len(ment.people) || ment.bank == nil {
		return
	}
	p, input, at, bank, thread := ment.people[i], ment.input, ment.at, ment.bank, ment.thread
	var from, to uint32
	sendMsg(input, emGetSel, uintptr(unsafe.Pointer(&from)), uintptr(unsafe.Pointer(&to)))
	caret := ment.caret
	mentionClose()
	if int(to) != caret || from != to { // the caret has been moved with the mouse since
		return
	}
	defer enterBank(bank)()
	if hostThreadID() != thread {
		return
	}
	chosen := meta.Mention{ID: p.ID, Name: p.Name}
	bank.mentions = mentionAdd(bank.mentions, chosen)
	ment.setting = true
	sendMsg(input, emSetSel, uintptr(at), uintptr(caret))
	sendMsg(input, emReplaceSel, 1, uintptr(unsafe.Pointer(u16("@"+p.Name+" "))))
	ment.setting = false
	pSetFocus.Call(input)
}

// mentionAdd remembers a person chosen. Of two with the same name the last one is meant: the
// text cannot tell them apart.
func mentionAdd(chosen []meta.Mention, m meta.Mention) []meta.Mention {
	chosen = slices.DeleteFunc(slices.Clone(chosen), func(old meta.Mention) bool { return old.Name == m.Name })
	return append(chosen, m)
}

// mentionReset forgets who was chosen, once the message has been sent. A field emptied by the
// program does not tell of it the way typing does.
func mentionReset() {
	mentionClose()
	curBank.mentions, ment.hushInput = nil, 0
}

// mentionsIn returns the people chosen in the field who are named in a text and take part
// in the conversation it goes to.
func (b *backend) mentionsIn(t store.Thread, text string) []meta.Mention {
	if len(curBank.mentions) == 0 || !isGroup(t) || isE2EE(t) {
		return nil
	}
	people, err := b.db.Participants(b.ctx, t.ID, b.accountID())
	if err != nil {
		return nil
	}
	var here []meta.Mention
	for _, m := range curBank.mentions {
		if slices.ContainsFunc(people, func(p store.Person) bool { return p.ID == m.ID }) {
			here = append(here, m)
		}
	}
	if len(meta.FindMentions(text, here)) == 0 {
		return nil
	}
	return here
}

func mentionPaint(hdc uintptr, w, h int32) {
	buf := newBuffer(hdc, w, h)
	c := canvas{buf.hdc}
	c.fill(rect{0, 0, w, h}, pal.line)
	g := newGfx(buf.hdc)
	r := dp(8)
	g.round(1, 1, w-2, h-2, r, r, r, r, pal.card)
	rowH, d := mentionRowH(), dp(28)
	faces := make([]bool, len(ment.people))
	for i, p := range ment.people {
		y := dp(4) + int32(i)*rowH
		if i == ment.hot {
			g.round(dp(4), y, w-dp(8), rowH, dp(6), dp(6), dp(6), dp(6), mix(pal.fg, pal.card, 12))
		}
		faces[i] = g.avatar(p.ID, dp(12), y+(rowH-d)/2, d)
	}
	g.free()
	for i, p := range ment.people {
		y := dp(4) + int32(i)*rowH
		if !faces[i] {
			c.font(fnt.avSm)
			c.text(initials(p.Name), rect{dp(12), y, dp(12) + d, y + rowH}, 0xFFFFFF, dtCenter|dtVCenter|dtSingleLine)
		}
		left, right := dp(12)+d+dp(10), w-dp(12)
		if p.Nickname == "" || p.Nickname == p.Name {
			c.font(fnt.body)
			c.text(p.Name, rect{left, y, right, y + rowH}, pal.fg, dtVCenter|dtSingleLine|dtEndEllipsis)
			continue
		}
		mid := y + rowH/2
		c.font(fnt.smallSemi)
		c.text(p.Name, rect{left, mid - sp(17), right, mid}, pal.fg, dtVCenter|dtSingleLine|dtEndEllipsis)
		c.font(fnt.small)
		c.text(p.Nickname, rect{left, mid, right, mid + sp(17)}, pal.fg2, dtVCenter|dtSingleLine|dtEndEllipsis)
	}
	buf.flush(0, 0)
}

func mentionAt(y int32) int {
	if y -= dp(4); y < 0 || int(y/mentionRowH()) >= len(ment.people) {
		return -1
	}
	return int(y / mentionRowH())
}

func mentionProc(hwnd uintptr, msg uint32, wp, lp uintptr) uintptr {
	switch {
	case hwnd != ment.hwnd:
	case msg == wmEraseBkgnd:
		return 1
	case msg == 0x0021: // WM_MOUSEACTIVATE: the field keeps the keyboard
		return 3
	case msg == wmPaint:
		var ps paintStruct
		hdc, _, _ := pBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		mentionPaint(hdc, ment.w, ment.h)
		pEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		return 0
	case msg == wmMouseMove:
		if _, y := lpPoint(lp); mentionAt(y) >= 0 && mentionAt(y) != ment.hot {
			ment.hot = mentionAt(y)
			invalidate(hwnd)
		}
		return 0
	case msg == wmLButtonUp:
		_, y := lpPoint(lp)
		mentionChoose(mentionAt(y))
		return 0
	}
	r, _, _ := pDefWindowProcW.Call(hwnd, uintptr(msg), wp, lp)
	return r
}
