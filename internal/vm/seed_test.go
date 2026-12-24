package vm

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Kminhas21/kv/internal/kvclient"
)

func fastBackoff(t *testing.T) {
	t.Helper()
	oldBase, oldMax := seedBackoffBase, seedBackoffMax
	seedBackoffBase, seedBackoffMax = time.Millisecond, 4*time.Millisecond
	t.Cleanup(func() { seedBackoffBase, seedBackoffMax = oldBase, oldMax })
}

func seedRepo(h http.HandlerFunc) (*Repo, *httptest.Server) {
	srv := httptest.NewServer(h)
	return NewRepo(kvclient.New(srv.URL)), srv
}

func TestSeedHostsRetriesTransientFailures(t *testing.T) {
	fastBackoff(t)
	var calls atomic.Int32
	repo, srv := seedRepo(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) <= 3 {
			http.Error(w, "warming up", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("ETag", "1")
		w.WriteHeader(http.StatusCreated)
	})
	defer srv.Close()

	if err := SeedHosts(context.Background(), repo, DefaultHosts()); err != nil {
		t.Fatalf("SeedHosts: %v", err)
	}
	if got := calls.Load(); got != 3+3 {
		t.Errorf("calls = %d, want 6 (3 failed attempts, then 3 hosts)", got)
	}
}

func TestSeedHostsRetriesWhenKVUnreachable(t *testing.T) {
	fastBackoff(t)
	var calls atomic.Int32
	var srv *httptest.Server
	repo, srv := seedRepo(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) <= 2 {
			// Drop the connection: a transport error, not an HTTP status.
			srv.CloseClientConnections()
			return
		}
		w.Header().Set("ETag", "1")
		w.WriteHeader(http.StatusCreated)
	})
	defer srv.Close()

	if err := SeedHosts(context.Background(), repo, DefaultHosts()[:1]); err != nil {
		t.Fatalf("SeedHosts: %v", err)
	}
}

func TestSeedHostsFailsFastOnClientError(t *testing.T) {
	fastBackoff(t)
	var calls atomic.Int32
	repo, srv := seedRepo(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "bad request", http.StatusBadRequest)
	})
	defer srv.Close()

	err := SeedHosts(context.Background(), repo, DefaultHosts())
	var se *kvclient.StatusError
	if !errors.As(err, &se) || se.Code != http.StatusBadRequest {
		t.Fatalf("err = %v, want *StatusError 400", err)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("calls = %d, want 1 (no retry on 4xx)", got)
	}
}

func TestSeedHostsStopsOnCancel(t *testing.T) {
	// Default (slow) backoff on purpose: cancel must interrupt the sleep.
	repo, srv := seedRepo(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusServiceUnavailable)
	})
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- SeedHosts(ctx, repo, DefaultHosts()) }()
	time.Sleep(20 * time.Millisecond)
	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("SeedHosts did not return promptly after cancel")
	}
}
