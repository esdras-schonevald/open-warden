package update

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCompareAndDev(t *testing.T) {
	if Compare("v0.14.0", "0.13.3") != 1 {
		t.Fatal("0.14.0 should be newer than 0.13.3")
	}
	if Compare("0.13.3-0", "v0.13.3") != 0 {
		t.Fatal("release suffix should be ignored")
	}
	if !IsDev("v0.13.3-3-gaa977db-dirty") || IsDev("0.13.3") {
		t.Fatal("dev detection wrong")
	}
}

func TestAssetFor(t *testing.T) {
	info := Info{Assets: map[string]string{
		"Warden-0.14.0-x86_64.AppImage": "app",
		"Warden-0.14.0-x86_64.tar.gz":   "tar",
		"warden-0.14.0-0.x86_64.rpm":    "rpm",
		"checksums.txt":                 "sums",
	}}
	for kind, want := range map[string]string{"appimage": "app", "tarball": "tar", "rpm": "rpm"} {
		if _, got := info.AssetFor(kind); got != want {
			t.Fatalf("%s asset = %q want %q", kind, got, want)
		}
	}
}

func TestCheckAndCache(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"tag_name":"v0.14.0","html_url":"https://example/release","assets":[{"name":"warden-0.14.0-0.x86_64.rpm","browser_download_url":"https://example/rpm"},{"name":"checksums.txt","browser_download_url":"https://example/sums"}]}`))
	}))
	old := releaseURL
	releaseURL = srv.URL
	defer func() { releaseURL = old }()

	stateFile := filepath.Join(t.TempDir(), "state.json")
	info, err := Check(context.Background(), "0.13.3", stateFile, time.Hour, true)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Available || info.Latest != "v0.14.0" || info.ChecksumsURL == "" {
		t.Fatalf("unexpected info: %+v", info)
	}
	srv.Close()
	cached, err := Check(context.Background(), "0.13.3", stateFile, time.Hour, false)
	if err != nil {
		t.Fatalf("cached check failed: %v", err)
	}
	if !strings.EqualFold(cached.Latest, info.Latest) {
		t.Fatalf("cache = %+v want %+v", cached, info)
	}
	updated, err := Check(context.Background(), "0.14.0", stateFile, time.Hour, false)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Available {
		t.Fatalf("cache should be recomputed for the new current version: %+v", updated)
	}
}
