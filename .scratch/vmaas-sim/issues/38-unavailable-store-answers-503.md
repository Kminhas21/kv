# 38: A closed or poisoned store answers 503

**What to build:** When kv can't accept writes (it is draining for shutdown, or a WAL write/fsync failed and the store is poisoned), PUT and DELETE return 503 instead of 500, so clients know to retry later or elsewhere. Decide whether reads should also fail while poisoned: today a write that the client was told failed stays visible to readers until restart.

**Blocked by:** None (can start immediately)

**Status:** ready-for-human

- [ ] Failing tests first: PUT and DELETE against a closed store and a poisoned store expect 503
- [ ] Other store errors still return 500
- [ ] Your decision on poisoned reads, with a test, noted in Comments
- [ ] `go test ./...` passes

**Go to reach for:** `errors.Is` against the store's sentinel errors, the store's existing poisoned/writable checks, `httptest`.

**Concepts:** 5xx semantics (500 = bug, 503 = try again), fail-stop after an fsync error.

**Mock vs production:** etcd and Postgres treat an fsync failure as fatal and crash the process (see the 2018 "fsyncgate"), so nothing serves possibly-undurable data.
