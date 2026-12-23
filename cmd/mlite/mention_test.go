//go:build windows

package main

import (
	"testing"
	"unicode/utf16"

	"lazyfmess/internal/meta"
	"lazyfmess/internal/store"
)

func TestMentionQuery(t *testing.T) {
	chosen := []meta.Mention{{ID: 1, Name: "Anna Żak"}}
	for _, tt := range []struct {
		text  string // the caret is at "|"
		at    int
		query string
		ok    bool
	}{
		{"@|", 0, "", true},
		{"hej @An|", 4, "An", true},
		{"hej @An|na", 4, "An", true},
		{"@Anna Ż|", 0, "Anna Ż", true},
		{"😀 @Łu|", 3, "Łu", true},
		{"a\r\n@b|", 3, "b", true},
		{"@Anna Żak |", 0, "", false},           // chosen already
		{"@Anna Żakow|", 0, "Anna Żakow", true}, // another, longer name
		{"poczta@fir|", 0, "", false},
		{"@ i|", 0, "", false},
		{"@a\r\nb|", 0, "", false},
		{"bez|", 0, "", false},
		{"|@a", 0, "", false},
	} {
		text := []rune(tt.text)
		var before, all []rune
		for i, r := range text {
			if r == '|' {
				before = text[:i]
				all = append(append(all, text[:i]...), text[i+1:]...)
			}
		}
		at, query, ok := mentionQuery(utf16.Encode(all), len(utf16.Encode(before)), chosen)
		if ok != tt.ok || ok && (at != tt.at || query != tt.query) {
			t.Errorf("%q: %d %q %v", tt.text, at, query, ok)
		}
	}
}

func TestMentionSameNameLastWins(t *testing.T) {
	got := mentionAdd([]meta.Mention{{ID: 1, Name: "Jan"}, {ID: 2, Name: "Ewa"}}, meta.Mention{ID: 3, Name: "Jan"})
	if len(got) != 2 || got[0].ID != 2 || got[1].ID != 3 {
		t.Errorf("%+v", got)
	}
}

func TestMentionMatches(t *testing.T) {
	people := []store.Person{{ID: 1, Name: "Anna Żak"}, {ID: 2, Name: "Łukasz Nowak", Nickname: "Żaba"}, {ID: 3, Name: "Jan Annowski"}}
	for query, want := range map[string]string{"": "123", "ann": "13", "zak": "1", "ŻA": "12", "lu now": "2", "nna": "", "anna z": "1"} {
		got := ""
		for _, p := range mentionMatches(people, query) {
			got += string(rune('0' + p.ID))
		}
		if got != want {
			t.Errorf("%q: %q, want %q", query, got, want)
		}
	}
}
