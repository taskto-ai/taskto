package memory

import "unicode"

var joinsSigns = map[rune]*unicode.RangeTable{
	0x1039: unicode.Myanmar, 0x17D2: unicode.Khmer, 0x1A60: unicode.Tai_Tham, 0x1BAB: unicode.Sundanese,
	0x2D7F: unicode.Tifinagh, 0xAAF6: unicode.Meetei_Mayek, 0x1107F: unicode.Brahmi, 0x11133: unicode.Chakma,
	0x113D0: unicode.Tulu_Tigalari, 0x1193E: unicode.Dives_Akuru, 0x11A47: unicode.Zanabazar_Square, 0x11A99: unicode.Soyombo,
	0x11D45: unicode.Masaram_Gondi, 0x11D97: unicode.Gunjala_Gondi, 0x11F42: unicode.Kawi,
}

var changesSign = &unicode.RangeTable{
	R32: []unicode.Range32{
		{Lo: 0x10A3F, Hi: 0x10A3F, Stride: 1},
		{Lo: 0x13440, Hi: 0x13440, Stride: 1},
		{Lo: 0x13447, Hi: 0x13455, Stride: 1},
		{Lo: 0x1BC9D, Hi: 0x1BC9D, Stride: 1},
		{Lo: signFills, Hi: signFillsEnd, Stride: 1},
		{Lo: signTurns, Hi: signTurnsEnd, Stride: 1},
	},
}

const (
	signFills    = 0x1DA9B
	signFillsEnd = 0x1DA9F
	signTurns    = 0x1DAA1
	signTurnsEnd = 0x1DAAF
)

var changedScripts = []*unicode.RangeTable{unicode.Kharoshthi, unicode.Egyptian_Hieroglyphs, unicode.Duployan, unicode.SignWriting}

func sameScript(a, b rune, scripts []*unicode.RangeTable) bool {
	for _, script := range scripts {
		if unicode.Is(script, a) {
			return unicode.Is(script, b)
		}
	}
	return false
}

func turnsAFilledSign(before, r rune) bool {
	return before >= signFills && before <= signFillsEnd && r >= signTurns && r <= signTurnsEnd
}

func seenInItsPlace(runes []rune, i int) bool {
	var before, next rune
	if i > 0 {
		before = runes[i-1]
	}
	if i+1 < len(runes) {
		next = runes[i+1]
	}
	r := runes[i]
	if script, joins := joinsSigns[r]; joins {
		return unicode.Is(script, before) && unicode.Is(script, next) && (unicode.IsLetter(next) || unicode.IsNumber(next))
	}
	if unicode.Is(changesSign, r) {
		return sameScript(r, before, changedScripts) && (!unicode.Is(unicode.Mn, before) || turnsAFilledSign(before, r))
	}
	return true
}
