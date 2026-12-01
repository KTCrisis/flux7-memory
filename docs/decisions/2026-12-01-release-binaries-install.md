# Release binaries and an install script

- **Problem**: mem7 could only be installed with `go install`: `.goreleaser.yaml` existed but no workflow ran it, so v0.9.0 shipped no binary. A machine without Go could not install mem7, alone or beside mesh7.
- **Decision**: a Release workflow on `v*` tags (same as flux7-mesh), archives named without the version (`mem7_<os>_<arch>`), an `install.sh` with the same flags as mesh7's, and `mem7 version`.
- **Why**: one `curl` line per tool, same shape for each; `releases/latest/download/<name>` resolves without the GitHub API. The script's service listens on `127.0.0.1:9070`, because `mem7 serve` defaults to all interfaces and starts without a token.
- **Where**: `.github/workflows/release.yaml`, `.goreleaser.yaml`, `install.sh`, `cmd/mem7/main.go`.
