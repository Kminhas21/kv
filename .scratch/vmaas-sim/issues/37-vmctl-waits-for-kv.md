# 37: vmctl waits for kv instead of crash-looping

**What to build:** When vmctl starts before kv is ready (normal on a fresh `make up`, while kv replays its WAL), it keeps retrying the host seeding with capped backoff until kv answers, instead of exiting. A SIGTERM during the wait shuts it down cleanly. A non-transient seeding error still exits.

**Blocked by:** None (can start immediately)

**Status:** resolved

- [x] Seeding retries with capped backoff while kv is unreachable, logging each failure
- [x] Cancelling the context stops the retry loop promptly and vmctl exits 0
- [x] Test: kv unavailable for the first N attempts, then up → seeding succeeds
- [x] vmctl's liveness probe can't kill it during the wait (startup probe, or `/healthz` served before seeding)
- [x] `go vet ./...` and `go test ./...` pass

**Concepts:** startup ordering in Kubernetes (there is none), startup probes, retry with backoff vs crash-and-let-k8s-restart.

**Mock vs production:** controllers built on client-go block in `WaitForCacheSync` and retry API-server connections forever; CrashLoopBackOff is a last resort, not a dependency-wait mechanism.

## Comments

- Corrected diagnosis: `SeedHosts` already retried forever (fixed 1s). The crash-loop came from the liveness probe: vmctl serves HTTP only after seeding, so /healthz failed for ~4s and kubelet killed it. Fixed with a startupProbe (90s budget) on vmctl; retry is now capped exponential backoff (200ms to 5s), 4xx from kv fails fast, and cancel during seeding exits 0.
