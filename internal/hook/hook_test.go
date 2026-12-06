package hook

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type call struct {
	self string
	args []string
}

// fake swaps the clock, cache dir and spawn for the test and returns the
// recorded spawns and a function that moves the clock.
func fake(t *testing.T) (*[]call, func(time.Duration)) {
	t.Helper()
	dir := t.TempDir()
	clock := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	var calls []call
	oldNow, oldCache, oldSpawn := now, cacheDir, spawn
	now = func() time.Time { return clock }
	cacheDir = func() (string, error) { return dir, nil }
	spawn = func(self string, args []string, _, _ string) error {
		calls = append(calls, call{self, args})
		return nil
	}
	t.Cleanup(func() { now, cacheDir, spawn = oldNow, oldCache, oldSpawn })
	t.Setenv("AOSPLANE_RECEIPT", "")
	return &calls, func(d time.Duration) { clock = clock.Add(d) }
}

func run(t *testing.T, stdin string) {
	t.Helper()
	if err := Run("claude", strings.NewReader(stdin), "/bin/receipt"); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestOffSkips(t *testing.T) {
	for _, v := range []string{"off", "0", "false", "OFF"} {
		calls, _ := fake(t)
		t.Setenv("AOSPLANE_RECEIPT", v)
		run(t, `{"cwd":"/repo","hook_event_name":"SessionEnd"}`)
		if len(*calls) != 0 {
			t.Fatalf("AOSPLANE_RECEIPT=%s: spawned %v", v, *calls)
		}
	}
}

func TestSettle(t *testing.T) {
	calls, advance := fake(t)
	stop := `{"cwd":"/repo","hook_event_name":"Stop"}`
	run(t, stop)
	first := (*calls)[0].args
	if n := len(first); n < 2 || first[n-2] != "--settle" {
		t.Fatalf("Stop args = %v, want --settle TOKEN", first)
	}
	if !Latest("/repo", first[len(first)-1]) {
		t.Fatal("first token not latest before a second turn")
	}
	advance(time.Second)
	run(t, stop)
	second := (*calls)[1].args
	if Latest("/repo", first[len(first)-1]) {
		t.Fatal("first token still latest after a second turn")
	}
	if !Latest("/repo", second[len(second)-1]) {
		t.Fatal("second token not latest")
	}
	run(t, `{"cwd":"/other","hook_event_name":"Stop"}`)
	if !Latest("/repo", second[len(second)-1]) {
		t.Fatal("another folder's turn replaced this folder's token")
	}
}

func TestSessionEndPostsNow(t *testing.T) {
	calls, advance := fake(t)
	run(t, `{"cwd":"/repo","hook_event_name":"Stop"}`)
	stopToken := (*calls)[0].args[len((*calls)[0].args)-1]
	advance(time.Second)
	run(t, `{"cwd":"/repo","hook_event_name":"SessionEnd"}`)
	if got := (*calls)[1].args; strings.Join(got, " ") != "post --quiet --cwd /repo" {
		t.Fatalf("SessionEnd args = %v", got)
	}
	if Latest("/repo", stopToken) {
		t.Fatal("the Stop post would still run after SessionEnd posted")
	}
}

func TestCwd(t *testing.T) {
	calls, _ := fake(t)
	run(t, `{"cwd":"/from/stdin","hook_event_name":"Stop"}`)
	wd, _ := os.Getwd()
	run(t, `{"hook_event_name":"Stop"}`)
	want := [][]string{
		{"post", "--quiet", "--cwd", "/from/stdin", "--settle", "2026-12-06T12:00:00Z"},
		{"post", "--quiet", "--cwd", wd, "--settle", "2026-12-06T12:00:00Z"},
	}
	if len(*calls) != 2 {
		t.Fatalf("%d spawns, want 2", len(*calls))
	}
	for i, c := range *calls {
		if c.self != "/bin/receipt" || strings.Join(c.args, " ") != strings.Join(want[i], " ") {
			t.Errorf("spawn %d = %s %v, want /bin/receipt %v", i, c.self, c.args, want[i])
		}
	}
}

func TestMalformedStdin(t *testing.T) {
	for _, in := range []string{"", "not json", `{"cwd":`, `["x"]`, `{"cwd":42}`} {
		calls, advance := fake(t)
		run(t, in)
		if len(*calls) != 1 {
			t.Fatalf("stdin %q: %d spawns, want 1 (cwd fallback)", in, len(*calls))
		}
		advance(time.Hour)
	}
}

func TestSpawnDetachedWritesLog(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	logPath := filepath.Join(t.TempDir(), "hook.log")
	if err := os.WriteFile(logPath, make([]byte, maxLog+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := spawnDetached(sh, []string{"-c", "echo child-ran"}, logPath, "header\n"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		b, _ := os.ReadFile(logPath)
		if string(b) == "header\nchild-ran\n" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("log = %q (len %d), want truncated header and child output", b[:min(len(b), 64)], len(b))
		}
		time.Sleep(20 * time.Millisecond)
	}
}
