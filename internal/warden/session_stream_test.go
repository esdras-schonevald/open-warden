package warden

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/esdras-schonevald/open-warden/internal/engineserver"
)

func newTestSession(ts *httptest.Server, status string) (*Session, context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	return &Session{
		ID:          "ses_test",
		server:      &engineserver.Server{URL: ts.URL, Password: "secret"},
		ctx:         ctx,
		cancel:      cancel,
		events:      make(chan SessionEvent, 64),
		status:      status,
		turnStarted: time.Now().Add(-time.Second).UnixMilli(),
		streamRetry: 5 * time.Millisecond,
	}, ctx, cancel
}

func waitEventKind(t *testing.T, s *Session, want SessionEventKind) SessionEvent {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev := <-s.Events():
			if ev.Kind == want {
				return ev
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %s", want)
		}
	}
}

func TestSessionReconnectsAndReconcilesIdle(t *testing.T) {
	var eventCalls int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/event":
			n := atomic.AddInt32(&eventCalls, 1)
			if n == 1 {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte("data: {\"type\":\"session.text.delta\",\"data\":{\"sessionID\":\"ses_test\",\"delta\":\"hi\"}}\n\n"))
				return
			}
			<-r.Context().Done()
		case "/api/session/ses_test":
			idle := time.Now().Add(time.Second).UnixMilli()
			_, _ = fmt.Fprintf(w, "{\"data\":{\"id\":\"ses_test\",\"outcome\":\"succeeded\",\"time\":{\"created\":1,\"updated\":2,\"busy\":1,\"idle\":%d}}}", idle)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	s, ctx, cancel := newTestSession(ts, "streaming")
	defer cancel()
	stream, errc, ready := s.server.Events(ctx)
	go s.consume(ctx, stream, errc, ready)

	waitEventKind(t, s, EventExecutionOK)
	s.mu.Lock()
	status := s.status
	s.mu.Unlock()
	if status != "idle" {
		t.Fatalf("status = %q, want idle", status)
	}
	deadline := time.After(time.Second)
	for atomic.LoadInt32(&eventCalls) < 2 {
		select {
		case <-deadline:
			t.Fatalf("event stream was not reconnected: calls=%d", eventCalls)
		case <-time.After(time.Millisecond):
		}
	}
}

func TestSessionReconnectsAndReceivesEvent(t *testing.T) {
	var eventCalls int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/event":
			n := atomic.AddInt32(&eventCalls, 1)
			w.Header().Set("Content-Type", "text/event-stream")
			if n == 1 {
				_, _ = w.Write([]byte("data: {\"type\":\"session.text.delta\",\"data\":{\"sessionID\":\"ses_test\",\"delta\":\"hi\"}}\n\n"))
				return
			}
			_, _ = w.Write([]byte("data: {\"type\":\"session.execution.succeeded\",\"data\":{\"sessionID\":\"ses_test\"}}\n\n"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			<-r.Context().Done()
		case "/api/session/ses_test":
			_, _ = w.Write([]byte("{\"data\":{\"id\":\"ses_test\",\"time\":{\"created\":1,\"updated\":2,\"busy\":2,\"idle\":1}}}"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	s, ctx, cancel := newTestSession(ts, "streaming")
	defer cancel()
	stream, errc, ready := s.server.Events(ctx)
	go s.consume(ctx, stream, errc, ready)

	waitEventKind(t, s, EventExecutionOK)
	s.mu.Lock()
	status := s.status
	s.mu.Unlock()
	if status != "idle" {
		t.Fatalf("status = %q, want idle", status)
	}
	if atomic.LoadInt32(&eventCalls) < 2 {
		t.Fatalf("event stream was not reconnected: calls=%d", eventCalls)
	}
}

func TestStreamFailureUnlocksSession(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/event":
			http.Error(w, "engine unavailable", http.StatusInternalServerError)
		case "/api/session/ses_test":
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	s, ctx, cancel := newTestSession(ts, "streaming")
	defer cancel()
	stream, errc, ready := s.server.Events(ctx)
	go s.consume(ctx, stream, errc, ready)

	ev := waitEventKind(t, s, EventExecutionFailed)
	if ev.Err == "" {
		t.Fatal("stream failure event has no error")
	}
	s.mu.Lock()
	status := s.status
	s.mu.Unlock()
	if status != "error" {
		t.Fatalf("status = %q, want error", status)
	}
}

func TestReconcileStateIgnoresStaleIdle(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &Session{
		ID:          "ses_test",
		ctx:         ctx,
		events:      make(chan SessionEvent, 4),
		status:      "streaming",
		turnStarted: time.Now().UnixMilli(),
	}
	s.reconcileState(engineserver.SessionState{
		ID:      "ses_test",
		Outcome: "succeeded",
		IdleAt:  time.Now().Add(-time.Minute).UnixMilli(),
	})
	s.mu.Lock()
	status := s.status
	s.mu.Unlock()
	if status != "streaming" {
		t.Fatalf("stale idle cleared active turn: status=%q", status)
	}
}

func TestReconcileIfSilentRecoversMissedCompletion(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/session/ses_test" {
			http.NotFound(w, r)
			return
		}
		idle := time.Now().Add(time.Second).UnixMilli()
		_, _ = fmt.Fprintf(w, "{\"data\":{\"id\":\"ses_test\",\"outcome\":\"succeeded\",\"time\":{\"created\":1,\"updated\":2,\"busy\":1,\"idle\":%d}}}", idle)
	}))
	defer ts.Close()

	s, ctx, cancel := newTestSession(ts, "streaming")
	defer cancel()
	s.reconcileIfSilent(ctx, time.Second)
	waitEventKind(t, s, EventExecutionOK)
	s.mu.Lock()
	status := s.status
	s.mu.Unlock()
	if status != "idle" {
		t.Fatalf("status = %q, want idle", status)
	}
}
