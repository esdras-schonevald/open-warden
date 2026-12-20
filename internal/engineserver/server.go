// Package engineserver runs a private engine HTTP server and speaks its v2 API.
//
// The engine is an implementation detail of open-warden: the server URL and
// password never reach the user, and every request still flows through warden's
// gateway because the engine is started with the scoped warden configuration.
package engineserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/esdras-schonevald/open-warden/internal/engine"
)

// Options configure the private engine server.
type Options struct {
	Binary  string
	Workdir string
	Env     []string
	// Timeout bounds server startup and individual API calls.
	Timeout time.Duration
}

// Server is a running engine HTTP server.
type Server struct {
	URL      string
	Password string

	cmd        *exec.Cmd
	client     *http.Client
	apiTimeout time.Duration
	done       chan struct{}
	waitErr    error

	mu     sync.Mutex
	stderr bytes.Buffer

	closeOnce sync.Once
}

// Event is one server-sent event.
type Event struct {
	ID      string          `json:"id"`
	Type    string          `json:"type"`
	Created int64           `json:"created"`
	Data    json.RawMessage `json:"data"`
}

// SessionState is the engine-reported liveness of a session.
type SessionState struct {
	ID      string
	Busy    bool
	Outcome string
	BusyAt  int64
	IdleAt  int64
}

// Start launches the engine server on a random loopback port and waits until it
// is ready. The command lives independently of the caller context so a canceled
// prompt does not kill the server; call Close to stop it.
func Start(ctx context.Context, opts Options) (*Server, error) {
	if strings.TrimSpace(opts.Binary) == "" {
		return nil, errors.New("engine server: empty binary")
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 20 * time.Second
	}
	args := []string{"serve", "--hostname", "127.0.0.1", "--port", "0"}
	cmd := exec.Command(opts.Binary, args...)
	cmd.Dir = opts.Workdir
	extra := append([]string{}, opts.Env...)
	extra = append(extra, "OPENCODE_LOG_LEVEL=error")
	cmd.Env = engine.EnvWith(os.Environ(), extra)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	s := &Server{cmd: cmd, done: make(chan struct{}), client: newHTTPClient(), apiTimeout: opts.Timeout}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start engine server: %w", err)
	}

	ready := make(chan error, 1)
	go s.readReady(stdout, ready)
	go s.readStderr(stderr)
	go func() {
		s.waitErr = cmd.Wait()
		close(s.done)
	}()

	select {
	case err := <-ready:
		if err != nil {
			_ = s.Close()
			return nil, err
		}
		return s, nil
	case <-ctx.Done():
		_ = s.Close()
		return nil, ctx.Err()
	case <-time.After(opts.Timeout):
		_ = s.Close()
		return nil, fmt.Errorf("engine server did not become ready: %s", s.Stderr())
	case <-s.done:
		return nil, fmt.Errorf("engine server exited during startup: %s", s.Stderr())
	}
}

func newHTTPClient() *http.Client {
	return &http.Client{Transport: &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   5 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ResponseHeaderTimeout: 15 * time.Second,
		IdleConnTimeout:       60 * time.Second,
	}}
}

// Done closes when the engine server process exits.
func (s *Server) Done() <-chan struct{} { return s.done }

// Exited reports whether the engine server process has exited.
func (s *Server) Exited() bool {
	if s == nil || s.done == nil {
		return false
	}
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

// envWith overrides keys from base with the entries in extra. Duplicate keys
// are removed so the child sees exactly one value (getenv returns the first).
func envWith(base, extra []string) []string {
	return engine.EnvWith(base, extra)
}

func (s *Server) readReady(stdout io.Reader, ready chan<- error) {
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	urlCh := make(chan string, 1)
	passCh := make(chan string, 1)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "server listening on ") {
			urlCh <- strings.TrimPrefix(line, "server listening on ")
		} else if strings.HasPrefix(line, "server password ") {
			passCh <- strings.TrimPrefix(line, "server password ")
		}
		s.mu.Lock()
		if s.URL == "" {
			select {
			case s.URL = <-urlCh:
			default:
			}
		}
		if s.Password == "" {
			select {
			case s.Password = <-passCh:
			default:
			}
		}
		complete := s.URL != "" && s.Password != ""
		s.mu.Unlock()
		if complete {
			go func() {
				// Keep draining stdout so the engine never blocks on writes.
				_, _ = io.Copy(io.Discard, stdout)
			}()
			ready <- nil
			return
		}
	}
	if err := sc.Err(); err != nil {
		ready <- fmt.Errorf("read engine server output: %w", err)
		return
	}
	ready <- fmt.Errorf("engine server closed its output before becoming ready")
}

func (s *Server) readStderr(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		s.mu.Lock()
		if s.stderr.Len() < 32*1024 {
			s.stderr.WriteString(sc.Text())
			s.stderr.WriteByte('\n')
		}
		s.mu.Unlock()
	}
}

// Stderr returns the captured engine stderr (already sanitized by callers).
func (s *Server) Stderr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.TrimSpace(s.stderr.String())
}

// Close stops the server and its process group.
func (s *Server) Close() error {
	var err error
	s.closeOnce.Do(func() {
		if s.cmd != nil && s.cmd.Process != nil {
			_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGTERM)
			select {
			case <-s.done:
			case <-time.After(3 * time.Second):
				_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGKILL)
				<-s.done
			}
			if s.waitErr != nil {
				var ee *exec.ExitError
				if !errors.As(s.waitErr, &ee) {
					err = s.waitErr
				}
			}
		}
	})
	return err
}

func (s *Server) httpClient() *http.Client {
	if s != nil && s.client != nil {
		return s.client
	}
	return http.DefaultClient
}

func (s *Server) do(ctx context.Context, method, path string, body, out any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := s.apiTimeout
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var rawBody []byte
	if body != nil {
		var err error
		rawBody, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	attempts := 1
	if method == http.MethodGet || method == http.MethodHead {
		attempts = 3
	}
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			if err := sleepCtx(callCtx, time.Duration(attempt)*100*time.Millisecond); err != nil {
				return lastErr
			}
		}
		raw, err := s.send(callCtx, method, path, rawBody, body != nil)
		if err != nil {
			lastErr = err
			if !retryable(err) || callCtx.Err() != nil {
				return err
			}
			continue
		}
		if out != nil && len(raw) > 0 {
			return json.Unmarshal(raw, out)
		}
		return nil
	}
	return lastErr
}

func (s *Server) send(ctx context.Context, method, path string, rawBody []byte, hasBody bool) ([]byte, error) {
	var reader io.Reader
	if hasBody {
		reader = bytes.NewReader(rawBody)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.URL+path, reader)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth("opencode", s.Password)
	if hasBody {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := s.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, apiError(resp.StatusCode, raw)
	}
	return raw, nil
}

type apiErrorBody struct {
	Tag     string `json:"_tag"`
	Message string `json:"message"`
}

type apiStatusError struct {
	status  int
	message string
}

func (e *apiStatusError) Error() string {
	if e.message != "" {
		return fmt.Sprintf("engine api: %s (%d)", e.message, e.status)
	}
	return fmt.Sprintf("engine api: status %d", e.status)
}

func apiError(status int, raw []byte) error {
	var e apiErrorBody
	if json.Unmarshal(raw, &e) == nil && e.Message != "" {
		return &apiStatusError{status: status, message: e.Message}
	}
	return &apiStatusError{status: status}
}

func retryable(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var se *apiStatusError
	if errors.As(err, &se) {
		return se.status >= 500 || se.status == http.StatusTooManyRequests
	}
	return true
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Info checks the server and returns its version.
func (s *Server) Info(ctx context.Context) (string, error) {
	var out struct {
		Version string `json:"version"`
	}
	if err := s.do(ctx, http.MethodGet, "/api/info", nil, &out); err != nil {
		return "", err
	}
	return out.Version, nil
}

// SessionStatus reads the engine's session state. It is used to recover the
// turn outcome after an event-stream disconnect.
func (s *Server) SessionStatus(ctx context.Context, sessionID string) (SessionState, error) {
	var out struct {
		Data struct {
			ID      string `json:"id"`
			Outcome string `json:"outcome"`
			Time    struct {
				Busy int64 `json:"busy"`
				Idle int64 `json:"idle"`
			} `json:"time"`
		} `json:"data"`
	}
	if err := s.do(ctx, http.MethodGet, "/api/session/"+url.PathEscape(sessionID), nil, &out); err != nil {
		return SessionState{}, err
	}
	state := SessionState{
		ID:      out.Data.ID,
		Outcome: out.Data.Outcome,
		BusyAt:  out.Data.Time.Busy,
		IdleAt:  out.Data.Time.Idle,
	}
	state.Busy = out.Data.Time.Busy > 0 && out.Data.Time.Busy > out.Data.Time.Idle
	return state, nil
}

// SessionExists reports whether the engine still has the session.
func (s *Server) SessionExists(ctx context.Context, sessionID string) (bool, error) {
	var out struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := s.do(ctx, http.MethodGet, "/api/session/"+url.PathEscape(sessionID), nil, &out); err != nil {
		var se *apiStatusError
		if errors.As(err, &se) && se.status == http.StatusNotFound {
			return false, nil
		}
		return false, err
	}
	return out.Data.ID != "", nil
}

// CompactSession requests native compaction of the session context.
func (s *Server) CompactSession(ctx context.Context, sessionID string) error {
	body := map[string]any{"id": engine.NewMessageID()}
	return s.do(ctx, http.MethodPost, "/api/session/"+url.PathEscape(sessionID)+"/compact", body, nil)
}

// CreateSession creates a top-level session and returns its id.
func (s *Server) CreateSession(ctx context.Context, title string) (string, error) {
	var out struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := s.do(ctx, http.MethodPost, "/api/session", map[string]any{"title": title}, &out); err != nil {
		return "", err
	}
	if out.Data.ID == "" {
		return "", errors.New("engine api: session created without id")
	}
	return out.Data.ID, nil
}

// SetModel selects the model for a session.
func (s *Server) SetModel(ctx context.Context, sessionID, providerID, modelID string) error {
	body := map[string]any{"model": map[string]any{"providerID": providerID, "id": modelID}}
	return s.do(ctx, http.MethodPost, "/api/session/"+sessionID+"/model", body, nil)
}

// SwitchAgent changes the agent used by a session from its next model call.
// The engine ships a "plan" primary agent that denies file edits and a
// "build" agent that allows them.
func (s *Server) SwitchAgent(ctx context.Context, sessionID, agent string) error {
	body := map[string]any{"agent": agent}
	return s.do(ctx, http.MethodPost, "/api/session/"+sessionID+"/agent", body, nil)
}

// Prompt sends a user message to the session. When messageID is set, retries
// reuse the same admission id so the engine can deduplicate them.
func (s *Server) Prompt(ctx context.Context, sessionID, text, messageID string) error {
	body := map[string]any{"text": text}
	if messageID != "" {
		body["id"] = messageID
	}
	return s.do(ctx, http.MethodPost, "/api/session/"+sessionID+"/prompt", body, nil)
}

// Interrupt stops the current execution without deleting the session.
func (s *Server) Interrupt(ctx context.Context, sessionID string) error {
	return s.do(ctx, http.MethodPost, "/api/session/"+sessionID+"/interrupt", nil, nil)
}

// MoveSession moves a session to another project directory, preserving its
// transcript and history. The engine applies the new directory to the next
// turn and to session-scoped path resolution.
func (s *Server) MoveSession(ctx context.Context, sessionID, directory string) error {
	body := map[string]any{"directory": directory}
	return s.do(ctx, http.MethodPost, "/api/session/"+url.PathEscape(sessionID)+"/move", body, nil)
}

// ReplyPermission answers a pending permission request. decision is one of
// "once", "always" or "reject".
func (s *Server) ReplyPermission(ctx context.Context, sessionID, requestID, decision string) error {
	if decision == "" {
		decision = "once"
	}
	body := map[string]any{"decision": decision}
	return s.do(ctx, http.MethodPost, "/api/session/"+sessionID+"/permission/"+requestID+"/reply", body, nil)
}

// ReplyForm answers a pending session form (question or confirm).
func (s *Server) ReplyForm(ctx context.Context, sessionID, formID string, answer map[string]any) error {
	body := map[string]any{"answer": answer}
	return s.do(ctx, http.MethodPost, "/api/session/"+url.PathEscape(sessionID)+"/form/"+url.PathEscape(formID)+"/reply", body, nil)
}

// CancelForm dismisses a pending session form, optionally with a reason.
func (s *Server) CancelForm(ctx context.Context, sessionID, formID, message string) error {
	path := "/api/session/" + url.PathEscape(sessionID) + "/form/" + url.PathEscape(formID)
	if strings.TrimSpace(message) != "" {
		path += "?message=" + url.QueryEscape(message)
	}
	return s.do(ctx, http.MethodDelete, path, nil, nil)
}

// DeleteSession removes a session and its children.
func (s *Server) DeleteSession(ctx context.Context, sessionID string) error {
	return s.do(ctx, http.MethodDelete, "/api/session/"+sessionID, nil, nil)
}

// Events subscribes to the server event stream. ready receives nil once the
// subscription is established or the connection error otherwise. out and errc
// close when ctx is canceled or the connection ends.
func (s *Server) Events(ctx context.Context) (<-chan Event, <-chan error, <-chan error) {
	out := make(chan Event, 128)
	errc := make(chan error, 1)
	ready := make(chan error, 1)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.URL+"/api/event", nil)
	if err != nil {
		ready <- err
		close(ready)
		errc <- err
		close(errc)
		close(out)
		return out, errc, ready
	}
	req.SetBasicAuth("opencode", s.Password)
	go func() {
		defer close(ready)
		defer close(out)
		defer close(errc)
		resp, err := s.httpClient().Do(req)
		if err != nil {
			if ctx.Err() != nil {
				ready <- ctx.Err()
				return
			}
			ready <- err
			errc <- err
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 400 {
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			apiErr := apiError(resp.StatusCode, raw)
			ready <- apiErr
			errc <- apiErr
			return
		}
		ready <- nil
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if payload == "" || payload == "[DONE]" {
				continue
			}
			var ev Event
			if json.Unmarshal([]byte(payload), &ev) != nil || ev.Type == "" {
				continue
			}
			select {
			case out <- ev:
			case <-ctx.Done():
				return
			}
		}
		if err := sc.Err(); err != nil && ctx.Err() == nil {
			errc <- err
		}
	}()
	return out, errc, ready
}
