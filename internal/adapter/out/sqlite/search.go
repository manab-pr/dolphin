package sqlite

import (
	"strings"
	"unicode"
)

// anyWordMatch turns free text into an FTS5 query that matches any of its
// words, leaving out common English words, as PostgreSQL's English text
// search does. Agents ask in natural language, where requiring every word
// would find almost nothing. It returns "" when no word is left.
//
// Each word is quoted, so nothing in the text is read as FTS5 syntax. The
// index's Porter stemmer applies to the quoted words too, so "keys"
// matches "key".
func anyWordMatch(text string) string {
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	terms := make([]string, 0, len(words))
	for _, w := range words {
		if _, stop := stopWords[w]; stop {
			continue
		}
		terms = append(terms, `"`+w+`"`)
	}
	return strings.Join(terms, " OR ")
}

// stopWords is PostgreSQL's English stop-word list (the Snowball list), so
// that both adapters ignore the same words.
var stopWords = func() map[string]struct{} {
	m := map[string]struct{}{}
	for w := range strings.FieldsSeq(`
		i me my myself we our ours ourselves you your yours yourself yourselves
		he him his himself she her hers herself it its itself they them their
		theirs themselves what which who whom this that these those am is are
		was were be been being have has had having do does did doing a an the
		and but if or because as until while of at by for with about against
		between into through during before after above below to from up down in
		out on off over under again further then once here there when where why
		how all any both each few more most other some such no nor not only own
		same so than too very s t can will just don should now`) {
		m[w] = struct{}{}
	}
	return m
}()
