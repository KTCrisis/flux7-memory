package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/KTCrisis/flux7-memory/internal/memory"
	"github.com/KTCrisis/flux7-memory/internal/transport"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "mem7:", err)
		os.Exit(1)
	}
}

// run is the top-level command dispatcher. Without arguments (or with
// unrecognised ones), mem7 runs as an MCP stdio server ; subcommands
// are `serve` (HTTP backend), `rescan` (rebuild the SQLite index from
// the markdown workspace) and `prune` (drop TTL-expired entries).
func run(args []string) error {
	if len(args) == 0 {
		return runStdio()
	}
	switch args[0] {
	case "serve":
		return runServe(args[1:])
	case "rescan":
		return runRescan(args[1:])
	case "prune":
		return runPrune(args[1:])
	case "verify":
		return runVerify(args[1:])
	case "rekey":
		return runRekey(args[1:])
	case "version", "--version", "-v":
		fmt.Println("mem7", memory.Version)
		return nil
	default:
		return fmt.Errorf("unknown subcommand %q (valid: serve, rescan, prune, verify, rekey, version)", args[0])
	}
}

func dataDir() string {
	if dir := os.Getenv("MEM7_DIR"); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return filepath.Join(home, ".mem7")
}

func maxEntriesFromEnv() int {
	if v := os.Getenv("MEM7_MAX_ENTRIES"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return 10000
}

func newStore() (*memory.Store, error) {
	s, err := memory.NewStore(dataDir(), maxEntriesFromEnv())
	if err != nil {
		return nil, err
	}
	if key := os.Getenv("MEM7_CHAIN_KEY"); key != "" {
		s.SetChainKey([]byte(key))
	}
	s.SetRetiredKeys(retiredKeys()...)
	if r, err := s.VerifyChain(); err == nil && r.Break != nil {
		// writing on would seal new entries over a break nobody sees
		if r.Break.Undecided {
			log.Printf("mem7 WARNING: the hash chain was not checked: %s", r.Break.Reason)
		} else {
			log.Printf("mem7 WARNING: the hash chain does not hold at %s:%d: %s", r.Break.File, r.Break.Line, r.Break.Reason)
		}
	}
	if url := os.Getenv("MEM7_EMBED_URL"); url != "" {
		model := os.Getenv("MEM7_EMBED_MODEL")
		if model == "" {
			model = "nomic-embed-text"
		}
		provider := os.Getenv("MEM7_EMBED_PROVIDER")
		key := os.Getenv("MEM7_EMBED_KEY")
		s.SetEmbedder(url, model, provider, key)
	}
	if url := os.Getenv("MEM7_RERANK_URL"); url != "" {
		model := os.Getenv("MEM7_RERANK_MODEL")
		if model == "" {
			model = "gemma4:e4b"
		}
		s.SetReranker(url, model)
	}
	return s, nil
}

func newDispatcher(store *memory.Store) *memory.Dispatcher {
	return memory.NewDispatcher(store)
}

// --- stdio mode ---

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func runStdio() error {
	addr := envOr("MEM7_LISTEN", "localhost:9070")
	if daemonRunning(addr) {
		token := os.Getenv("MEM7_TOKEN")
		return runStdioProxy(addr, token)
	}

	store, err := newStore()
	if err != nil {
		return err
	}
	defer store.Close()
	t := transport.NewLocal(newDispatcher(store))
	return serveStdio(context.Background(), t, os.Stdin, os.Stdout)
}

// serveStdio reads JSON-RPC requests line by line and writes responses
// line by line, routing every call through the supplied Transport.
func serveStdio(ctx context.Context, t transport.Transport, in io.Reader, out io.Writer) error {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 4*1024*1024), 4*1024*1024)
	writer := bufio.NewWriter(out)

	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal(line, &req); err != nil {
			continue
		}
		// Skip notifications (no ID).
		if len(req.ID) == 0 {
			continue
		}

		resp := rpcResponse{JSONRPC: "2.0", ID: req.ID}
		result, err := t.Call(ctx, req.Method, req.Params)
		if err != nil {
			code := -32603
			msg := err.Error()
			var rerr *memory.RPCError
			if errors.As(err, &rerr) {
				code = rerr.Code
				msg = rerr.Message
			}
			resp.Error = &rpcError{Code: code, Message: msg}
		} else {
			resp.Result = result
		}

		data, _ := json.Marshal(resp)
		_, _ = writer.Write(data)
		_ = writer.WriteByte('\n')
		_ = writer.Flush()
	}
	return scanner.Err()
}

// --- serve mode ---

func runServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	listen := fs.String("listen", envOr("MEM7_LISTEN", defaultListen), "address to listen on (\":9070\" for every interface)")
	token := fs.String("token", os.Getenv("MEM7_TOKEN"), "bearer token for authentication (empty = disabled, logs a warning)")
	scopes := fs.String("scopes", os.Getenv("MEM7_SCOPES"), "JSON file of read scopes per agent (empty = reads not scoped)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	logger := log.New(os.Stderr, "mem7 ", log.LstdFlags|log.Lmsgprefix)
	store, err := newStore()
	if err != nil {
		return err
	}
	defer store.Close()
	t := transport.NewLocal(newDispatcher(store))
	server := transport.NewHTTPServer(t, *token, logger)

	if *scopes != "" {
		sc, err := memory.LoadScopes(*scopes)
		if err != nil {
			return err
		}
		store.SetScopes(sc)
		logger.Printf("read scopes from %s (%d agents, %d administrators)", *scopes, len(sc.Read), len(sc.Admin))
	}
	if *token == "" {
		logger.Println("WARNING: serving without authentication (no --token / MEM7_TOKEN set)")
		if !loopbackOnly(*listen) {
			logger.Printf("WARNING: %s is reachable from other hosts: anyone on the network can read and write this memory", *listen)
		}
		if *scopes != "" {
			logger.Println("WARNING: scopes need a token: without one, no request can carry an identity, so nothing is scoped")
		}
	}
	logger.Printf("listening on %s (data dir %s)", *listen, dataDir())

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return server.ListenAndServe(ctx, *listen)
}

// defaultListen keeps the daemon on this machine: it starts without a token,
// so the default must not be reachable from the network.
const defaultListen = "127.0.0.1:9070"

// loopbackOnly reports whether addr binds a loopback host. An empty host
// (":9070") binds every interface.
func loopbackOnly(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil || host == "" {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// --- rescan mode ---

func runRescan(args []string) error {
	fs := flag.NewFlagSet("rescan", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	logger := log.New(os.Stderr, "mem7 ", log.LstdFlags|log.Lmsgprefix)
	store, err := newStore()
	if err != nil {
		return err
	}
	defer store.Close()

	logger.Printf("rescanning markdown workspace at %s ...", dataDir())
	n, err := store.Rescan()
	if err != nil {
		return err
	}
	logger.Printf("rescan complete, %d live entries in index", n)
	return nil
}

// --- prune mode ---

func runPrune(args []string) error {
	fs := flag.NewFlagSet("prune", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	logger := log.New(os.Stderr, "mem7 ", log.LstdFlags|log.Lmsgprefix)
	store, err := newStore()
	if err != nil {
		return err
	}
	defer store.Close()

	n, err := store.Prune()
	if err != nil {
		return err
	}
	logger.Printf("pruned %d TTL-expired entries from index", n)
	return nil
}

// --- verify mode ---

// retiredKeys reads MEM7_CHAIN_KEYS_RETIRED: the keys of earlier stretches
// of the chain, comma-separated. They verify, they never seal.
func retiredKeys() [][]byte {
	var keys [][]byte
	for _, k := range strings.Split(os.Getenv("MEM7_CHAIN_KEYS_RETIRED"), ",") {
		if k = strings.TrimSpace(k); k != "" {
			keys = append(keys, []byte(k))
		}
	}
	return keys
}

// runVerify walks the workspace's hash chain and reports the first entry it
// does not vouch for. Exit status 1 when the chain is broken.
func runVerify(args []string) error {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	key := []byte(os.Getenv("MEM7_CHAIN_KEY"))
	r, err := memory.VerifyChain(dataDir(), key, retiredKeys()...)
	if err != nil {
		return err
	}
	mode := "SHA-256 (no MEM7_CHAIN_KEY: catches edits, not a forger)"
	if r.Keyed {
		mode = "HMAC-SHA256 with MEM7_CHAIN_KEY"
	}
	out, code := verifyVerdict(r, mode)
	fmt.Print(out)
	if code != 0 {
		os.Exit(code)
	}
	return nil
}

// verifyVerdict words the report and picks the exit status: 0 the chain holds,
// 1 it is broken, 2 it could not be checked because the key is missing. The
// last case prints no count and no "BROKEN": nothing was established.
func verifyVerdict(r memory.ChainReport, mode string) (string, int) {
	if r.Break != nil && r.Break.Undecided {
		return fmt.Sprintf("NOT CHECKED: %s\n"+
			"first sealed entry: %s:%d (%s)\n"+
			"A daemon under systemd keeps the key in its environment file. Load it, then run again:\n"+
			"  set -a; . <EnvironmentFile of the service>; set +a; mem7 verify\n",
			r.Break.Reason, r.Break.File, r.Break.Line, r.Break.Entity), 2
	}
	head := fmt.Sprintf("%d entries: %d sealed, %d written before the chain\nseals: %s, key %s, %d rotation(s)\n", r.Entries, r.Sealed, r.Legacy, mode, r.Key, r.Rekeys)
	if r.Break != nil {
		return head + fmt.Sprintf("BROKEN at %s:%d (%s): %s\n", r.Break.File, r.Break.Line, r.Break.Entity, r.Break.Reason), 1
	}
	return head + "chain holds\n", 0
}

// --- rekey mode ---

// runRekey hands the chain from MEM7_CHAIN_KEY to MEM7_NEW_CHAIN_KEY. The
// daemon must be stopped: it keeps the chain head in memory.
func runRekey(args []string) error {
	fs := flag.NewFlagSet("rekey", flag.ContinueOnError)
	agent := fs.String("agent", "operator", "who rotates the key, recorded in the rekey entry")
	if err := fs.Parse(args); err != nil {
		return err
	}
	newKey := []byte(os.Getenv("MEM7_NEW_CHAIN_KEY"))
	if len(newKey) == 0 {
		return fmt.Errorf("rekey: set MEM7_NEW_CHAIN_KEY to the new key (MEM7_CHAIN_KEY holds the current one)")
	}
	store, err := newStore()
	if err != nil {
		return err
	}
	defer store.Close()
	r, err := store.Rekey(newKey, *agent)
	if err != nil {
		return err
	}
	if r.Break != nil {
		return fmt.Errorf("rekey written, but the chain does not verify: %s", r.Break.Reason)
	}
	fmt.Printf("chain handed to key %s (%d entries sealed, %d rotation(s))\n", r.Key, r.Sealed, r.Rekeys)
	fmt.Println("now: MEM7_CHAIN_KEY=<new key>, and add the old key to MEM7_CHAIN_KEYS_RETIRED; then start the daemon")
	return nil
}
