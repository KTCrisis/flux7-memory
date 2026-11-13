package memory

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// naturalizeFTSQuery converts a natural-language question into an FTS5
// query that an agent can sensibly hand to memory_search without knowing
// FTS5 quirks (default AND, no stemming, literal stop words).
//
// Pipeline :
//  1. Lowercase + extract tokens of letters and digits, accents included
//     ("mémoire" stays whole; FTS5's unicode61 tokenizer folds the accent
//     on both sides, so it matches "memoire" too)
//  2. Drop English stop words, French ones when the question is French
//     (it holds a French-only word), and tokens shorter than 3 chars
//  3. Deduplicate preserving order
//  4. Append a trailing "*" for tokens >= 4 chars (cheap stemming)
//  5. Join with " OR " so FTS5 returns anything that matches at least one
//     meaningful keyword ; BM25 then ranks by the number of hits and
//     proximity
//
// If the pipeline produces no keywords (pathological short input), the
// original query is returned unchanged so the caller still gets a meaningful
// error from FTS5 rather than silent emptiness.
//
// Agents that already know how to write FTS5 queries can opt out by passing
// mode="raw" (the default). This function is only invoked when the caller
// asks for mode="natural".
func naturalizeFTSQuery(q string) string {
	tokens := tokenRe.FindAllString(strings.ToLower(q), -1)
	isFrench := false
	for _, t := range tokens {
		if _, ok := frenchMarkers[t]; ok {
			isFrench = true
			break
		}
	}
	seen := make(map[string]struct{}, len(tokens))
	out := make([]string, 0, len(tokens))
	for _, t := range tokens {
		if _, ok := stopWords[t]; ok {
			continue
		}
		if _, ok := frenchStopWords[t]; ok && isFrench {
			continue
		}
		if utf8.RuneCountInString(t) < 3 {
			continue
		}
		if _, dup := seen[t]; dup {
			continue
		}
		seen[t] = struct{}{}
		// Wildcard stemming : paint* matches paint, painted, painting.
		// Skip for very short tokens to avoid matching anything.
		if utf8.RuneCountInString(t) >= 4 {
			t = t + "*"
		}
		out = append(out, t)
		// Hard cap to avoid over-broadening on long questions.
		if len(out) >= 12 {
			break
		}
	}
	if len(out) == 0 {
		return q
	}
	return strings.Join(out, " OR ")
}

// Letters and digits of any script: an ASCII class cut "mémoire" into "m"
// and "moire", and neither matches the indexed word.
var tokenRe = regexp.MustCompile(`[\p{L}\p{N}]+`)

// stopWords is a minimal English stop-word list. Conservative by design :
// it strips only words that almost never carry retrieval signal. Domain
// vocabulary, proper nouns, verbs with content are kept.
var stopWords = map[string]struct{}{
	"a": {}, "an": {}, "the": {},
	"is": {}, "are": {}, "was": {}, "were": {}, "be": {}, "been": {}, "being": {},
	"do": {}, "does": {}, "did": {}, "doing": {}, "done": {},
	"have": {}, "has": {}, "had": {}, "having": {},
	"what": {}, "when": {}, "where": {}, "who": {}, "whom": {}, "whose": {},
	"why": {}, "how": {}, "which": {},
	"this": {}, "that": {}, "these": {}, "those": {},
	"i": {}, "you": {}, "he": {}, "she": {}, "we": {}, "they": {}, "it": {},
	"me": {}, "him": {}, "her": {}, "us": {}, "them": {},
	"my": {}, "your": {}, "his": {}, "our": {}, "their": {}, "its": {},
	"to": {}, "from": {}, "of": {}, "in": {}, "on": {}, "at": {}, "by": {},
	"for": {}, "with": {}, "about": {}, "as": {}, "into": {}, "through": {},
	"and": {}, "or": {}, "but": {}, "not": {}, "no": {}, "nor": {}, "so": {}, "yet": {},
	"if": {}, "then": {}, "than": {}, "because": {},
	"will": {}, "would": {}, "could": {}, "should": {}, "may": {}, "might": {}, "can": {},
	"get": {}, "got": {}, "go": {}, "went": {}, "gone": {},
	"come": {}, "came": {}, "make": {}, "made": {}, "take": {}, "took": {},
	"say": {}, "said": {}, "says": {},
}

// frenchMarkers are French function words that are not English words. One
// of them in the question turns on frenchStopWords; an English question
// never meets them, so "car", "son" or "plus" stay searchable there.
var frenchMarkers = map[string]struct{}{
	"les": {}, "une": {}, "des": {}, "aux": {},
	"sont": {}, "suis": {}, "sommes": {}, "êtes": {}, "été": {}, "être": {},
	"ont": {}, "avons": {}, "avez": {},
	"que": {}, "qui": {}, "quoi": {}, "quel": {}, "quelle": {}, "quels": {}, "quelles": {},
	"quand": {}, "pourquoi": {}, "combien": {},
	"cette": {}, "ces": {}, "ça": {}, "cela": {}, "ceci": {},
	"elles": {}, "ils": {}, "nous": {}, "vous": {}, "moi": {}, "toi": {},
	"leur": {}, "leurs": {}, "mes": {}, "tes": {}, "ses": {}, "notre": {}, "votre": {}, "vos": {},
	"dans": {}, "sur": {}, "avec": {}, "chez": {}, "mais": {}, "donc": {}, "très": {},
	"toutes": {}, "peux": {}, "peut": {}, "veux": {}, "sais": {},
}

// frenchStopWords are dropped only from a French question: the markers, and
// words that are French function words but also English words ("car",
// "son", "plus", "est", "par"). Without them a French question matched every
// French entry on "est", "sur", "par" and outranked the entries naming what
// was asked.
var frenchStopWords = func() map[string]struct{} {
	m := map[string]struct{}{
		"est": {}, "par": {}, "pour": {}, "pas": {}, "car": {}, "son": {}, "ton": {}, "mon": {},
		"plus": {}, "moins": {}, "dire": {}, "sans": {}, "tout": {}, "tous": {}, "toute": {},
		"nos": {}, "lui": {}, "elle": {}, "fait": {}, "faire": {}, "avoir": {}, "comment": {},
		"comme": {}, "vers": {}, "sous": {}, "dont": {}, "entre": {}, "cet": {},
	}
	for w := range frenchMarkers {
		m[w] = struct{}{}
	}
	return m
}()
