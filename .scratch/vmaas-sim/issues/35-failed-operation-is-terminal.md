# 35: A failed operation is terminal

**What to build:** Once an operation is FAILED (the hypervisor definitely rejected the create or power-on), the reconciler stops acting on it: no more creates, no more power-ons, no `Attempts` bumps, and the op never flips back to RUNNING or to SUCCEEDED.

Today the failed-op path marks the op FAILED and the VM phase Failed, but the reconciler's step selection never looks at that. The VM still has a host and no provider VM ID, so the next tick provisions again: the op goes back to RUNNING, a new doomed create is sent, and this repeats every tick forever. Power-on has the same shape.

**Blocked by:** None (can start immediately). Ticket 18's max-attempts rule builds on this.

**Status:** ready-for-human

- [ ] Failing test first: `fail_rate=1` on the mock, tick several times, assert exactly one create was sent and the op stays FAILED
- [ ] Same for a rejected power-on
- [ ] Decide what happens to the VM's host reservation when it fails (note it for ticket 16)
- [ ] `go test ./...` passes

**Go to reach for:** a guard early in the per-VM step selection; the existing fake hypervisor's call counters in the tests.

**Concepts:** terminal states in a state machine, why reconcilers must be able to stop.

**Mock vs production:** Kubernetes controllers record a terminal condition (e.g. Job `Failed`) and stop; retries happen only when a human or a new spec generation asks.
