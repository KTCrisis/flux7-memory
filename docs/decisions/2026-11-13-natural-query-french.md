# Natural queries in French

- **Problem**: mode=natural tokenized with `[a-zA-Z0-9]+` and dropped only English stop words. "mémoire" became "m" + "moire" (no match), and "est", "sur", "par" ranked unrelated French entries above the ones naming what was asked (avatar7's pda found 1 of 7 GLaDOS visits).
- **Decision**: tokens are `[\p{L}\p{N}]+`, lengths counted in runes, plus a French stop-word list applied only when the question holds a French-only word (frenchMarkers); ambiguous words (car, son, plus, est, par) are dropped in French questions and kept in English ones.
- **Why**: FTS5 unicode61 folds accents on both sides, so the whole word matches; replayed on a copy of mem7-play, the top 3 for that question became 3 GLaDOS visits.
- **Where**: `internal/memory/naturalquery.go`, tests in `naturalquery_test.go`.
