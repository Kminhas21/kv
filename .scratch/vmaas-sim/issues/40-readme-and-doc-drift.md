# 40: Root README, and docs that match the code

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
