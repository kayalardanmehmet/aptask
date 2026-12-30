package protocol

import (
	"regexp"
	"strings"
	"unicode"
)

var nonSlugAlnumRe = regexp.MustCompile(`[^a-z0-9]+`)

// translitMap maps common Turkish and European Latin characters to clean ASCII equivalents.
// Both uppercase and lowercase are listed explicitly so transliteration runs before ToLower
// (preventing Go's strings.ToLower("İ") -> "i\u0307" from splitting words on combining marks).
var translitMap = map[rune]string{
	// Turkish
	'ç': "c", 'Ç': "c",
	'ğ': "g", 'Ğ': "g",
	'ı': "i", 'İ': "i",
	'ö': "o", 'Ö': "o",
	'ş': "s", 'Ş': "s",
	'ü': "u", 'Ü': "u",

	// German
	'ä': "a", 'Ä': "a",
	'ß': "ss", 'ẞ': "ss",

	// Spanish, French, Portuguese, Nordic, Central/Eastern European Latin
	'á': "a", 'Á': "a", 'à': "a", 'À': "a", 'â': "a", 'Â': "a", 'ã': "a", 'Ã': "a", 'å': "a", 'Å': "a", 'ā': "a", 'Ā': "a", 'ă': "a", 'Ă': "a", 'ą': "a", 'Ą': "a",
	'æ': "ae", 'Æ': "ae",
	'ć': "c", 'Ć': "c", 'č': "c", 'Č': "c", 'ĉ': "c", 'Ĉ': "c",
	'ď': "d", 'Ď': "d", 'đ': "d", 'Đ': "d", 'ð': "d", 'Ð': "d",
	'é': "e", 'É': "e", 'è': "e", 'È': "e", 'ê': "e", 'Ê': "e", 'ë': "e", 'Ë': "e", 'ē': "e", 'Ē': "e", 'ě': "e", 'Ě': "e", 'ę': "e", 'Ę': "e",
	'í': "i", 'Í': "i", 'ì': "i", 'Ì': "i", 'î': "i", 'Î': "i", 'ï': "i", 'Ï': "i", 'ī': "i", 'Ī': "i",
	'ł': "l", 'Ł': "l", 'ľ': "l", 'Ľ': "l",
	'ñ': "n", 'Ñ': "n", 'ń': "n", 'Ń': "n", 'ň': "n", 'Ň': "n",
	'ó': "o", 'Ó': "o", 'ò': "o", 'Ò': "o", 'ô': "o", 'Ô': "o", 'õ': "o", 'Õ': "o", 'ø': "o", 'Ø': "o", 'ō': "o", 'Ō': "o", 'ő': "o", 'Ő': "o",
	'œ': "oe", 'Œ': "oe",
	'ř': "r", 'Ř': "r", 'ŕ': "r", 'Ŕ': "r",
	'ś': "s", 'Ś': "s", 'š': "s", 'Š': "s",
	'ť': "t", 'Ť': "t", 'þ': "th", 'Þ': "th",
	'ú': "u", 'Ú': "u", 'ù': "u", 'Ù': "u", 'û': "u", 'Û': "u", 'ū': "u", 'Ū': "u", 'ů': "u", 'Ů': "u", 'ű': "u", 'Ű': "u",
	'ý': "y", 'Ý': "y", 'ÿ': "y", 'Ÿ': "y",
	'ź': "z", 'Ź': "z", 'ż': "z", 'Ż': "z", 'ž': "z", 'Ž': "z",
}

// TransliterateASCII converts Turkish and European Latin characters to lowercase ASCII
// and strips combining diacritical marks (e.g. NFD decomposed accents).
func TransliterateASCII(input string) string {
	var b strings.Builder
	b.Grow(len(input))
	for _, r := range input {
		if repl, ok := translitMap[r]; ok {
			b.WriteString(repl)
			continue
		}
		if unicode.Is(unicode.Mn, r) {
			// Drop combining diacritical marks (U+0300..U+036F etc.) so NFD input stays clean.
			continue
		}
		if r >= 'A' && r <= 'Z' {
			b.WriteRune(r + ('a' - 'A'))
			continue
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

// Slugify produces a clean lowercase ASCII URL/branch-safe slug with Latin/Turkish transliteration.
// If maxLen > 0, the slug is truncated to at most maxLen bytes without trailing dashes.
// If the result is empty, fallback is returned (defaulting to "item" if fallback is empty).
func Slugify(input string, maxLen int, fallback string) string {
	s := TransliterateASCII(strings.TrimSpace(input))
	s = nonSlugAlnumRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if maxLen > 0 && len(s) > maxLen {
		s = strings.TrimRight(s[:maxLen], "-")
	}
	if s == "" {
		if fallback != "" {
			return fallback
		}
		return "item"
	}
	return s
}
