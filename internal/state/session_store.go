package state

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

const sessionRecordVersion = 1

// SessionConfig is the interactive state restored with a project session.
type SessionConfig struct {
	Model          string  `json:"model,omitempty"`
	AgentMode      string  `json:"agent_mode,omitempty"`
	Budget         float64 `json:"budget"`
	PermissionMode string  `json:"permission_mode,omitempty"`
}

// TranscriptMessage is one persisted entry of the TUI transcript.
type TranscriptMessage struct {
	Role       string `json:"role"`
	Text       string `json:"text,omitempty"`
	Delivery   string `json:"delivery,omitempty"`
	ToolID     string `json:"tool_id,omitempty"`
	ToolName   string `json:"tool_name,omitempty"`
	ToolInput  string `json:"tool_input,omitempty"`
	ToolStatus string `json:"tool_status,omitempty"`
}

// SessionRecord is the warden-owned persistent session for one workdir.
type SessionRecord struct {
	Version         int                 `json:"version"`
	Workdir         string              `json:"workdir"`
	EngineSessionID string              `json:"engine_session_id"`
	Config          SessionConfig       `json:"config"`
	Transcript      []TranscriptMessage `json:"transcript"`
	UpdatedAt       time.Time           `json:"updated_at"`
}

// SessionStore persists one active interactive session per canonical workdir.
type SessionStore struct {
	dir        string
	workdir    string
	key        string
	recordPath string
	lockPath   string
	lock       *os.File
}

// NewSessionStore returns a store rooted next to the warden state file.
func NewSessionStore(stateFile, workdir string) *SessionStore {
	dir := filepath.Join(filepath.Dir(stateFile), "sessions")
	sum := sha256.Sum256([]byte(workdir))
	key := hex.EncodeToString(sum[:])
	return &SessionStore{
		dir:        dir,
		workdir:    workdir,
		key:        key,
		recordPath: filepath.Join(dir, key+".json"),
		lockPath:   filepath.Join(dir, key+".lock"),
	}
}

// Workdir returns the canonical workdir key owned by this store.
func (s *SessionStore) Workdir() string { return s.workdir }

// Lock attempts to acquire the exclusive per-workdir lock without blocking.
func (s *SessionStore) Lock() (bool, error) {
	if s.lock != nil {
		return true, nil
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return false, fmt.Errorf("session store: %w", err)
	}
	f, err := os.OpenFile(s.lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return false, fmt.Errorf("session lock: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return false, nil
		}
		return false, fmt.Errorf("session lock: %w", err)
	}
	s.lock = f
	return true, nil
}

// Unlock releases the per-workdir lock if held.
func (s *SessionStore) Unlock() error {
	if s.lock == nil {
		return nil
	}
	f := s.lock
	s.lock = nil
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return f.Close()
}

// Load reads the persisted record. Missing files return (nil, false, nil).
func (s *SessionStore) Load() (*SessionRecord, bool, error) {
	raw, err := os.ReadFile(s.recordPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("read session: %w", err)
	}
	var rec SessionRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return nil, false, fmt.Errorf("parse session: %w", err)
	}
	if rec.Version != 0 && rec.Version != sessionRecordVersion {
		return nil, false, fmt.Errorf("unsupported session schema version %d", rec.Version)
	}
	if rec.Workdir != "" && rec.Workdir != s.workdir {
		return nil, false, fmt.Errorf("session record belongs to %s, not %s", rec.Workdir, s.workdir)
	}
	return &rec, true, nil
}

// Save atomically writes the session record with private permissions.
func (s *SessionStore) Save(rec *SessionRecord) error {
	if rec == nil {
		return errors.New("session store: nil record")
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return fmt.Errorf("session store: %w", err)
	}
	rec.Version = sessionRecordVersion
	rec.Workdir = s.workdir
	rec.UpdatedAt = time.Now().UTC()
	raw, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return fmt.Errorf("encode session: %w", err)
	}
	tmp, err := os.CreateTemp(s.dir, "."+s.key+".*.tmp")
	if err != nil {
		return fmt.Errorf("session temp: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		cleanup()
		return fmt.Errorf("write session: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, s.recordPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("save session: %w", err)
	}
	return nil
}

// Remove deletes the persisted record for this workdir, if present.
func (s *SessionStore) Remove() error {
	if err := os.Remove(s.recordPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove session: %w", err)
	}
	return nil
}

// HasRecord reports whether a session record currently exists.
func (s *SessionStore) HasRecord() (bool, error) {
	_, err := os.Stat(s.recordPath)
	if err == nil {
		return true, nil
	}
	if os.IsNotExist(err) {
		return false, nil
	}
	return false, err
}
