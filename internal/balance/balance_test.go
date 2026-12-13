package balance

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFetchDeepSeek(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer key" {
			t.Errorf("auth = %q", r.Header.Get("Authorization"))
		}
		_, _ = w.Write([]byte(`{"is_available":true,"balance_infos":[{"currency":"USD","total_balance":"3.38"}]}`))
	}))
	defer srv.Close()
	old := deepSeekURL
	deepSeekURL = srv.URL
	defer func() { deepSeekURL = old }()

	snap, err := Fetch(context.Background(), "deepseek", "key")
	if err != nil {
		t.Fatal(err)
	}
	if !snap.Available || snap.Currency != "USD" || snap.Amount != 3.38 {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
}

func TestFetchOpenRouter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"total_credits":10,"total_usage":2.5}}`))
	}))
	defer srv.Close()
	old := openRouterURL
	openRouterURL = srv.URL
	defer func() { openRouterURL = old }()

	snap, err := Fetch(context.Background(), "openrouter", "key")
	if err != nil {
		t.Fatal(err)
	}
	if snap.Amount != 7.5 {
		t.Fatalf("amount = %v want 7.5", snap.Amount)
	}
}

func TestFetchSiliconFlowDeprecated(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusGone)
		_, _ = w.Write([]byte(`{"code":20092,"message":"deprecated"}`))
	}))
	defer srv.Close()
	old := siliconFlowURL
	siliconFlowURL = srv.URL
	defer func() { siliconFlowURL = old }()

	_, err := Fetch(context.Background(), "siliconflow", "key")
	if err == nil || !strings.Contains(err.Error(), "410") {
		t.Fatalf("expected HTTP 410 error, got %v", err)
	}
}

func TestFetchUnsupported(t *testing.T) {
	for _, provider := range []string{"anthropic", "free-tier", "unknown"} {
		if _, err := Fetch(context.Background(), provider, "key"); err != ErrUnsupported {
			t.Fatalf("%s: err = %v want ErrUnsupported", provider, err)
		}
	}
}
