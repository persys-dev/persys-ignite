// Package state implements the "State Manager" component from the Ignite
// design doc: it tracks Desired State, Actual State, and reconciliation
// History.
//
// v1 uses an embedded, dependency-free JSON store on local disk rather than
// SQLite. Writes are atomic (write-temp + rename) and guarded by an
// in-process mutex, which is sufficient for Ignite's single-writer
// reconciliation loop. The Store interface is intentionally small so a
// SQLite or etcd-backed implementation (as the design doc anticipates for
// HA/distributed mode) can be dropped in later without touching callers.
package state

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// HistoryEvent records one reconciliation attempt for audit purposes.
type HistoryEvent struct {
	Timestamp time.Time `json:"timestamp"`
	Commit    string    `json:"commit"`
	Action    string    `json:"action"` // "bootstrap" | "reconcile" | "restore" | "upgrade"
	Success   bool      `json:"success"`
	Message   string    `json:"message"`
}

// Store persists desired/actual state and history to disk.
type Store interface {
	SaveDesired(v any) error
	LoadDesired(v any) (bool, error)
	SaveActual(v any) error
	LoadActual(v any) (bool, error)
	AppendHistory(e HistoryEvent) error
	History(limit int) ([]HistoryEvent, error)
	Close() error
}

type jsonStore struct {
	mu     sync.Mutex
	dir    string
	histFh *os.File
}

// Open initializes (creating if needed) a JSON-backed state store rooted at
// dir, e.g. /var/lib/persys-ignite/state.
func Open(dir string) (Store, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("creating state dir: %w", err)
	}
	histPath := filepath.Join(dir, "history.jsonl")
	fh, err := os.OpenFile(histPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o640)
	if err != nil {
		return nil, fmt.Errorf("opening history log: %w", err)
	}
	return &jsonStore{dir: dir, histFh: fh}, nil
}

func (s *jsonStore) path(name string) string {
	return filepath.Join(s.dir, name)
}

func atomicWriteJSON(path string, v any) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o640)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func readJSON(path string, v any) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if len(data) == 0 {
		return false, nil
	}
	if err := json.Unmarshal(data, v); err != nil {
		return true, err
	}
	return true, nil
}

func (s *jsonStore) SaveDesired(v any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return atomicWriteJSON(s.path("desired.json"), v)
}

func (s *jsonStore) LoadDesired(v any) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return readJSON(s.path("desired.json"), v)
}

func (s *jsonStore) SaveActual(v any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return atomicWriteJSON(s.path("actual.json"), v)
}

func (s *jsonStore) LoadActual(v any) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return readJSON(s.path("actual.json"), v)
}

func (s *jsonStore) AppendHistory(e HistoryEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e.Timestamp.IsZero() {
		e.Timestamp = time.Now().UTC()
	}
	data, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if _, err := s.histFh.Write(append(data, '\n')); err != nil {
		return err
	}
	return s.histFh.Sync()
}

func (s *jsonStore) History(limit int) ([]HistoryEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := os.Open(s.path("history.jsonl"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	var all []HistoryEvent
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		var e HistoryEvent
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			continue // skip malformed lines rather than fail the whole read
		}
		all = append(all, e)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if limit > 0 && len(all) > limit {
		all = all[len(all)-limit:]
	}
	return all, nil
}

func (s *jsonStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.histFh.Close()
}
