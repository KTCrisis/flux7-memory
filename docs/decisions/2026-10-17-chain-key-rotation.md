# The chain key rotates by a rekey entry

- **Problem**: the chain is sealed with `MEM7_CHAIN_KEY` and nothing allowed changing it; a new key broke `mem7 verify` on every earlier entry, so a leaked key (one was printed in a session on 2026-10-17) could only be kept or the chain restarted.
- **Decision**: `mem7 rekey` appends a rekey entry naming the new key by id and sealed with it over the last seal of the old one; `MEM7_CHAIN_KEYS_RETIRED` holds earlier keys for verification only; verify changes key only at a rekey entry and requires the chain to end under the current key.
- **Why**: the rekey entry closes the old key's stretch, so its holder can neither reseal the past (the rekey no longer follows) nor append after it, and a chain left under a retired key is reported; keys are named by an HMAC id, never written. It also moves a keyless chain to a key.
- **Where**: `internal/memory/chain.go` (`keyID`, `appendRekey`, `VerifyChain`, `Store.Rekey`), `markdown.go` (`formatRekeyEntry`, `key:` parsed in rekey entries only), `cmd/mem7/main.go` (`rekey`, `retiredKeys`, chain check at startup); tests in `chain_rekey_test.go`.
