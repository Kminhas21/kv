# 37: vmctl waits for kv instead of crash-looping

**What to build:** When vmctl starts before kv is ready (normal on a fresh `make up`, while kv replays its WAL), it keeps retrying the host seeding with capped backoff until kv answers, instead of exiting. A SIGTERM during the wait shuts it down cleanly. A non-transient seeding error still exits.

**Blocked by:** None (can start immediately)

**Status:** ready-for-agent

- [ ] Seeding retries with capped backoff while kv is unreachable, logging each failure
- [ ] Cancelling the context stops the retry loop promptly and vmctl exits 0
- [ ] Test: kv unavailable for the first N attempts, then up → seeding succeeds
- [ ] vmctl's liveness probe can't kill it during the wait (startup probe, or `/healthz` served before seeding)
- [ ] `go vet ./...` and `go test ./...` pass

**Concepts:** startup ordering in Kubernetes (there is none), startup probes, retry with backoff vs crash-and-let-k8s-restart.

**Mock vs production:** controllers built on client-go block in `WaitForCacheSync` and retry API-server connections forever; CrashLoopBackOff is a last resort, not a dependency-wait mechanism.
