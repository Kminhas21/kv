# 34: Binary values survive a restart

**What to build:** A value written to kv reads back byte-for-byte identical after a restart. Today the WAL stores the value as a JSON string and `encoding/json` silently replaces invalid UTF-8 with U+FFFD: PUT `ff fe`, restart, GET returns `ef bf bd ef bf bd` under the same version.

Pick one, and write down why in the ticket's Comments:
- reject non-UTF-8 values with 400 at the HTTP boundary, or
- store values as bytes so the WAL and snapshot keep them exactly (mind old WALs that already hold string values).

**Blocked by:** None (can start immediately)

**Status:** ready-for-human

- [ ] Failing test first: PUT a value with invalid UTF-8, reopen the store, compare bytes
- [ ] Fix makes it pass, through both WAL replay and snapshot load
- [ ] Existing WAL files still replay (if you change the format)
- [ ] `go test ./...` passes

**Go to reach for:** `unicode/utf8.Valid`, `[]byte` fields in a struct encode as base64 in `encoding/json`, `bytes.Equal` in the test.

**Concepts:** text vs bytes, silent data corruption, on-disk format compatibility.

**Mock vs production:** etcd values are raw bytes in protobuf; nobody stores user payloads as JSON strings on disk for this reason.
