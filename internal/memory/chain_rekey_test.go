package memory

import (
	"os"
	"strings"
	"testing"
	"time"
)

var (
	k1 = []byte("first-key")
	k2 = []byte("second-key")
)

func mustRekey(t *testing.T, s *Store, key []byte) ChainReport {
	t.Helper()
	r, err := s.Rekey(key, "test")
	if err != nil {
		t.Fatal(err)
	}
	if r.Break != nil {
		t.Fatalf("after rekey: %+v", r.Break)
	}
	return r
}

func TestRekeyKeepsThePast(t *testing.T) {
	s := newStore(t)
	s.SetChainKey(k1)
	storeOK(t, s, "a", "one", Caller{})
	storeOK(t, s, "b", "two", Caller{})
	r := mustRekey(t, s, k2)
	if r.Rekeys != 1 || r.Key != keyID(k2) || r.Sealed != 3 {
		t.Fatalf("report after rekey: %+v", r)
	}
	storeOK(t, s, "c", "three", Caller{}) // sealed with the new key

	if r, _ := VerifyChain(s.dir, k2, k1); r.Break != nil || r.Sealed != 4 {
		t.Fatalf("current + retired key: %+v (break %+v)", r, r.Break)
	}
	if r, _ := VerifyChain(s.dir, k2); r.Break == nil {
		t.Fatal("without the retired key, the old stretch must not verify")
	}
	if r, _ := VerifyChain(s.dir, k1); r.Break == nil {
		t.Fatal("the rekey entry names a key the ring lacks: must break")
	}

	// a reopened store keeps writing under the new key
	_ = s.Close()
	s2, err := NewStore(s.dir, 1000)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	s2.SetChainKey(k2)
	s2.SetRetiredKeys(k1)
	storeOK(t, s2, "d", "four", Caller{})
	if r, _ := s2.VerifyChain(); r.Break != nil {
		t.Fatalf("after reopen: %+v", r.Break)
	}
	// the rekey entry is not a memory: a replay finds the four facts only
	if n, err := s2.Rescan(); err != nil || n != 4 {
		t.Fatalf("rescan: %d facts, %v; want 4", n, err)
	}
	if r, _ := s2.VerifyChain(); r.Break != nil {
		t.Fatalf("after rescan: %+v", r.Break)
	}
}

func TestRekeyFromNoKey(t *testing.T) {
	s := newStore(t)
	storeOK(t, s, "a", "sealed with SHA-256", Caller{})
	mustRekey(t, s, k1)
	storeOK(t, s, "b", "sealed with k1", Caller{})
	if r, _ := VerifyChain(s.dir, k1); r.Break != nil || r.Rekeys != 1 {
		t.Fatalf("a keyless stretch then k1: %+v (break %+v)", r, r.Break)
	}
}

// Whoever holds the retired key edits an entry before the rotation and
// reseals it: the rekey entry, sealed with the new key, no longer follows.
func TestRetiredKeyCannotResealThePast(t *testing.T) {
	s := newStore(t)
	s.SetChainKey(k1)
	storeOK(t, s, "a", "the agent may read the repo", Caller{})
	mustRekey(t, s, k2)

	f := dailyFile(t, s.dir)
	entries, _ := parseDailyFile(f)
	forged := entries[0]
	forged.Body = strings.Replace(forged.Body, "may read", "may write", 1)
	data, _ := os.ReadFile(f)
	text := strings.Replace(string(data), "may read", "may write", 1)
	text = strings.Replace(text, entries[0].Hash, seal(k1, forged, ""), 1)
	_ = os.WriteFile(f, []byte(text), 0o644)

	r, _ := VerifyChain(s.dir, k2, k1)
	if r.Break == nil || r.Break.Entity != "[chain rekey]" || !strings.Contains(r.Break.Reason, "previous seal") {
		t.Fatalf("a resealed past must break at the rekey entry: %+v", r.Break)
	}
}

// Whoever holds the retired key appends after the rotation.
func TestRetiredKeyCannotAppend(t *testing.T) {
	s := newStore(t)
	s.SetChainKey(k1)
	storeOK(t, s, "a", "one", Caller{})
	mustRekey(t, s, k2)

	w := newMarkdownWriter(s.dir)
	if err := w.loadHead(); err != nil {
		t.Fatal(err)
	}
	w.key = k1
	if err := w.AppendDelete("a", "intruder", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	r, _ := VerifyChain(s.dir, k2, k1)
	if r.Break == nil || !strings.Contains(r.Break.Reason, "without mem7 rekey") {
		t.Fatalf("an append with the retired key must break: %+v", r.Break)
	}
}

// The key changed in the environment, without a rekey entry.
func TestKeyChangedWithoutRekey(t *testing.T) {
	s := newStore(t)
	s.SetChainKey(k1)
	storeOK(t, s, "a", "one", Caller{})
	s.SetChainKey(k2)
	storeOK(t, s, "b", "two", Caller{})
	r, _ := VerifyChain(s.dir, k2, k1)
	if r.Break == nil || !strings.Contains(r.Break.Reason, "without mem7 rekey") {
		t.Fatalf("want a break naming the missing rekey: %+v", r.Break)
	}
}

// Left under a retired key, the chain could be extended by its holder.
func TestChainMustEndUnderTheCurrentKey(t *testing.T) {
	s := newStore(t)
	s.SetChainKey(k1)
	storeOK(t, s, "a", "one", Caller{})
	r, _ := VerifyChain(s.dir, k2, k1)
	if r.Break == nil || !strings.Contains(r.Break.Reason, "ends under key") {
		t.Fatalf("want a break: chain under a retired key: %+v", r.Break)
	}
}

func TestRekeyRefuses(t *testing.T) {
	s := newStore(t)
	s.SetChainKey(k1)
	storeOK(t, s, "a", "the agent may read the repo", Caller{})
	if _, err := s.Rekey(nil, "test"); err == nil {
		t.Fatal("a rekey to no key must be refused")
	}
	if _, err := s.Rekey(k1, "test"); err == nil {
		t.Fatal("a rekey to the current key must be refused")
	}
	f := dailyFile(t, s.dir)
	data, _ := os.ReadFile(f)
	_ = os.WriteFile(f, []byte(strings.Replace(string(data), "may read", "may write", 1)), 0o644)
	if _, err := s.Rekey(k2, "test"); err == nil || !strings.Contains(err.Error(), "does not hold") {
		t.Fatalf("a rekey must not seal over a break: %v", err)
	}
}

// A "key:" line in an entry that is not a rekey stays out of its seal.
func TestKeyLineOnlyCountsInRekeyEntries(t *testing.T) {
	block := "\n## a\n\n```mem7\nop: store\nkey: whatever\ncreated: 2026-10-17T00:00:00Z\nupdated: 2026-10-17T00:00:00Z\n```\n\nv\n\n---\n"
	entries, err := parseEntries(strings.NewReader(block), "")
	if err != nil || len(entries) != 1 || entries[0].Key != "" {
		t.Fatalf("entries %+v %v", entries, err)
	}
}
