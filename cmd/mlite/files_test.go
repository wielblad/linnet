//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
	"unicode/utf16"
)

func TestAddFiles(t *testing.T) {
	first, left := addFiles(nil, []string{"a.png"})
	both, _ := addFiles(first, []string{"b.png", "a.png"})
	if !slices.Equal(both, []string{"a.png", "b.png"}) || len(left) != 0 {
		t.Errorf("two pasted one after another: %v", both)
	}
	if !slices.Equal(first, []string{"a.png"}) {
		t.Errorf("the list being sent was changed: %v", first)
	}
	var many []string
	for i := range maxFiles + 2 {
		many = append(many, fmt.Sprint(i))
	}
	if files, left := addFiles(nil, many); len(files) != maxFiles || len(left) != 2 {
		t.Errorf("%d kept, %d left", len(files), len(left))
	}
}

// Two pictures pasted within one second must not end up in the same file.
func TestPastedNames(t *testing.T) {
	dir, now := t.TempDir(), time.Now()
	seen := map[string]bool{}
	for range 3 {
		name := pastedName(dir, now)
		if seen[name] {
			t.Fatalf("%s given twice", name)
		}
		seen[name] = true
		if err := os.WriteFile(name, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPickedFiles(t *testing.T) {
	for answer, want := range map[string][]string{
		"\x00\x00":                              nil,
		"C:\\zdjęcia\\a.png\x00\x00":            {`C:\zdjęcia\a.png`},
		"C:\\zdjęcia\x00a.png\x00ż.jpg\x00\x00": {`C:\zdjęcia\a.png`, `C:\zdjęcia\ż.jpg`},
		"C:\\a\x00b.png\x00D:\\c.png\x00\x00":   {`C:\a\b.png`, `D:\c.png`},
		"C:\\\x00a.png\x00b.png\x00\x00":        {`C:\a.png`, `C:\b.png`},
	} {
		if got := pickedFiles(utf16.Encode([]rune(answer))); !slices.Equal(got, want) {
			t.Errorf("%q: %q, want %q", answer, got, want)
		}
	}
}

func TestFilesLabels(t *testing.T) {
	dir := t.TempDir()
	files := func(n int, ext string) (out []string) {
		for i := range n {
			path := filepath.Join(dir, fmt.Sprint(i, ext))
			if err := os.WriteFile(path, make([]byte, 1024), 0o600); err != nil {
				t.Fatal(err)
			}
			out = append(out, path)
		}
		return out
	}
	for _, tt := range []struct {
		files          []string
		shown          int
		title, excerpt string
	}{
		{files(1, ".png"), 1, "Wyślesz zdjęcie", "0.png · 1 KB"},
		{files(1, ".pdf"), 0, "Wyślesz plik", "0.pdf · 1 KB"},
		{files(2, ".png"), 2, "Wyślesz 2 zdjęcia", "razem 2 KB"},
		{files(5, ".png"), 3, "Wyślesz 5 zdjęć", "+2 · razem 5 KB"},
		{append(files(1, ".png"), files(2, ".pdf")...), 3, "Wyślesz 3 pliki", "razem 3 KB"},
	} {
		if title, excerpt := filesLabels(tt.files, tt.shown); title != tt.title || excerpt != tt.excerpt {
			t.Errorf("%q, %q; want %q, %q", title, excerpt, tt.title, tt.excerpt)
		}
	}
}

// The tiles leave room for the words, and one is shown however narrow the pane is.
func TestTileRects(t *testing.T) {
	if got := len(tileRects(rect{0, 0, 600, 64}, 3, 56, 6, 150)); got != 3 {
		t.Errorf("wide: %d tiles", got)
	}
	narrow := tileRects(rect{0, 0, 300, 64}, 5, 56, 6, 150)
	if len(narrow) != 2 || narrow[1].right > 150 {
		t.Errorf("narrow: %v", narrow)
	}
	if got := len(tileRects(rect{0, 0, 100, 64}, 5, 56, 6, 150)); got != 1 {
		t.Errorf("very narrow: %d tiles", got)
	}
}
