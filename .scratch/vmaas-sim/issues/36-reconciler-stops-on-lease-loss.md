# 36: A reconciler stops acting the moment it loses the lease

**What to build:** Two vmctl replicas never both create the same VM. Leadership is checked only once at the start of a tick, a tick can run up to 8s, and a leader treats its lease as lost after 7s (10s TTL − 3s renew). So an old leader can still be mid-tick when a new one starts: both look up the external ID, both see nothing, both create. ADR-0002 says compare-and-swap makes overlap safe, but the hypervisor create call is outside kv and CAS doesn't cover it.

**Blocked by:** None (can start immediately)

**Status:** ready-for-human

- [ ] Failing test first: two reconcilers sharing one kv and one fake hypervisor, leadership handed over mid-tick, assert exactly one VM on the hypervisor
- [ ] Fix: leadership re-checked before each VM's step (and consider before each hypervisor create); or make the tick bound shorter than the lease deadline. Note which and why
- [ ] ADR-0002 updated: what CAS does and doesn't protect
- [ ] `go test ./...` passes

**Go to reach for:** the existing `isLeader` func on the reconciler, a fake leader func the test can flip, the fake hypervisor's VM count.

**Concepts:** fencing, leases vs locks, the gap between "I checked" and "I acted".

**Mock vs production:** real systems pass a fencing token (lease revision) to the side-effecting system so it can reject stale leaders; vSphere/KVM don't take one, so production controllers also re-check leadership right before side effects and make creates idempotent by name/tag.
