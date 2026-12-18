package engineserver

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
