package engineserver

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestEnvWithOverrides(t *testing.T) {
	got := envWith([]string{"A=1", "B=2", "OPENCODE_CONFIG=/old"}, []string{"B=3", "OPENCODE_CONFIG=/new", "C=4"})
	want := map[string]string{"A": "1", "B": "3", "OPENCODE_CONFIG": "/new", "C": "4"}
	if len(got) != len(want) {
		t.Fatalf("unexpected env length: %v", got)
	}
	seen := map[string]int{}
	for _, kv := range got {
		for i := 0; i < len(kv); i++ {
			if kv[i] == '=' {
				key := kv[:i]
				seen[key]++
				if seen[key] > 1 {
					t.Fatalf("duplicate key %q in %v", key, got)
				}
				if want[key] != kv[i+1:] {
					t.Fatalf("key %q = %q, want %q", key, kv[i+1:], want[key])
				}
				break
			}
		}
	}
}

func TestReplyAndCancelForm(t *testing.T) {
	var method, path, query, body string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		method, path, query, body = r.Method, r.URL.Path, r.URL.RawQuery, string(raw)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer ts.Close()
	s := &Server{URL: ts.URL, Password: "secret", client: ts.Client()}
	if err := s.ReplyForm(context.Background(), "ses_1", "frm_1", map[string]any{"q0": "Go"}); err != nil {
		t.Fatal(err)
	}
	if method != http.MethodPost || path != "/api/session/ses_1/form/frm_1/reply" || !strings.Contains(body, `"q0":"Go"`) {
		t.Fatalf("unexpected reply: %s %s %s", method, path, body)
	}
	if err := s.CancelForm(context.Background(), "ses_1", "frm_1", "dismissed by user"); err != nil {
		t.Fatal(err)
	}
	if method != http.MethodDelete || path != "/api/session/ses_1/form/frm_1" || !strings.Contains(query, "dismissed") {
		t.Fatalf("unexpected cancel: %s %s %s", method, path, query)
	}
}

func TestSessionStatus(t *testing.T) {
	busy := false
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/session/ses_1" {
			http.NotFound(w, r)
			return
		}
		body := `{"data":{"id":"ses_1","outcome":"succeeded","time":{"created":1,"updated":2,"busy":10,"idle":20}}}`
		if busy {
			body = `{"data":{"id":"ses_1","outcome":"succeeded","time":{"created":1,"updated":2,"busy":30,"idle":20}}}`
		}
		_, _ = w.Write([]byte(body))
	}))
	defer ts.Close()
	s := &Server{URL: ts.URL, Password: "secret", client: ts.Client()}
	state, err := s.SessionStatus(context.Background(), "ses_1")
	if err != nil {
		t.Fatal(err)
	}
	if state.Busy || state.Outcome != "succeeded" || state.IdleAt != 20 {
		t.Fatalf("unexpected idle state: %+v", state)
	}
	busy = true
	state, err = s.SessionStatus(context.Background(), "ses_1")
	if err != nil {
		t.Fatal(err)
	}
	if !state.Busy {
		t.Fatalf("expected busy state: %+v", state)
	}
}

func TestAPICallTimeout(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(2 * time.Second):
		case <-r.Context().Done():
		}
	}))
	defer ts.Close()
	s := &Server{URL: ts.URL, Password: "secret", client: ts.Client(), apiTimeout: 50 * time.Millisecond}
	start := time.Now()
	if _, err := s.Info(context.Background()); err == nil {
		t.Fatal("expected timeout error")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("API call took too long: %s", elapsed)
	}
}

func TestGetRetriesTransientStatus(t *testing.T) {
	attempts := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if attempts < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"version":"1.0"}`))
	}))
	defer ts.Close()
	s := &Server{URL: ts.URL, Password: "secret", client: ts.Client(), apiTimeout: 2 * time.Second}
	got, err := s.Info(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got != "1.0" || attempts != 3 {
		t.Fatalf("info = %q after %d attempts", got, attempts)
	}
}

func TestSwitchAgent(t *testing.T) {
	var gotMethod, gotPath, gotBody string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		gotMethod, gotPath, gotBody = r.Method, r.URL.Path, string(body)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer ts.Close()

	s := &Server{URL: ts.URL, Password: "secret", client: ts.Client()}
	if err := s.SwitchAgent(context.Background(), "ses_1", "plan"); err != nil {
		t.Fatal(err)
	}
	if gotMethod != http.MethodPost || gotPath != "/api/session/ses_1/agent" {
		t.Fatalf("unexpected request: %s %s", gotMethod, gotPath)
	}
	if !strings.Contains(gotBody, "\"agent\":\"plan\"") {
		t.Fatalf("unexpected body: %s", gotBody)
	}
}
