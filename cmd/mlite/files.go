//go:build windows

package main

// The files waiting above the text field: added by pasting or from the file dialog, shown
// as small pictures side by side, taken away one by one or all at once, and sent in order.

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/rs/zerolog/log"
)

// maxFiles is how many files may wait at once.
const maxFiles = 10

// attachFiles puts files above the text field, after those already waiting. It reports
// whether there was anything to put there.
func attachFiles(paths ...string) bool {
	if _, ok := threadByID(hostThreadID()); !ok {
		return false
	}
	var found []string
	for _, path := range paths {
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			found = append(found, path)
		}
	}
	if len(found) == 0 {
		return false
	}
	if compose.mode == cmEdit {
		setText(hostInput(), "")
	}
	if compose.mode != cmFile {
		compose.files = nil
	}
	files, left := addFiles(compose.files, found)
	for _, path := range left {
		dropPasted(path)
	}
	if len(left) > 0 {
		be.notice(fmt.Sprintf("Naraz można wysłać %d plików. Pozostałe nie zostały dodane.", maxFiles))
	}
	compose.mode, compose.files = cmFile, files
	hostInputChanged()
	hostLayout()
	pSetFocus.Call(hostInput())
	return true
}

// addFiles returns the waiting files with more added, each once, and those there was no
// room for. The list is always a new one: the old one may be on its way out already.
func addFiles(waiting, more []string) (files, left []string) {
	files = slices.Clone(waiting)
	for _, path := range more {
		switch {
		case slices.Contains(files, path):
		case len(files) >= maxFiles:
			left = append(left, path)
		default:
			files = append(files, path)
		}
	}
	return files, left
}

// composeDropFiles gives up the files that wait.
func composeDropFiles() {
	for _, path := range compose.files {
		dropPasted(path)
	}
	compose.files = nil
}

// composeRemoveFile takes one file away; with the last one the field returns to a message.
func composeRemoveFile(i int) {
	if i < 0 || i >= len(compose.files) {
		return
	}
	if len(compose.files) == 1 {
		cancelCompose()
		return
	}
	dropPasted(compose.files[i])
	compose.files = slices.Delete(slices.Clone(compose.files), i, i+1)
	hostInputChanged()
	hostLayout()
	invalidate(hostWnd())
}

// pastedName is a name in dir that no pasted picture has yet: two can be pasted within a second.
func pastedName(dir string, now time.Time) string {
	base := filepath.Join(dir, "wklejone-"+now.Format("20060102-150405"))
	name := base + ".png"
	for i := 2; ; i++ {
		if _, err := os.Stat(name); os.IsNotExist(err) || i > 1000 {
			return name
		}
		name = fmt.Sprintf("%s-%d.png", base, i)
	}
}

// pickedFiles reads the answer of the file dialog: one full path, or a folder followed by
// the names chosen in it, each ended by a zero character.
func pickedFiles(buf []uint16) []string {
	var parts []string
	for len(buf) > 0 && buf[0] != 0 {
		n := slices.Index(buf, 0)
		if n < 0 {
			n = len(buf)
		}
		parts = append(parts, syscall.UTF16ToString(buf[:n]))
		buf = buf[min(n+1, len(buf)):]
	}
	if len(parts) < 2 {
		return parts
	}
	files := make([]string, 0, len(parts)-1)
	for _, name := range parts[1:] {
		if !filepath.IsAbs(name) { // a shortcut may lead out of the folder
			name = filepath.Join(parts[0], name)
		}
		files = append(files, name)
	}
	return files
}

// filesLabels returns the two lines beside the files; shown is how many of them are seen.
func filesLabels(files []string, shown int) (title, excerpt string) {
	pictures := true
	var size int64
	for _, path := range files {
		pictures = pictures && fileKind(path) == "image"
		if info, err := os.Stat(path); err == nil {
			size += info.Size()
		}
	}
	if len(files) == 1 {
		excerpt = filepath.Base(files[0])
		if size > 0 {
			excerpt += " · " + sizeLabel(size)
		}
		if pictures {
			return "Wyślesz zdjęcie", excerpt
		}
		return "Wyślesz plik", excerpt
	}
	excerpt = "razem " + sizeLabel(size)
	if hidden := len(files) - shown; shown > 0 && hidden > 0 {
		excerpt = fmt.Sprintf("+%d · %s", hidden, excerpt)
	}
	few := len(files) < 5 // maxFiles keeps the count where this is the whole rule
	switch {
	case pictures && few:
		title = "zdjęcia"
	case pictures:
		title = "zdjęć"
	case few:
		title = "pliki"
	default:
		title = "plików"
	}
	return fmt.Sprintf("Wyślesz %d %s", len(files), title), excerpt
}

func composeThumbSide() int32 { return dp(56) }

// composePic returns the small picture of a waiting file; 0 for one that is not a picture
// the drawing library reads.
func composePic(path string) uintptr {
	side := composeThumbSide()
	if compose.picSide != side {
		for old := range compose.pics {
			compose.dropPic(old)
		}
		compose.picSide = side
	}
	if img, ok := compose.pics[path]; ok {
		return img
	}
	if compose.pics == nil {
		compose.pics = map[string]uintptr{}
	}
	compose.pics[path] = 0
	if fileKind(path) != "image" {
		return 0
	}
	src := path
	if strings.ToLower(filepath.Ext(src)) == ".webp" {
		// The drawing library does not read WebP: a PNG copy is made in the program's own
		// folder (never beside the user's file) and removed once the small picture exists.
		dir := filepath.Join(dataDir, "outbox")
		os.MkdirAll(dir, 0o700)
		copyPath := filepath.Join(dir, "podglad.png")
		if !toPNG(src, copyPath) {
			log.Warn().Str("step", wicLast).Msg("attachment preview")
			return 0
		}
		defer os.Remove(copyPath)
		src = copyPath
	}
	compose.pics[path] = thumbOf(src, side, side, dp(6), true)
	return compose.pics[path]
}

func (s *composeState) dropPic(path string) {
	if img := s.pics[path]; img != 0 {
		pGdipDisposeImage.Call(img)
	}
	delete(s.pics, path)
}

// composePrune lets go of the pictures of files that no longer wait. It runs with every
// layout: a file sent and changed since must not show its old picture when added again.
func composePrune() {
	for path := range compose.pics {
		if compose.mode != cmFile || !slices.Contains(compose.files, path) {
			compose.dropPic(path)
		}
	}
}

// composeHasTiles reports whether the files are shown as tiles: always when there are
// several, and one alone when it is a picture.
func composeHasTiles() bool {
	composePrune()
	if compose.mode != cmFile || len(compose.files) == 0 {
		compose.tileHits = nil
		return false
	}
	return len(compose.files) > 1 || composePic(compose.files[0]) != 0
}

// tileRects places n tiles in the bar, as many as leave room for the words beside them.
func tileRects(bar rect, n int, side, gap, words int32) []rect {
	fit := int((bar.right - bar.left - words + gap) / (side + gap))
	n = min(n, max(fit, 1))
	out := make([]rect, 0, n)
	top := (bar.top + bar.bottom - side) / 2
	for i := range n {
		left := bar.left + int32(i)*(side+gap)
		out = append(out, rect{left, top, left + side, top + side})
	}
	return out
}

func composeTileRects(bar rect) []rect {
	if !composeHasTiles() {
		return nil
	}
	bar.left += dp(12)
	return tileRects(bar, len(compose.files), composeThumbSide(), dp(6), dp(12)+dp(100)+dp(40))
}

// tileCross is the place of the cross in the corner of a tile.
func tileCross(tile rect) rect {
	return rect{tile.right - dp(20), tile.top, tile.right, tile.top + dp(20)}
}

// composeTiles paints the tiles; composeTilesText then writes on them.
func composeTiles(g gfx, bar rect) {
	tiles := composeTileRects(bar)
	compose.tileHits = compose.tileHits[:0]
	for i, r := range tiles {
		if img := composePic(compose.files[i]); img != 0 {
			g.image(img, r.left, r.top, r.right-r.left, r.bottom-r.top)
		} else {
			g.round(r.left, r.top, r.right-r.left, r.bottom-r.top, dp(6), dp(6), dp(6), dp(6), mix(pal.fg, pal.card, 12))
		}
		x := tileCross(r)
		compose.tileHits = append(compose.tileHits, x)
		if len(compose.files) > 1 { // one alone goes with the cross of the bar
			g.round(x.left, x.top, x.right-x.left, x.bottom-x.top, dp(6), dp(6), dp(6), dp(6), pal.card)
		}
	}
}

// composeTilesText writes the kinds of files that have no picture and the crosses, and
// returns where the words beside the tiles begin.
func composeTilesText(c canvas, bar rect) int32 {
	tiles := composeTileRects(bar)
	if len(tiles) == 0 {
		return bar.left + dp(12)
	}
	for i, r := range tiles {
		if composePic(compose.files[i]) == 0 {
			c.font(fnt.small)
			ext := strings.ToUpper(strings.TrimPrefix(filepath.Ext(compose.files[i]), "."))
			c.text(ext, rect{r.left + dp(2), r.top + dp(18), r.right - dp(2), r.bottom - dp(4)}, pal.fg, dtCenter|dtVCenter|dtSingleLine|dtEndEllipsis)
		}
		if len(compose.files) > 1 {
			c.font(fnt.iconSm)
			c.text(gClose, tileCross(r), pal.fg, dtCenter|dtVCenter|dtSingleLine)
		}
	}
	return tiles[len(tiles)-1].right + dp(12)
}

// composeTileClick takes away the file whose cross is at the point.
func composeTileClick(x, y int32) bool {
	if compose.mode != cmFile || len(compose.files) < 2 {
		return false
	}
	if p := curBank.pane; p != nil && !paneOpenBody(p) {
		return false // the bar is not on the screen, only its last places are remembered
	}
	if shown, _, _ := pIsWindowVisible.Call(hostInput()); shown == 0 {
		return false
	}
	for i, r := range compose.tileHits {
		if x >= r.left && x < r.right && y >= r.top && y < r.bottom {
			composeRemoveFile(i)
			return true
		}
	}
	return false
}
