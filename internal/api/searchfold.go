package api

// The folding of names for the search: the same as the name index's
// (nodes_name_fts, tokenize = 'trigram remove_diacritics 1'), so that a
// 2-character query, which the index cannot answer, finds what a longer one
// would, and so that the search can tell an exact name from a prefix.
// SQLite lowercases each character and takes the accent off the Latin
// letters that carry one (é, Ç, ŵ), and it drops a combining mark ("e" +
// U+0301 is "e"). foldDiff holds the characters where that differs from
// unicode.ToLower; TestSearchFoldMatchesSQLite checks every character
// against SQLite and rewrites searchfold_table.go when ORRBY_GEN_FOLD=1.

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// foldRune is what the name index makes of r; 0 when it drops it.
func foldRune(r rune) rune {
	if r < utf8.RuneSelf {
		if 'A' <= r && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}
	if i := sort.Search(len(foldDiff), func(i int) bool { return foldDiff[i][0] >= r }); i < len(foldDiff) && foldDiff[i][0] == r {
		return foldDiff[i][1]
	}
	return unicode.ToLower(r)
}

// foldName folds a name or a query the way the name index does.
func foldName(s string) string {
	ascii := true
	for i := 0; i < len(s); i++ {
		if c := s[i]; c >= utf8.RuneSelf || ('A' <= c && c <= 'Z') {
			ascii = false
			break
		}
	}
	if ascii {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if f := foldRune(r); f != 0 {
			b.WriteRune(f)
		}
	}
	return b.String()
}
