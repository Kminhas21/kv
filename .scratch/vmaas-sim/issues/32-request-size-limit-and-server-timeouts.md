# 32: Request size limit and server timeouts

**What to build:** A kv PUT whose body is over 1 MiB is refused with 413 and never reaches the store or the WAL. All three services (kv, mockhv, vmctl) run their HTTP server with read-header and idle timeouts, so a client that trickles headers can't hold a connection or stall a graceful shutdown.

**Blocked by:** None (can start immediately)

**Status:** ready-for-agent

- [ ] kv PUT with a body over the limit returns 413; the key is unchanged and no WAL record is written
- [ ] A body exactly at the limit still succeeds
- [ ] The shared serve helper sets `ReadHeaderTimeout` and `IdleTimeout` (values documented in one comment line)
- [ ] Test proving a connection that never finishes its headers is closed by the server
- [ ] `go vet ./...` and `go test ./...` pass

**Concepts:** `http.MaxBytesReader`, slowloris, why `http.Server` zero-value timeouts mean "forever".

**Mock vs production:** etcd caps requests (`--max-request-bytes`, 1.5 MiB default) and the API server has request timeouts and max in-flight limits; production also has a load balancer in front that enforces its own.
