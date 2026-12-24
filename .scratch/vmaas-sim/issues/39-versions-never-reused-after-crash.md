# 39: Versions are never reused after a crash

**What to build:** A version number kv has shown to any client is never given to a different write, even across a crash. In batch fsync mode a write is applied and visible (with its ETag) before it is durable (ADR-0001). If kv crashes before the flush, the write is lost and, on restart, the revision counter is lower, so the same version number goes to a different write. A client holding the old ETag then wins a CAS it should lose. vmctl's lease and VM records rely on CAS.

Options to weigh (write down the choice in ADR-0001):
- don't expose a write until it is durable (acknowledge and show only after fsync),
- persist a revision high-water mark ahead of use and start above it after a restart,
- add an epoch that changes on every start to the version.

**Blocked by:** None (can start immediately)

**Status:** ready-for-human

- [ ] Failing test first: write, read the ETag, simulate a crash before the flush, reopen, write a different value, assert the old ETag's If-Match fails
- [ ] Fix makes it pass in all fsync modes
- [ ] ADR-0001 updated: the version-reuse consequence and the chosen fix
- [ ] Benchmarks re-run if the write path changed (docs/benchmarks.md)
- [ ] `go test ./...` passes

**Go to reach for:** the store's test helpers for crashing without `Close`, the WAL tail truncation in tests.

**Concepts:** ABA problem, read-your-writes vs durability, why "visible before durable" is a consistency choice, not just a durability one.

**Mock vs production:** etcd only applies entries after Raft commits them to a quorum's disks, so a revision is never seen before it's durable.
