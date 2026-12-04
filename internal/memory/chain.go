package memory

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// The markdown workspace is a hash chain. Every entry mem7 writes (a store,
// a deletion, a deletion by tags) carries the seal of the entry before it
// (`prev:`) and its own (`hash:`), computed over its parsed fields. Change an
// entry, drop one, or reorder them, and `mem7 verify` points at the first
// place the chain no longer holds.
//
// With a key (MEM7_CHAIN_KEY), the seal is an HMAC-SHA256: whoever edits the
// workspace without the key cannot reseal what follows. Without one it is a
// plain SHA-256, which catches accidents and careless edits, not a forger.
//
// A key changes by a rekey entry (`mem7 rekey`): sealed with the new key over
// the last seal of the old one, it closes the old key's stretch, so a holder
// of the retired key can neither reseal what came before nor append after.
// Verify takes the current key and the retired ones, and requires the chain
// to end under the current key.
//
// Entries written before the chain existed carry no seal; the chain starts
// at the first sealed entry, and verify counts the older ones as legacy.

// chainVersion prefixes the sealed text, so the format can evolve.
const chainVersion = "mem7-chain-v1"

// canonical is the text an entry's seal covers: its fields as mem7 parses
// them, in a fixed order, after the previous seal. Whitespace around the
// envelope does not count; any change to a value does.
func canonical(e mdEntry, prev string) string {
	var sb strings.Builder
	field := func(k, v string) {
		sb.WriteString(k)
		sb.WriteByte('=')
		sb.WriteString(strconv.Quote(v))
		sb.WriteByte('\n')
	}
	ts := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.UTC().Format(time.RFC3339)
	}
	field("v", chainVersion)
	field("prev", prev)
	field("op", e.Op)
	field("entity", e.Entity)
	field("predicate", e.Predicate)
	field("agent", e.Agent)
	field("trace", e.TraceID)
	field("tags", strings.Join(e.Tags, ","))
	field("ttl", strconv.Itoa(e.TTL))
	field("created", ts(e.Created))
	field("updated", ts(e.Updated))
	field("deleted", ts(e.Deleted))
	field("body", e.Body)
	// added with bi-temporal facts: only present when set, so the seals of
	// entries written before them do not change
	if !e.ValidFrom.IsZero() {
		field("valid_from", ts(e.ValidFrom))
	}
	if !e.ValidTo.IsZero() {
		field("valid_to", ts(e.ValidTo))
	}
	if e.Key != "" { // rekey entries only
		field("key", e.Key)
	}
	return sb.String()
}

// seal is an entry's hash: HMAC-SHA256 with the key, SHA-256 without.
func seal(key []byte, e mdEntry, prev string) string {
	text := []byte(canonical(e, prev))
	if len(key) > 0 {
		m := hmac.New(sha256.New, key)
		m.Write(text)
		return hex.EncodeToString(m.Sum(nil))
	}
	sum := sha256.Sum256(text)
	return hex.EncodeToString(sum[:])
}

// keyID names a key without revealing it: 16 hex digits of an HMAC of a
// fixed label. The empty key, plain SHA-256 seals, is "none".
func keyID(key []byte) string {
	if len(key) == 0 {
		return "none"
	}
	m := hmac.New(sha256.New, key)
	m.Write([]byte("mem7-chain-key-id"))
	return hex.EncodeToString(m.Sum(nil))[:16]
}

// appendSealed seals a formatted entry against the chain head, writes it,
// and moves the head only once the write succeeded.
func (w *markdownWriter) appendSealed(when time.Time, block string) (string, int, error) {
	return w.appendSealedWith(w.key, when, block)
}

// appendRekey hands the chain to newKey: the rekey entry is sealed with it,
// and so is every entry after.
func (w *markdownWriter) appendRekey(newKey []byte, agent string, when time.Time) error {
	if _, _, err := w.appendSealedWith(newKey, when, formatRekeyEntry(keyID(newKey), agent, when)); err != nil {
		return err
	}
	w.key = newKey
	return nil
}

func (w *markdownWriter) appendSealedWith(key []byte, when time.Time, block string) (string, int, error) {
	entries, err := parseEntries(strings.NewReader(block), "")
	if err != nil || len(entries) != 1 {
		return "", 0, fmt.Errorf("seal: entry does not parse back (%v)", err)
	}
	h := seal(key, entries[0], w.head)

	// the seal goes last in the envelope, before its closing fence
	open := strings.Index(block, envelopeOpen+"\n")
	if open < 0 {
		return "", 0, fmt.Errorf("seal: no envelope")
	}
	closing := strings.Index(block[open+len(envelopeOpen)+1:], envelopeEnd+"\n")
	if closing < 0 {
		return "", 0, fmt.Errorf("seal: unterminated envelope")
	}
	at := open + len(envelopeOpen) + 1 + closing
	var lines strings.Builder
	if w.head != "" {
		lines.WriteString("prev: " + w.head + "\n")
	}
	lines.WriteString("hash: " + h + "\n")
	sealed := block[:at] + lines.String() + block[at:]

	path, line, err := w.appendToDaily(when, sealed)
	if err != nil {
		return "", 0, err
	}
	w.head = h
	return path, line, nil
}

// loadHead sets the chain head to the last sealed entry of the workspace.
func (w *markdownWriter) loadHead() error {
	files, err := listDailyFiles(w.root)
	if err != nil {
		return err
	}
	for i := len(files) - 1; i >= 0; i-- {
		entries, err := parseDailyFile(files[i])
		if err != nil {
			return err
		}
		for j := len(entries) - 1; j >= 0; j-- {
			if entries[j].Hash != "" {
				w.head = entries[j].Hash
				return nil
			}
		}
	}
	return nil
}

// ChainReport is what VerifyChain found.
type ChainReport struct {
	Entries int  `json:"entries"` // entries read
	Legacy  int  `json:"legacy"`  // entries before the chain started (no seal)
	Sealed  int  `json:"sealed"`  // entries whose seal holds
	Keyed   bool `json:"keyed"`   // seals were checked with a key (HMAC)
	Rekeys  int  `json:"rekeys"`  // key rotations crossed
	// Key is the id of the key the chain ends under ("none": plain SHA-256).
	Key string `json:"key"`
	// Break is the first place the chain does not hold; nil when it holds.
	Break *ChainBreak `json:"break"`
}

// ChainBreak locates the first entry the chain does not vouch for.
type ChainBreak struct {
	File   string `json:"file"`
	Line   int    `json:"line"`
	Entity string `json:"entity"`
	Reason string `json:"reason"`
	// Undecided is set when no key was given and nothing in the workspace is a
	// plain SHA-256 seal: the chain is most likely sealed with a key, and the
	// check could not conclude either way. It is not evidence of a change.
	Undecided bool `json:"undecided,omitempty"`
}

// anyPlainSeal reports whether at least one sealed entry of the workspace is a
// plain SHA-256 seal, which tells an unkeyed chain from a keyed one when no key
// is at hand. A seal covers the entry's own fields and prev, so each entry is
// checked on its own.
func anyPlainSeal(files []string) bool {
	for _, file := range files {
		entries, err := parseDailyFile(file)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.Hash != "" && e.Op != "rekey" && seal(nil, e, e.Prev) == e.Hash {
				return true
			}
		}
	}
	return false
}

// VerifyChain walks every entry of the workspace in order and checks each
// seal against its fields and the seal before it. current is the key new
// entries are sealed with; retired holds the keys of earlier stretches. The
// first sealed entry may be under any of them (or none); after that a key
// changes only at a rekey entry, and the chain must end under current.
func VerifyChain(root string, current []byte, retired ...[]byte) (ChainReport, error) {
	r := ChainReport{Keyed: len(current) > 0}
	ring := map[string][]byte{keyID(nil): nil}
	for _, k := range retired {
		ring[keyID(k)] = k
	}
	ring[keyID(current)] = current
	files, err := listDailyFiles(root)
	if err != nil {
		return r, err
	}
	head, started := "", false
	var epoch []byte
	last := ChainBreak{}
	for _, file := range files {
		entries, err := parseDailyFile(file)
		if err != nil {
			return r, err
		}
		for _, e := range entries {
			r.Entries++
			if e.Hash == "" {
				if !started {
					r.Legacy++
					continue
				}
				r.Break = &ChainBreak{File: file, Line: e.SourceLine, Entity: e.Entity, Reason: "entry without a seal after the chain started"}
				return r, nil
			}
			if started && e.Prev != head {
				r.Break = &ChainBreak{File: file, Line: e.SourceLine, Entity: e.Entity, Reason: "does not follow the previous seal: an entry was removed, added or reordered before it"}
				return r, nil
			}
			if !started && e.Prev != "" {
				r.Break = &ChainBreak{File: file, Line: e.SourceLine, Entity: e.Entity, Reason: "the first sealed entry points to a predecessor that is missing"}
				return r, nil
			}
			switch {
			case e.Op == "rekey":
				next, ok := ring[e.Key]
				if !ok {
					r.Break = &ChainBreak{File: file, Line: e.SourceLine, Entity: e.Entity, Reason: "rotates to key " + e.Key + ", which is neither MEM7_CHAIN_KEY nor in MEM7_CHAIN_KEYS_RETIRED"}
					return r, nil
				}
				if seal(next, e, e.Prev) != e.Hash {
					r.Break = &ChainBreak{File: file, Line: e.SourceLine, Entity: e.Entity, Reason: "rekey entry not sealed by the key it names"}
					return r, nil
				}
				epoch = next
				r.Rekeys++
			case !started:
				found := false
				for _, k := range ring {
					if seal(k, e, e.Prev) == e.Hash {
						epoch, found = k, true
						break
					}
				}
				if !found {
					// With no key at all and not one plain seal in the workspace, the
					// chain is sealed with a key we were not given: say so instead of
					// reporting a change (void, 2026-12-04: a verify run outside the
					// service's environment read as a broken chain).
					if len(current) == 0 && len(retired) == 0 && !anyPlainSeal(files) {
						r.Break = &ChainBreak{File: file, Line: e.SourceLine, Entity: e.Entity, Undecided: true,
							Reason: "no key was given and no entry is a plain SHA-256 seal: the chain is sealed with a key, set MEM7_CHAIN_KEY to check it"}
						return r, nil
					}
					reason := "content changed since it was sealed"
					if len(ring) == 1 {
						reason += " (or it was sealed with a key: set MEM7_CHAIN_KEY)"
					} else {
						reason += " (or it was sealed with a key not given: add it to MEM7_CHAIN_KEYS_RETIRED)"
					}
					r.Break = &ChainBreak{File: file, Line: e.SourceLine, Entity: e.Entity, Reason: reason}
					return r, nil
				}
			case seal(epoch, e, e.Prev) != e.Hash:
				reason := "content changed since it was sealed"
				for id, k := range ring {
					if id != keyID(epoch) && seal(k, e, e.Prev) == e.Hash {
						reason = "sealed with key " + id + " while the chain is under key " + keyID(epoch) + ": the key changed without mem7 rekey"
						break
					}
				}
				if len(ring) == 1 {
					reason += " (or it was sealed with a key: set MEM7_CHAIN_KEY)"
				}
				r.Break = &ChainBreak{File: file, Line: e.SourceLine, Entity: e.Entity, Reason: reason}
				return r, nil
			}
			started, head = true, e.Hash
			last = ChainBreak{File: file, Line: e.SourceLine, Entity: e.Entity}
			r.Sealed++
		}
	}
	if started {
		r.Key = keyID(epoch)
		// A chain left under a retired key could be extended by whoever
		// still holds it: the current key must be the one in force.
		if r.Key != keyID(current) {
			last.Reason = "the chain ends under key " + r.Key + ", not under MEM7_CHAIN_KEY (" + keyID(current) + "): run mem7 rekey with the old key, or set it back"
			r.Break = &last
		}
	}
	return r, nil
}

// SetChainKey makes new seals HMACs with key. Call before the first write.
func (s *Store) SetChainKey(key []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.md.key = key
}

// SetRetiredKeys gives verification the keys of earlier stretches of the
// chain. They never seal anything.
func (s *Store) SetRetiredKeys(keys ...[]byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.retired = keys
}

// VerifyChain checks the workspace's chain with the store's keys.
func (s *Store) VerifyChain() (ChainReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return VerifyChain(s.dir, s.md.key, s.retired...)
}

// Rekey hands the chain to newKey. It refuses unless the chain holds and
// ends under the current key: a rekey vouches for what came before, so it
// must not seal over a break. No other process may write the workspace
// meanwhile (stop the daemon): its head would go stale.
func (s *Store) Rekey(newKey []byte, agent string) (ChainReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(newKey) == 0 {
		return ChainReport{}, fmt.Errorf("rekey: the new key is empty; without a key anyone could reseal the chain")
	}
	if keyID(newKey) == keyID(s.md.key) {
		return ChainReport{}, fmt.Errorf("rekey: the new key is the current one")
	}
	r, err := VerifyChain(s.dir, s.md.key, s.retired...)
	if err != nil {
		return r, err
	}
	if r.Break != nil {
		return r, fmt.Errorf("rekey: the chain does not hold at %s:%d: %s", r.Break.File, r.Break.Line, r.Break.Reason)
	}
	old := s.md.key
	if err := s.md.appendRekey(newKey, agent, time.Now().UTC()); err != nil {
		return r, err
	}
	s.retired = append(append([][]byte{}, s.retired...), old)
	return VerifyChain(s.dir, newKey, s.retired...)
}
