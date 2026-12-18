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

	cmd     *exec.Cmd
	client  *http.Client
	done    chan struct{}
	waitErr error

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
	s := &Server{cmd: cmd, done: make(chan struct{}), client: &http.Client{}}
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

func (s *Server) do(ctx context.Context, method, path string, body, out any) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.URL+path, reader)
	if err != nil {
		return err
	}
	req.SetBasicAuth("opencode", s.Password)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		return apiError(resp.StatusCode, raw)
	}
	if out != nil && len(raw) > 0 {
		return json.Unmarshal(raw, out)
	}
	return nil
}

type apiErrorBody struct {
	Tag     string `json:"_tag"`
	Message string `json:"message"`
}

func apiError(status int, raw []byte) error {
	var e apiErrorBody
	if json.Unmarshal(raw, &e) == nil && e.Message != "" {
		return fmt.Errorf("engine api: %s (%d)", e.Message, status)
	}
	return fmt.Errorf("engine api: status %d", status)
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

// Events subscribes to the server event stream. The channel closes when ctx is
// canceled or the connection ends. The caller owns the returned cancel.
func (s *Server) Events(ctx context.Context) (<-chan Event, <-chan error) {
	out := make(chan Event, 128)
	errc := make(chan error, 1)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.URL+"/api/event", nil)
	if err != nil {
		errc <- err
		close(out)
		return out, errc
	}
	req.SetBasicAuth("opencode", s.Password)
	go func() {
		defer close(out)
		defer close(errc)
		resp, err := s.client.Do(req)
		if err != nil {
			if ctx.Err() == nil {
				errc <- err
			}
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 400 {
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			errc <- apiError(resp.StatusCode, raw)
			return
		}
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
	return out, errc
}
