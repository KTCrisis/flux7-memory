package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/KTCrisis/flux7-memory/internal/memory"
	"github.com/KTCrisis/flux7-memory/internal/transport"
)

// TestStdioRoundTrip drives the stdio loop end-to-end through a Local
// transport. It mirrors how Claude Code / agent-mesh talks to mem7 in
// default (stdio) mode.
func TestStdioRoundTrip(t *testing.T) {
	dir := t.TempDir()
	store, err := memory.NewStore(dir, 10000)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	local := transport.NewLocal(memory.NewDispatcher(store))

	messages := []rpcRequest{
		{JSONRPC: "2.0", ID: json.RawMessage(`1`), Method: "initialize"},
		{JSONRPC: "2.0", ID: json.RawMessage(`2`), Method: "tools/list"},
	}

	storeParams, _ := json.Marshal(map[string]any{
		"name":      "memory_store",
		"arguments": map[string]any{"key": "hello", "value": "world"},
	})
	messages = append(messages, rpcRequest{JSONRPC: "2.0", ID: json.RawMessage(`3`), Method: "tools/call", Params: storeParams})

	recallParams, _ := json.Marshal(map[string]any{
		"name":      "memory_recall",
		"arguments": map[string]any{"key": "hello"},
	})
	messages = append(messages, rpcRequest{JSONRPC: "2.0", ID: json.RawMessage(`4`), Method: "tools/call", Params: recallParams})

	var input bytes.Buffer
	for _, msg := range messages {
		data, _ := json.Marshal(msg)
		input.Write(data)
		input.WriteByte('\n')
	}

	var output bytes.Buffer
	if err := serveStdio(context.Background(), local, &input, &output); err != nil {
		t.Fatalf("serveStdio: %v", err)
	}

	respScanner := bufio.NewScanner(&output)
	var responses []rpcResponse
	for respScanner.Scan() {
		var resp rpcResponse
		if err := json.Unmarshal(respScanner.Bytes(), &resp); err == nil {
			responses = append(responses, resp)
		}
	}

	if len(responses) != 4 {
		t.Fatalf("expected 4 responses, got %d", len(responses))
	}

	if !strings.Contains(string(responses[3].Result), "world") {
		t.Fatalf("expected recall to contain 'world', got: %s", string(responses[3].Result))
	}
}

func TestDefaultListenIsLoopback(t *testing.T) {
	if !loopbackOnly(defaultListen) {
		t.Fatalf("default listen %q must stay on loopback: serve starts without a token", defaultListen)
	}
}

func TestLoopbackOnly(t *testing.T) {
	cases := map[string]bool{
		"127.0.0.1:9070":   true,
		"localhost:9070":   true,
		"[::1]:9070":       true,
		":9070":            false,
		"0.0.0.0:9070":     false,
		"192.168.1.1:9070": false,
		"[::]:9070":        false,
		"not an address":   false,
	}
	for addr, want := range cases {
		if got := loopbackOnly(addr); got != want {
			t.Errorf("loopbackOnly(%q) = %v, want %v", addr, got, want)
		}
	}
}

func TestVerifyVerdict(t *testing.T) {
	holds := memory.ChainReport{Entries: 3, Sealed: 3, Keyed: true, Key: "abc"}
	if out, code := verifyVerdict(holds, "HMAC"); code != 0 || !strings.Contains(out, "chain holds") {
		t.Errorf("holds: code %d, %q", code, out)
	}
	broken := memory.ChainReport{Entries: 3, Sealed: 1, Break: &memory.ChainBreak{File: "f.md", Line: 7, Entity: "a:k", Reason: "content changed since it was sealed"}}
	if out, code := verifyVerdict(broken, "SHA-256"); code != 1 || !strings.Contains(out, "BROKEN at f.md:7") {
		t.Errorf("broken: code %d, %q", code, out)
	}
	// No key: no count, no "BROKEN", a distinct status and the way to load the key.
	undecided := memory.ChainReport{Entries: 3, Break: &memory.ChainBreak{File: "f.md", Line: 7, Entity: "a:k", Undecided: true, Reason: "no key was given"}}
	out, code := verifyVerdict(undecided, "SHA-256")
	if code != 2 || strings.Contains(out, "BROKEN") || !strings.Contains(out, "NOT CHECKED") || !strings.Contains(out, "EnvironmentFile") {
		t.Errorf("undecided: code %d, %q", code, out)
	}
}
