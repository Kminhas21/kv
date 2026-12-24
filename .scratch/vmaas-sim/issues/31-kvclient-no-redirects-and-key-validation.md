# 31: kv client never follows redirects; unstorable keys are rejected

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
