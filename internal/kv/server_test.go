package kv

import (
	"errors"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFaultRoutesAbsentByDefault(t *testing.T) {
	t.Setenv("FAULTS", "") // don't inherit it from the caller's environment
	do := newTestServer(t)
	for _, p := range []string{"/debug/crash", "/debug/hang"} {
		if got := do("POST", p, "", "").StatusCode; got != http.StatusNotFound {
			t.Errorf("POST %s = %d, want 404", p, got)
		}
	}
}

func TestReadyzUnwritableStore(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "kv.wal"), FsyncOff, 0)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(NewHandler(s))
	defer srv.Close()
	readyz := func() int {
		resp, err := http.Get(srv.URL + "/readyz")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}
	if got := readyz(); got != http.StatusOK {
		t.Fatalf("readyz = %d, want 200", got)
	}
	s.Close()
	if got := readyz(); got != http.StatusServiceUnavailable {
		t.Fatalf("readyz after Close = %d, want 503", got)
	}
}

func TestHealthzFailsWhenPoisonedNotWhenClosed(t *testing.T) {
	healthz := func(s *Store) int {
		rec := httptest.NewRecorder()
		NewHandler(s).ServeHTTP(rec, httptest.NewRequest("GET", "/healthz", nil))
		return rec.Code
	}
	open := func() *Store {
		s, err := Open(filepath.Join(t.TempDir(), "kv.wal"), FsyncOff, 0)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	if got := healthz(s); got != http.StatusOK {
		t.Fatalf("healthz = %d, want 200", got)
	}
	s.Close()
	if got := healthz(s); got != http.StatusOK {
		t.Fatalf("healthz after Close = %d, want 200", got)
	}
	p := open()
	defer p.Close()
	p.poison(errors.New("disk on fire"))
	if got := healthz(p); got != http.StatusServiceUnavailable {
		t.Fatalf("healthz on poisoned store = %d, want 503", got)
	}
}

func TestHangBlocksHealthz(t *testing.T) {
	t.Setenv("FAULTS", "1")
	srv := httptest.NewServer(NewHandler(NewStore()))
	defer srv.Close()
	c := &http.Client{Timeout: 300 * time.Millisecond}
	if resp, err := c.Get(srv.URL + "/healthz"); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("healthz before hang: %v", err)
	}
	if resp, err := c.Post(srv.URL+"/debug/hang", "", nil); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("hang: %v", err)
	}
	if _, err := c.Get(srv.URL + "/healthz"); err == nil {
		t.Fatal("healthz answered after hang, want timeout")
	}
}

// A hung PUT must still notice its client giving up, or a liveness restart
// waits out the whole drain timeout. Go only watches for a closed connection
// once the request body has been read.
func TestHangReleasesPUTWhenClientGivesUp(t *testing.T) {
	t.Setenv("FAULTS", "1")
	srv := httptest.NewServer(NewHandler(NewStore())) // no Close: it would block on a stuck handler
	c := &http.Client{Timeout: 200 * time.Millisecond}
	if resp, err := c.Post(srv.URL+"/debug/hang", "", nil); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("hang: %v", err)
	}
	req, _ := http.NewRequest("PUT", srv.URL+"/keys/a", strings.NewReader("value"))
	if _, err := c.Do(req); err == nil {
		t.Fatal("PUT answered after hang, want timeout")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := srv.Config.Shutdown(ctx); err != nil {
		t.Fatalf("drain after the client gave up: %v (hung PUT handler never returned)", err)
	}
}

// newTestServer starts the kv handler on a real local port and returns a
// helper that sends one request with optional If-Match.
func newTestServer(t *testing.T) func(method, path, body, ifMatch string) *http.Response {
	t.Helper()
	srv := httptest.NewServer(NewHandler(NewStore()))
	t.Cleanup(srv.Close)

	return func(method, path, body, ifMatch string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if ifMatch != "" {
			req.Header.Set("If-Match", ifMatch)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		return resp
	}
}

func TestServer_IfMatch(t *testing.T) {
	send := newTestServer(t)

	resp := send("PUT", "/keys/a", "v1", "0")
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create-only on new key = %d, want 201", resp.StatusCode)
	}
	v1 := resp.Header.Get("ETag")

	if resp = send("PUT", "/keys/a", "dup", "0"); resp.StatusCode != http.StatusConflict {
		t.Fatalf("create-only on existing key = %d, want 409", resp.StatusCode)
	}

	resp = send("PUT", "/keys/a", "v2", v1)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT with current version = %d, want 200", resp.StatusCode)
	}
	v2 := resp.Header.Get("ETag")

	resp = send("PUT", "/keys/a", "lost update", v1)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("PUT with stale version = %d, want 409", resp.StatusCode)
	}
	if got := resp.Header.Get("ETag"); got != v2 {
		t.Errorf("409 ETag = %q, want current version %q", got, v2)
	}

	if resp = send("DELETE", "/keys/a", "", v1); resp.StatusCode != http.StatusConflict {
		t.Fatalf("DELETE with stale version = %d, want 409", resp.StatusCode)
	}
	if resp = send("DELETE", "/keys/a", "", v2); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE with current version = %d, want 204", resp.StatusCode)
	}

	if resp = send("PUT", "/keys/a", "x", "not-a-number"); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad If-Match = %d, want 400", resp.StatusCode)
	}
}

func TestServer_KeysMayContainSlashes(t *testing.T) {
	send := newTestServer(t)

	if resp := send("PUT", "/keys/vms/web1", "v", ""); resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT /keys/vms/web1 = %d, want 201", resp.StatusCode)
	}
	resp := send("GET", "/keys/vms/web1", "", "")
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || string(body) != "v" {
		t.Fatalf("GET /keys/vms/web1 = %d %q, want 200 \"v\"", resp.StatusCode, body)
	}
	if resp := send("DELETE", "/keys/vms/web1", "", ""); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE /keys/vms/web1 = %d, want 204", resp.StatusCode)
	}
}

func TestServer_PutGetDeleteList(t *testing.T) {
	send := newTestServer(t)
	do := func(method, path, body string) *http.Response {
		t.Helper()
		return send(method, path, body, "")
	}

	resp := do("PUT", "/keys/a", "hello")
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("first PUT status = %d, want 201", resp.StatusCode)
	}
	firstETag := resp.Header.Get("ETag")

	resp = do("PUT", "/keys/a", "world")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("second PUT status = %d, want 200", resp.StatusCode)
	}
	if resp.Header.Get("ETag") == firstETag {
		t.Error("ETag did not change after update")
	}

	resp = do("GET", "/keys/a", "")
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || string(body) != "world" {
		t.Fatalf("GET = %d %q, want 200 \"world\"", resp.StatusCode, body)
	}

	resp = do("GET", "/keys?prefix=a", "")
	var items []Item
	if err := json.NewDecoder(resp.Body).Decode(&items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Key != "a" {
		t.Fatalf("list = %+v, want one item with key a", items)
	}

	if resp = do("DELETE", "/keys/a", ""); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE status = %d, want 204", resp.StatusCode)
	}
	if resp = do("GET", "/keys/a", ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET after delete status = %d, want 404", resp.StatusCode)
	}
	if resp = do("DELETE", "/keys/a", ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("second DELETE status = %d, want 404", resp.StatusCode)
	}
}

func TestServerRejectsUnstorableKeys(t *testing.T) {
	store := NewStore()
	srv := httptest.NewServer(NewHandler(store))
	t.Cleanup(srv.Close)
	// A redirect must be seen, not followed, or it would mask the status.
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	for _, path := range []string{"/keys/", "/keys/a//b", "/keys/a/../b", "/keys/./a", "/keys/a/.", "/keys/a/"} {
		for _, method := range []string{"PUT", "GET", "DELETE"} {
			req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader("v"))
			resp, err := noFollow.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusBadRequest {
				t.Errorf("%s %s = %d, want 400", method, path, resp.StatusCode)
			}
		}
	}
	if items := store.List(""); len(items) != 0 {
		t.Errorf("store touched: %+v", items)
	}
}

func TestPutBodyLimit(t *testing.T) {
	walPath := filepath.Join(t.TempDir(), "kv.wal")
	s, err := Open(walPath, FsyncOff, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	srv := httptest.NewServer(NewHandler(s))
	defer srv.Close()
	put := func(n int) int {
		req, _ := http.NewRequest("PUT", srv.URL+"/keys/k", strings.NewReader(strings.Repeat("x", n)))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if got := put(1 << 20); got != http.StatusCreated {
		t.Fatalf("PUT of exactly 1 MiB = %d, want 201", got)
	}
	before, err := os.Stat(walPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := put(1<<20 + 1); got != http.StatusRequestEntityTooLarge {
		t.Fatalf("PUT of 1 MiB + 1 = %d, want 413", got)
	}
	after, err := os.Stat(walPath)
	if err != nil {
		t.Fatal(err)
	}
	if after.Size() != before.Size() {
		t.Errorf("WAL grew from %d to %d bytes on a rejected PUT", before.Size(), after.Size())
	}
	if v, _, ok := s.Get("k"); !ok || len(v) != 1<<20 {
		t.Errorf("key changed after rejected PUT: ok=%v len=%d", ok, len(v))
	}
}
