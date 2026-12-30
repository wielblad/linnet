//go:build windows

package main

// Sending a picture or a file: the button beside the text field opens the Windows file
// dialog; the chosen file waits above the field until Enter or the send button.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"lazyfmess/internal/meta"
	"lazyfmess/internal/store"
)

const (
	idAttach = 332
	gAttach  = ""
)

var (
	comdlg32              = syscall.NewLazyDLL("comdlg32.dll")
	pGetOpenFileNameW     = comdlg32.NewProc("GetOpenFileNameW")
	pCommDlgExtendedError = comdlg32.NewProc("CommDlgExtendedError")
	hAttach               uintptr
)

type openFileName struct {
	structSize    uint32
	owner         uintptr
	instance      uintptr
	filter        *uint16
	customFilter  *uint16
	maxCustFilter uint32
	filterIndex   uint32
	file          *uint16
	maxFile       uint32
	fileTitle     *uint16
	maxFileTitle  uint32
	initialDir    *uint16
	title         *uint16
	flags         uint32
	fileOffset    uint16
	fileExtension uint16
	defExt        *uint16
	custData      uintptr
	hook          uintptr
	templateName  *uint16
	reserved      uintptr
	reserved2     uint32
	flagsEx       uint32
}

// pickFile asks for a file and puts it above the text field, ready to send.
func pickFile() {
	if _, ok := threadByID(hostThreadID()); !ok {
		return
	}
	buf := make([]uint16, 32<<10) // several names, one after another
	// The filter list is separated by zero characters, which the usual conversion refuses.
	filter := utf16.Encode([]rune("Wszystkie pliki\x00*.*\x00Zdjęcia\x00*.jpg;*.jpeg;*.png;*.gif;*.webp\x00\x00"))
	ofn := openFileName{owner: hostWnd(), filter: &filter[0], file: &buf[0], maxFile: uint32(len(buf)),
		title: u16("Wybierz pliki do wysłania"), flags: 0x00000200 | 0x00080000 | 0x00001000 | 0x00000800 | 0x00000008}
	ofn.structSize = uint32(unsafe.Sizeof(ofn))
	if r, _, _ := pGetOpenFileNameW.Call(uintptr(unsafe.Pointer(&ofn))); r == 0 {
		if why, _, _ := pCommDlgExtendedError.Call(); why == 0x3003 { // FNERR_BUFFERTOOSMALL
			be.notice(fmt.Sprintf("Zaznaczono za dużo plików. Naraz można wysłać %d.", maxFiles))
		}
		return
	}
	attachFiles(pickedFiles(buf)...)
}

func fileSizeLabel(path string) string {
	info, err := os.Stat(path)
	if err != nil {
		return ""
	}
	return sizeLabel(info.Size())
}

func sizeLabel(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n>>10)
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func fileKind(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".bmp":
		return "image"
	case ".mp4", ".mov", ".webm", ".mkv":
		return "video"
	case ".mp3", ".m4a", ".aac", ".ogg", ".opus", ".wav":
		return "audio"
	}
	return "file"
}

// sendFiles sends files to the conversation one after another, so that they arrive in the
// order they were added. One that fails does not hold back the rest.
func (b *backend) sendFiles(thread store.Thread, paths ...string) bool {
	return b.act("Nie udało się wysłać pliku", func(c *meta.Client) error {
		var failed []error
		for _, path := range paths {
			if err := b.fileSender(thread, path)(c); err != nil {
				if len(paths) > 1 {
					err = fmt.Errorf("%s: %w", filepath.Base(path), err)
				}
				failed = append(failed, err)
			}
			b.requestRefresh()
		}
		return errors.Join(failed...)
	})
}

// fileSender sends one file and notes it locally until the server's copy arrives.
func (b *backend) fileSender(thread store.Thread, path string) func(c *meta.Client) error {
	return func(c *meta.Client) error {
		result, err := c.SendFile(b.ctx, thread, path)
		if err != nil {
			return err
		}
		defer dropPasted(path)
		at := result.Timestamp
		if at.IsZero() {
			at = time.Now()
		}
		if result.MessageID != "" {
			sent := store.Message{ID: result.MessageID, ThreadID: thread.ID, SenderID: c.AccountID(),
				Timestamp: at, MediaKind: fileKind(path), MediaName: filepath.Base(path), MediaRef: result.MediaRef}
			if strings.EqualFold(filepath.Ext(path), ".gif") {
				sent.MediaMime = "image/gif" // so that it moves here like any other GIF
			}
			if sent.MediaKind == "image" { // keep a copy, so that the conversation shows the picture at once
				if data, err := os.ReadFile(path); err == nil {
					dst := mediaPath(sent)
					if os.MkdirAll(filepath.Dir(dst), 0o700) == nil {
						_ = os.WriteFile(dst, data, 0o600)
					}
				}
			}
			_ = b.db.UpsertMessage(b.ctx, sent)
			_ = b.db.SetLastRead(b.ctx, thread.ID, at) // first, so that it is never taken for unread
			_ = b.db.TouchThread(b.ctx, thread.ID)
		}
		return nil
	}
}

func drawAttach(d *drawItem) {
	w, h := d.rcItem.right, d.rcItem.bottom
	buf := newBuffer(d.hDC, w, h)
	c := canvas{buf.hdc}
	c.fill(rect{0, 0, w, h}, pal.card)
	ink := pal.fg2
	if d.itemState&odsSelected != 0 || hotBtn == d.hwndItem {
		g := newGfx(buf.hdc)
		g.round(0, 0, w, h, dp(4), dp(4), dp(4), dp(4), mix(pal.fg, pal.card, 9))
		g.free()
		ink = pal.fg
	}
	c.font(fnt.icon)
	glyph := gAttach
	if d.ctlID == idMic {
		glyph = gMic
		if compose.mode == cmVoice { // being recorded: the microphone in the colour of a warning
			ink = pal.signal
		}
	}
	if d.ctlID == idGif { // written, not a sign: that is how the button is known everywhere
		c.font(fnt.smallSemi)
		glyph = "GIF"
	}
	c.text(glyph, rect{0, 0, w, h}, ink, dtCenter|dtVCenter|dtSingleLine)
	if focusCue(d) {
		fr := rect{3, 3, w - 3, h - 3}
		drawFocus(buf.hdc, &fr)
	}
	buf.flush(0, 0)
}
