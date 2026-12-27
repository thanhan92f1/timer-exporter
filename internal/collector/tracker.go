package collector

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// SuccessTracker remembers the most recent successful completion of each
// timer's service.
//
// systemd only keeps the result of the latest run, so once a run fails the
// time of the previous success is lost. The tracker keeps it across scrapes
// (in memory) and, optionally, across process restarts (in a JSON state
// file), which is what textfile mode needs.
type SuccessTracker struct {
	mu   sync.Mutex
	last map[string]time.Time
}

// NewSuccessTracker returns an empty tracker.
func NewSuccessTracker() *SuccessTracker {
	return &SuccessTracker{last: make(map[string]time.Time)}
}

// Observe records a success at t for timer (if t is newer than what is
// known) and returns the newest known success. A zero t only queries.
func (s *SuccessTracker) Observe(timer string, t time.Time) (time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	prev, ok := s.last[timer]
	if !t.IsZero() && (!ok || t.After(prev)) {
		s.last[timer] = t
		return t, true
	}
	return prev, ok
}

// Retain forgets every timer not in keep, so that removed timers do not
// linger in the state file forever.
func (s *SuccessTracker) Retain(keep map[string]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for name := range s.last {
		if !keep[name] {
			delete(s.last, name)
		}
	}
}

type stateFile struct {
	Version     int                `json:"version"`
	LastSuccess map[string]float64 `json:"last_success_unix_seconds"`
}

// Load reads a state file written by Save. A missing file is not an error.
func (s *SuccessTracker) Load(path string) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var st stateFile
	if err := json.Unmarshal(data, &st); err != nil {
		return fmt.Errorf("parse state file %s: %w", path, err)
	}
	if st.Version != 1 {
		return fmt.Errorf("state file %s: unsupported version %d", path, st.Version)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for name, sec := range st.LastSuccess {
		if sec <= 0 {
			continue
		}
		t := time.UnixMicro(int64(sec * 1e6))
		if prev, ok := s.last[name]; !ok || t.After(prev) {
			s.last[name] = t
		}
	}
	return nil
}

// Save writes the tracker atomically (temporary file + rename).
func (s *SuccessTracker) Save(path string) error {
	s.mu.Lock()
	st := stateFile{Version: 1, LastSuccess: make(map[string]float64, len(s.last))}
	for name, t := range s.last {
		st.LastSuccess[name] = float64(t.UnixMicro()) / 1e6
	}
	s.mu.Unlock()

	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
