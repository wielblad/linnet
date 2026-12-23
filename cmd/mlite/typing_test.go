//go:build windows

package main

import (
	"testing"
	"time"

	"lazyfmess/internal/meta"
)

// In a group each person writes on their own: one stopping leaves the others.
func TestTypingByPerson(t *testing.T) {
	defer func() { typingUntil = map[int64]map[int64]time.Time{} }()
	now := time.Now()
	typingUntil = map[int64]map[int64]time.Time{9: {1: now.Add(time.Second), 2: now.Add(3 * time.Second), 3: now.Add(-time.Second)}}
	if !typingNow(9) || typingWriter(9) != 2 {
		t.Fatalf("writer %d", typingWriter(9))
	}
	if _, old := typingUntil[9][3]; old {
		t.Error("old news is still believed")
	}
	delete(typingUntil[9], 2)
	if !typingNow(9) || typingWriter(9) != 1 {
		t.Error("the other person's dots went too")
	}
	delete(typingUntil[9], 1)
	if typingNow(9) || typingAny() {
		t.Error("dots with nobody writing")
	}
}

// A message arriving wakes the window only where someone was writing.
func TestTypingNote(t *testing.T) {
	defer func() { typingNews.list, typingNews.writing = nil, nil }()
	if typingNote(meta.Typing{ThreadID: 9, SenderID: 1, Ended: true}) {
		t.Error("nobody was writing")
	}
	if !typingNote(meta.Typing{ThreadID: 9, SenderID: 1, Active: true}) || !typingNote(meta.Typing{ThreadID: 9, SenderID: 1, Ended: true}) {
		t.Error("news lost")
	}
	if len(typingNews.writing) != 0 || typingNote(meta.Typing{ThreadID: 9, SenderID: 1, Ended: true}) {
		t.Error("the next message still wakes the window")
	}
	if len(typingNews.list) != 2 {
		t.Errorf("%d pieces of news", len(typingNews.list))
	}
}

func TestTypingToneIsQuiet(t *testing.T) {
	if peak := wavPeak(typingTone()); peak == 0 || peak > 32767/8 {
		t.Errorf("peak %d", peak)
	}
}

func wavPeak(w []byte) int {
	peak := 0
	for i := 44; i+1 < len(w); i += 2 {
		v := int(int16(uint16(w[i]) | uint16(w[i+1])<<8))
		peak = max(peak, v, -v)
	}
	return peak
}
