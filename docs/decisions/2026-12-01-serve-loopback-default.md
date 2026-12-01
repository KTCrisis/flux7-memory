# mem7 serve listens on loopback by default

- **Problem**: `mem7 serve` listened on `:9070`, every interface, and starts without a token with only a warning. On a laptop joining networks it does not control, any host on the same network could read and write the memory.
- **Decision**: the default is `127.0.0.1:9070`. Opening it is an explicit `--listen :9070` (or `MEM7_LISTEN`), and doing so without a token logs a second warning naming the address. The Docker image sets `MEM7_LISTEN=:9070`, since loopback inside a container is unreachable.
- **Why**: the safe case should need no flag; the mesh and the stdio proxy already reach the daemon on localhost.
- **Where**: `cmd/mem7/main.go` (`defaultListen`, `loopbackOnly`), `Dockerfile`, unit files in `contrib/systemd/` and `mem7.service`.
