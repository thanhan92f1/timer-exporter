package collector

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTrackerObserve(t *testing.T) {
	tr := NewSuccessTracker()
	if _, ok := tr.Observe("a.timer", time.Time{}); ok {
		t.Fatal("empty tracker reported a success")
	}
	t1 := time.Unix(1000, 0)
	t2 := time.Unix(2000, 0)
	if got, ok := tr.Observe("a.timer", t2); !ok || !got.Equal(t2) {
		t.Fatalf("Observe(t2) = %v, %v", got, ok)
	}
	// An older observation never moves the value backwards.
	if got, _ := tr.Observe("a.timer", t1); !got.Equal(t2) {
		t.Fatalf("Observe(t1) = %v, want %v", got, t2)
	}
	if got, _ := tr.Observe("a.timer", time.Time{}); !got.Equal(t2) {
		t.Fatalf("query = %v, want %v", got, t2)
	}
}

func TestTrackerSaveLoad(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")

	tr := NewSuccessTracker()
	tr.Observe("a.timer", time.UnixMicro(1_800_000_000_250_000))
	tr.Observe("b.timer", time.Unix(1_700_000_000, 0))
	if err := tr.Save(path); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("temporary file left behind: %v", entries)
	}

	loaded := NewSuccessTracker()
	if err := loaded.Load(path); err != nil {
		t.Fatal(err)
	}
	got, ok := loaded.Observe("a.timer", time.Time{})
	if !ok || got.UnixMicro() != 1_800_000_000_250_000 {
		t.Errorf("a.timer = %v (%d), %v", got, got.UnixMicro(), ok)
	}
	if got, _ := loaded.Observe("b.timer", time.Time{}); got.Unix() != 1_700_000_000 {
		t.Errorf("b.timer = %v", got)
	}

	// Load merges: a newer in-memory value wins over the file.
	newer := time.Unix(1_900_000_000, 0)
	loaded.Observe("b.timer", newer)
	if err := loaded.Load(path); err != nil {
		t.Fatal(err)
	}
	if got, _ := loaded.Observe("b.timer", time.Time{}); !got.Equal(newer) {
		t.Errorf("Load overwrote a newer value: %v", got)
	}
}

func TestTrackerLoadMissingFile(t *testing.T) {
	tr := NewSuccessTracker()
	if err := tr.Load(filepath.Join(t.TempDir(), "missing.json")); err != nil {
		t.Fatalf("missing file should not be an error: %v", err)
	}
}

func TestTrackerLoadErrors(t *testing.T) {
	for name, content := range map[string]string{
		"garbage": "not json",
		"version": `{"version": 7, "last_success_unix_seconds": {}}`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "state.json")
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := NewSuccessTracker().Load(path); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestTrackerLoadSkipsInvalidEntries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	content := `{"version": 1, "last_success_unix_seconds": {"ok.timer": 1700000000.5, "bad.timer": -1}}`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	tr := NewSuccessTracker()
	if err := tr.Load(path); err != nil {
		t.Fatal(err)
	}
	if _, ok := tr.Observe("bad.timer", time.Time{}); ok {
		t.Error("negative timestamp was loaded")
	}
	if got, ok := tr.Observe("ok.timer", time.Time{}); !ok || got.UnixMilli() != 1_700_000_000_500 {
		t.Errorf("ok.timer = %v, %v", got, ok)
	}
}

func TestTrackerSaveUnwritableDir(t *testing.T) {
	tr := NewSuccessTracker()
	err := tr.Save(filepath.Join(t.TempDir(), "no", "such", "dir", "state.json"))
	if err == nil || !strings.Contains(err.Error(), "no such file") {
		t.Fatalf("expected a no-such-directory error, got %v", err)
	}
}

func TestTrackerRetain(t *testing.T) {
	tr := NewSuccessTracker()
	tr.Observe("keep.timer", time.Unix(1, 0))
	tr.Observe("drop.timer", time.Unix(1, 0))
	tr.Retain(map[string]bool{"keep.timer": true})
	if _, ok := tr.Observe("keep.timer", time.Time{}); !ok {
		t.Error("keep.timer was dropped")
	}
	if _, ok := tr.Observe("drop.timer", time.Time{}); ok {
		t.Error("drop.timer was kept")
	}
}
