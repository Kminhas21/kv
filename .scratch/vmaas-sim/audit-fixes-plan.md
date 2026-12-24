# Audit fixes plan (agent tickets 31, 32, 33, 37, 40)

Spec: SPEC.md (master spec; note ticket 40 fixes its drift). Tickets are the source of truth for each task.

## Global Constraints

- Go 1.26, standard library only (prometheus client is the only dependency; add none).
- Workflow per task: TDD. Write the failing test first and commit it alone (red commit), then make it pass and commit (green commit). Refactors or doc touch-ups get their own commit. Multiple small commits per task.
- Commits use the repo's git config identity only. No Co-Authored-By or any other trailer. Do not pass --author or change git config.
- Do not touch tickets 15-19, 21, 34-36, 38, 39 code paths (they are the human's learning checkpoints). Do not fix out-of-scope bugs; report them.
- Keep the existing package layout, error-handling style, and slog logging style. Comments only for the why.
- Verification: `go vet ./...` and `go test ./...` must pass after every commit. Windows host, Git Bash; `-race` needs cgo and is not available locally (CI runs it).
- When done, set the ticket's `**Status:**` to `resolved` and tick its boxes in its own final commit.

## Task 31

Ticket file: .scratch/vmaas-sim/issues/31-kvclient-no-redirects-and-key-validation.md


**What to build:** A key the server cannot store as-is (one containing `.` or `..` segments, or empty segments such as `a//b`, or the empty key) is rejected up front: the kv server answers 400 for it, and the kv client returns an error without sending a request. The client also never follows redirects, so a write can no longer be silently turned into a read.

Today, `Put("a/../b", v)` sends `PUT /keys/a/../b`; the router answers 301 to `/keys/b`, and Go's client follows a 301 by switching PUT to GET. If `b` exists the caller gets 200 and a version back and believes it wrote.

**Blocked by:** None (can start immediately)

**Status:** ready-for-agent

- [ ] Server: PUT/GET/DELETE on a key with a `.`/`..`/empty segment, or the empty key, returns 400 (and never touches the store)
- [ ] Client: same keys return an error before any request is sent
- [ ] Client: any 3xx response is returned as an error, never followed (test with a server that redirects)
- [ ] Regression test: `Put("a/../b")` does not report success when `b` exists
- [ ] `go vet ./...` and `go test ./...` pass

**Concepts:** HTTP redirect semantics (301/302/303 rewrite non-GET to GET), path cleaning in `http.ServeMux`, validating at the trust boundary and in the client.

**Mock vs production:** etcd keys are opaque bytes over gRPC, so there is no path cleaning at all. HTTP KV APIs (Consul, S3) either percent-encode the whole key or forbid such segments for the same reason.

## Task 32

Ticket file: .scratch/vmaas-sim/issues/32-request-size-limit-and-server-timeouts.md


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

## Task 33

Ticket file: .scratch/vmaas-sim/issues/33-gke-down-leaves-no-disks.md


**What to build:** `make gke-down` first deletes the `vmaas` namespace on the GKE context and waits for it, so the persistent disk behind the kv PVC (which Terraform doesn't manage) is released, then runs `terraform destroy`. It still works if the cluster is already gone or kubectl can't reach it.

**Blocked by:** None (can start immediately)

**Status:** ready-for-agent

- [ ] `gke-down` deletes the namespace against the GKE context (never kind), with `--wait` and a timeout, before destroy
- [ ] An unreachable or already-deleted cluster does not stop `terraform destroy` from running
- [ ] `make -n gke-down PROJECT_ID=x TF_STATE_BUCKET=y` shows the ordering
- [ ] infra/README.md notes why the namespace is deleted first

**Concepts:** resources created by controllers (PVC → PD) live outside Terraform state; teardown ordering.

**Mock vs production:** production teams set a StorageClass `reclaimPolicy` deliberately, label disks for cost tracking, and run orphan-disk sweeps; Terraform only knows what it created.

## Task 37

Ticket file: .scratch/vmaas-sim/issues/37-vmctl-waits-for-kv.md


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

## Task 40

Ticket file: .scratch/vmaas-sim/issues/40-readme-and-doc-drift.md


**What to build:** Someone landing on the GitHub repo can tell what this is and run it in minutes, and the design docs describe the code as it is.

**Blocked by:** 31, 32, 33, 37

**Status:** ready-for-agent

- [ ] Root README: what it is, the three services, architecture sketch, quick start (`go test`, `make up`, `make demo`), links to SPEC, ADRs, benchmarks
- [ ] SPEC.md: no longer claims fsync/compaction/TTL/metrics/leader election are missing or out of scope; vmctl is 3 replicas; env var list matches what the code reads; endpoints not built yet are marked planned (tickets 15–17); mockhv task states match the code; status line updated
- [ ] PLAN.md: lists tickets 22–40; leader-election line matches ADR-0002 (kv lease, not client-go); fsync moved off ticket 21
- [ ] CLAUDE.md Commands: add `make test`, `make demo`, `make bench`, `make gke-up`/`gke-down`
- [ ] Tick the stale `-race` boxes in tickets 12 and 22 (CI runs `-race` and is green)
- [ ] Ticket 18 notes it builds on 35

**Concepts:** docs as part of the deliverable, README as the interview first impression.

**Mock vs production:** real projects keep design docs versioned with the code and review them in the same PR as the change.

