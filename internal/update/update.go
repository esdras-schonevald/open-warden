// Package update checks the GitHub release feed, caches the result and helps
// select the right release asset for the installed distribution format.
package update

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	// Repo is the canonical release source.
	Repo = "esdras-schonevald/open-warden"
	// DefaultTTL bounds automatic checks.
	DefaultTTL = 24 * time.Hour
)

var releaseURL = "https://api.github.com/repos/" + Repo + "/releases/latest"

// Info is one update check result.
type Info struct {
	Current      string            `json:"current"`
	Latest       string            `json:"latest"`
	URL          string            `json:"url"`
	Available    bool              `json:"available"`
	Dev          bool              `json:"dev,omitempty"`
	Assets       map[string]string `json:"assets,omitempty"`
	ChecksumsURL string            `json:"checksums_url,omitempty"`
	CheckedAt    time.Time         `json:"checked_at"`
}

type cacheFile struct {
	Info Info `json:"info"`
}

// Check returns the latest release. A fresh cache is used unless force is set.
// On network failure, a cached value is returned when available together with
// the error.
func Check(ctx context.Context, current, stateFile string, ttl time.Duration, force bool) (Info, error) {
	cachePath := cachePath(stateFile)
	if !force {
		if info, ok := readCache(cachePath, ttl); ok {
			return refreshCurrent(info, current), nil
		}
	}
	info, err := fetch(ctx, current)
	if err != nil {
		if cached, ok := readCache(cachePath, 0); ok {
			return refreshCurrent(cached, current), err
		}
		return Info{Current: current}, err
	}
	writeCache(cachePath, info)
	return info, nil
}

func fetch(ctx context.Context, current string) (Info, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, releaseURL, nil)
	if err != nil {
		return Info{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "warden-update")
	client := &http.Client{Timeout: 6 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return Info{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Info{}, fmt.Errorf("release feed returned HTTP %d", resp.StatusCode)
	}
	var release struct {
		TagName string `json:"tag_name"`
		HTMLURL string `json:"html_url"`
		Assets  []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&release); err != nil {
		return Info{}, err
	}
	if strings.TrimSpace(release.TagName) == "" {
		return Info{}, errors.New("release feed has no tag")
	}
	info := Info{
		Current:   current,
		Latest:    release.TagName,
		URL:       release.HTMLURL,
		Assets:    map[string]string{},
		CheckedAt: time.Now().UTC(),
		Dev:       IsDev(current),
	}
	for _, asset := range release.Assets {
		info.Assets[asset.Name] = asset.URL
		if asset.Name == "checksums.txt" {
			info.ChecksumsURL = asset.URL
		}
	}
	info.Available = !info.Dev && Compare(info.Latest, current) > 0
	return info, nil
}

// Compare compares dotted versions, ignoring a leading v and pre-release/build
// suffixes for ordering. It returns -1, 0 or 1.
func Compare(a, b string) int {
	av, bv := parts(a), parts(b)
	n := len(av)
	if len(bv) > n {
		n = len(bv)
	}
	for i := 0; i < n; i++ {
		x, y := 0, 0
		if i < len(av) {
			x = av[i]
		}
		if i < len(bv) {
			y = bv[i]
		}
		if x < y {
			return -1
		}
		if x > y {
			return 1
		}
	}
	return 0
}

func parts(v string) []int {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	fields := strings.Split(v, ".")
	out := make([]int, 0, len(fields))
	for _, field := range fields {
		n, _ := strconv.Atoi(field)
		out = append(out, n)
	}
	return out
}

// IsDev reports whether the build is not a release version.
func IsDev(v string) bool {
	v = strings.ToLower(strings.TrimSpace(v))
	if v == "" || v == "dev" || strings.Contains(v, "dirty") || strings.Contains(v, "-g") {
		return true
	}
	return strings.HasPrefix(v, "v0.0.0")
}

// AssetFor selects the release asset for an install kind.
func (i Info) AssetFor(kind string) (name, url string) {
	suffix := ""
	switch kind {
	case "appimage":
		suffix = ".AppImage"
	case "rpm":
		suffix = ".x86_64.rpm"
	case "tarball":
		suffix = ".tar.gz"
	default:
		return "", ""
	}
	for name, url := range i.Assets {
		if strings.HasSuffix(name, suffix) {
			return name, url
		}
	}
	return "", ""
}

// Checksum fetches checksums.txt and returns the SHA-256 for name.
func (i Info) Checksum(ctx context.Context, name string) (string, error) {
	if i.ChecksumsURL == "" {
		return "", errors.New("release has no checksums.txt")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, i.ChecksumsURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "warden-update")
	resp, err := (&http.Client{Timeout: 6 * time.Second}).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("checksums returned HTTP %d", resp.StatusCode)
	}
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) >= 2 && fields[1] == name {
			return fields[0], nil
		}
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	return "", fmt.Errorf("checksum for %s not found", name)
}

// Download writes url to dest and verifies the optional SHA-256.
func Download(ctx context.Context, url, dest, wantSHA string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "warden-update")
	resp, err := (&http.Client{Timeout: 5 * time.Minute}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download returned HTTP %d", resp.StatusCode)
	}
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o700)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(f, h), resp.Body); err != nil {
		return err
	}
	if wantSHA != "" {
		got := hex.EncodeToString(h.Sum(nil))
		if !strings.EqualFold(got, wantSHA) {
			_ = os.Remove(dest)
			return fmt.Errorf("checksum mismatch: got %s want %s", got, wantSHA)
		}
	}
	return nil
}

// ApplyAppImage downloads, verifies and atomically replaces an AppImage.
func ApplyAppImage(ctx context.Context, info Info, path string) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("cannot locate the running AppImage; set APPIMAGE or update manually")
	}
	name, url := info.AssetFor("appimage")
	if url == "" {
		return fmt.Errorf("release %s has no AppImage asset", info.Latest)
	}
	sum, err := info.Checksum(ctx, name)
	if err != nil {
		return fmt.Errorf("refusing unverified update: %w; download manually: %s", err, url)
	}
	target := path
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		target = resolved
	}
	next := target + ".new"
	defer os.Remove(next)
	if err := Download(ctx, url, next, sum); err != nil {
		return err
	}
	if err := os.Chmod(next, 0o755); err != nil {
		return err
	}
	if err := os.Rename(next, target); err != nil {
		_ = os.Remove(next)
		return fmt.Errorf("replace %s: %w (try with sudo or update manually)", target, err)
	}
	return nil
}

// PrepareRPM downloads and verifies the release RPM. The caller installs the
// returned path and must call cleanup when done.
func PrepareRPM(ctx context.Context, info Info) (string, func(), error) {
	name, url := info.AssetFor("rpm")
	if url == "" {
		return "", nil, fmt.Errorf("release %s has no x86_64 RPM asset", info.Latest)
	}
	sum, err := info.Checksum(ctx, name)
	if err != nil {
		return "", nil, fmt.Errorf("refusing unverified update: %w; download manually: %s", err, url)
	}
	dir, err := os.MkdirTemp("", "warden-update-*")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	dest := filepath.Join(dir, name)
	if err := Download(ctx, url, dest, sum); err != nil {
		cleanup()
		return "", nil, err
	}
	return dest, cleanup, nil
}

// ShadowWarning reports an obsolete open-warden binary earlier in PATH than
// the running executable. The public command is warden.
func ShadowWarning() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	path, err := exec.LookPath("open-warden")
	if err != nil {
		return ""
	}
	a, err := os.Stat(path)
	if err != nil {
		return ""
	}
	b, err := os.Stat(exe)
	if err != nil || os.SameFile(a, b) {
		return ""
	}
	return fmt.Sprintf("open-warden resolves to %s, not the running binary (%s); remove or rename it and use warden", path, exe)
}

// Instructions returns human-readable upgrade guidance for installations the
// updater cannot modify itself.
func Instructions(info Info, install Install) string {
	var b strings.Builder
	if info.URL != "" {
		fmt.Fprintf(&b, "release: %s\n", info.URL)
	}
	switch install.Kind {
	case KindAppImage:
		name, url := info.AssetFor("appimage")
		fmt.Fprintf(&b, "appimage: %s\n  %s", name, url)
	case KindRPM:
		name, url := info.AssetFor("rpm")
		fmt.Fprintf(&b, "rpm: %s\n  %s\n", name, url)
		b.WriteString("install: sudo zypper --no-gpg-checks install <download>")
	case KindDocker:
		b.WriteString("docker: docker pull esdrasschonevald/open-warden:latest\n")
		b.WriteString("        recreate the container to use the new image")
	default:
		name, url := info.AssetFor("tarball")
		fmt.Fprintf(&b, "tarball: %s\n  %s\n", name, url)
		b.WriteString("replace your current installation with the extracted tree")
	}
	return b.String()
}

// Kind classifies how warden was installed.
type Kind string

const (
	KindRPM      Kind = "rpm"
	KindAppImage Kind = "appimage"
	KindManual   Kind = "manual"
	KindDocker   Kind = "docker"
	KindUnknown  Kind = "unknown"
)

// Install describes the running installation.
type Install struct {
	Kind    Kind
	Path    string
	Version string
}

// Detect inspects the executable and the environment. Detection is
// best-effort; an unknown result falls back to printed instructions.
func Detect(ctx context.Context, exe string) Install {
	if appImage := strings.TrimSpace(os.Getenv("APPIMAGE")); appImage != "" {
		return Install{Kind: KindAppImage, Path: appImage, Version: appImageVersion(ctx)}
	}
	if strings.HasSuffix(strings.ToLower(exe), ".appimage") {
		return Install{Kind: KindAppImage, Path: exe}
	}
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return Install{Kind: KindDocker, Path: exe}
	}
	if _, err := os.Stat("/run/.containerenv"); err == nil {
		return Install{Kind: KindDocker, Path: exe}
	}
	if out, err := output(ctx, "rpm", "-qf", exe); err == nil && strings.Contains(out, "warden-") {
		version := ""
		if v, err := output(ctx, "rpm", "-q", "warden", "--queryformat", "%{VERSION}"); err == nil {
			version = strings.TrimSpace(v)
		}
		return Install{Kind: KindRPM, Path: exe, Version: version}
	}
	if exe == "" {
		return Install{Kind: KindUnknown}
	}
	return Install{Kind: KindManual, Path: exe}
}

func appImageVersion(ctx context.Context) string {
	if exe, err := os.Executable(); err == nil {
		if out, err := output(ctx, exe, "version"); err == nil {
			fields := strings.Fields(out)
			if len(fields) >= 2 {
				return strings.TrimPrefix(fields[len(fields)-1], "v")
			}
		}
	}
	return ""
}

func output(ctx context.Context, name string, args ...string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, name, args...)
	raw, err := cmd.Output()
	return string(raw), err
}

func cachePath(stateFile string) string {
	if strings.TrimSpace(stateFile) == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(stateFile), "update.json")
}

func readCache(path string, ttl time.Duration) (Info, bool) {
	if path == "" {
		return Info{}, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return Info{}, false
	}
	var cache cacheFile
	if err := json.Unmarshal(raw, &cache); err != nil {
		return Info{}, false
	}
	if cache.Info.Latest == "" {
		return Info{}, false
	}
	if ttl > 0 && !cache.Info.CheckedAt.IsZero() && time.Since(cache.Info.CheckedAt) > ttl {
		return Info{}, false
	}
	return cache.Info, true
}

func refreshCurrent(info Info, current string) Info {
	info.Current = current
	info.Dev = IsDev(current)
	info.Available = !info.Dev && Compare(info.Latest, current) > 0
	return info
}

func writeCache(path string, info Info) {
	if path == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	raw, err := json.Marshal(cacheFile{Info: info})
	if err != nil {
		return
	}
	_ = os.WriteFile(path, raw, 0o600)
}
