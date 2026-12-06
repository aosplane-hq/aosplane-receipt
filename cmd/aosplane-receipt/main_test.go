package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLockPR(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache", "x.lock")

	unlock, ok := lockPR(path, 0, time.Minute)
	if !ok {
		t.Fatal("first lock refused")
	}
	start := time.Now()
	if _, ok := lockPR(path, 300*time.Millisecond, time.Minute); ok {
		t.Fatal("second lock taken while the first is held")
	}
	if waited := time.Since(start); waited < 300*time.Millisecond {
		t.Errorf("gave up after %v; want the full wait", waited)
	}

	// Released while a second post waits: it gets the lock.
	go func() {
		time.Sleep(300 * time.Millisecond)
		unlock()
	}()
	unlock2, ok := lockPR(path, 5*time.Second, time.Minute)
	if !ok {
		t.Fatal("lock not taken after release")
	}
	unlock2()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("unlock left the lock file: %v", err)
	}

	// A lock left by a post that died is taken over at once.
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-3 * time.Minute)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if _, ok := lockPR(path, 0, 2*time.Minute); !ok {
		t.Error("stale lock not taken over")
	}

	if _, ok := lockPR("", 0, time.Minute); !ok {
		t.Error("no cache folder must not block the post")
	}
}

func TestPRWindow(t *testing.T) {
	created := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name  string
		start time.Time
		want  time.Time
	}{
		{"branch start unknown", time.Time{}, created},
		{"branch started first", created.Add(-48 * time.Hour), created.Add(-48 * time.Hour)},
		{"pull request opened first", created.Add(time.Hour), created},
	} {
		w := prWindow(c.start, created)
		if !w.receipt.Equal(c.want.Add(-time.Hour)) || !w.codex.Equal(c.want.Add(-time.Hour)) ||
			!w.claude.Equal(c.want.Add(-7*24*time.Hour)) {
			t.Errorf("%s: prWindow = %+v, want start %v", c.name, w, c.want)
		}
	}
}
