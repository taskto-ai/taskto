package whiteboard

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"unicode/utf8"

	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/live"
)

func nameOf(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var who Who
	if err := json.Unmarshal(raw, &who); err != nil {
		t.Fatal(err)
	}
	return who.Name
}

func TestASixtyCharacterNameAlwaysFitsTheLimitWhateverItsCharactersAre(t *testing.T) {
	for name, unit := range map[string]string{
		"four byte characters":    "😀",
		"characters json escapes": "<",
		"control characters":      "\u0001",
		"line separators":         "\u2028",
		"quotes":                  `"`,
		"plain":                   "a",
	} {
		want := strings.Repeat(unit, maxNameRunes)
		raw := whoIs(auth.User{ID: math.MaxInt64, Name: want + "more"})
		if len(raw) > live.MaxWhoBytes {
			t.Errorf("%s: %d bytes, over the limit of %d", name, len(raw), live.MaxWhoBytes)
		}
		if got := nameOf(t, raw); got != want {
			t.Errorf("%s: name = %q (%d characters), want all %d characters", name, got, utf8.RuneCountInString(got), maxNameRunes)
		}
	}
}
func TestANameThatDoesNotFitIsCutAtACharacterBoundaryAndNeverDroppedWhileAShorterOneFits(t *testing.T) {
	name := strings.Repeat("😀", maxNameRunes)
	for _, limit := range []int{60, 100, 160, 281} {
		raw := whoWithin(auth.User{ID: 7, Name: name}, limit)
		got := nameOf(t, raw)
		if len(raw) > limit {
			t.Errorf("limit %d: %d bytes", limit, len(raw))
		}
		if !utf8.ValidString(got) || !strings.HasPrefix(name, got) {
			t.Errorf("limit %d: %q is not a prefix of the name at a character boundary", limit, got)
		}
		bare := len(whoWithin(auth.User{ID: 7}, limit))
		if got == "" && bare+len("😀") <= limit {
			t.Errorf("limit %d: the name was dropped although one character fits", limit)
		}
		if got != "" && len(raw)+len("😀") <= limit && utf8.RuneCountInString(got) < maxNameRunes {
			t.Errorf("limit %d: cut to %d characters although another fits", limit, utf8.RuneCountInString(got))
		}
	}
}
