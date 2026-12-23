package meta

import "testing"

func TestFindMentions(t *testing.T) {
	t.Parallel()
	people := []Mention{{ID: 1, Name: "Anna"}, {ID: 2, Name: "Anna Żak"}, {ID: 3, Name: "Łukasz"}}
	for _, tt := range []struct {
		name, text                    string
		ids, offsets, lengths, types_ string
	}{
		{"one", "@Anna chodź", "1", "0", "5", "p"},
		{"the longer name wins", "hej @Anna Żak!", "2", "4", "9", "p"},
		{"counted in UTF-16", "żółw 😀 @Łukasz i @Anna", "3,1", "8,18", "7,5", "p,p"},
		{"twice", "@Anna @Anna", "1,1", "0,6", "5,5", "p,p"},
		{"after a line", "a\n@Anna", "1", "2", "5", "p"},
	} {
		d := FindMentions(tt.text, people).ToData()
		if d == nil || d.MentionIDs != tt.ids || d.MentionOffsets != tt.offsets || d.MentionLengths != tt.lengths || d.MentionTypes != tt.types_ {
			t.Errorf("%s: %+v", tt.name, d)
		}
	}
	for _, text := range []string{"Anna", "@Ann", "@Annab", "poczta@Anna", "@", ""} {
		if d := FindMentions(text, people).ToData(); d != nil {
			t.Errorf("%q names someone: %+v", text, d)
		}
	}
}
