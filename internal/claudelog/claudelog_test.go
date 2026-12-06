package claudelog

import (
	"compress/gzip"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/aosplane-hq/aosplane-receipt/internal/activity"
)

const (
	root     = "testdata/projects"
	mainID   = "aaaaaaaa-0000-4000-8000-000000000001"
	otherID  = "bbbbbbbb-0000-4000-8000-000000000002"
	mainFile = root + "/-work-demo/" + mainID + ".jsonl"
)

func read(t *testing.T, root string, f activity.Filter) []activity.Session {
	t.Helper()
	sessions, err := Read(root, f)
	if err != nil {
		t.Fatal(err)
	}
	return sessions
}

func turns(s activity.Session) []string {
	var out []string
	for _, t := range s.Turns {
		out = append(out, fmt.Sprintf("%s %s %s fast=%v %v", t.At.Format("15:04:05"), t.Branch, t.Model, t.Fast, t.Usage))
	}
	return out
}

func actions(s activity.Session) []string {
	var out []string
	for _, a := range s.Actions {
		out = append(out, fmt.Sprintf("%s %s %s %q +%d -%d", a.At.Format("15:04:05"), a.Branch, a.Kind, a.Target, a.Added, a.Removed))
	}
	return out
}

func ids(sessions []activity.Session) []string {
	var out []string
	for _, s := range sessions {
		out = append(out, s.ID)
	}
	return out
}

func check(t *testing.T, name string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s:\n got %q\nwant %q", name, got, want)
	}
}

// One fixture covers: a response split over lines (msg_A, its Edit logged
// twice), subagent files under the parent's id (msg_S, and Workflow agent
// msg_W, whose malformed "edits" must not lose the turn), 5m/1h cache writes
// and the missing-breakdown fallback (msg_B), fast mode, a <synthetic> turn,
// an advisor iteration billed apart (msg_F), zero top-level usage beside real
// iterations (msg_G), a nested "type":"assistant" in a user line, a line cut
// off mid-write, and files that are not logs.
func TestRead(t *testing.T) {
	sessions := read(t, root, activity.Filter{})
	check(t, "sessions", ids(sessions), []string{mainID, otherID})
	s := sessions[0]
	if s.Harness != activity.ClaudeCode {
		t.Errorf("harness %q", s.Harness)
	}
	check(t, "turns", turns(s), []string{
		"10:01:00 feat/receipt claude-test-1 fast=false {10 20 100 10 20}",
		"10:01:30 feat/receipt claude-test-2 fast=false {7 8 0 0 0}",
		"10:01:40 feat/receipt claude-test-2 fast=false {11 12 0 0 0}",
		"10:02:00 feat/receipt claude-test-1 fast=true {5 7 0 50 0}",
		"10:04:00 other/branch claude-test-1 fast=false {1 1 0 0 0}",
		"10:05:00 feat/receipt claude-test-1 fast=false {2 3 0 0 0}",
		"10:06:00 feat/receipt claude-test-1 fast=false {4 10 200 6 0}",
		"10:06:00 feat/receipt claude-advisor-1 fast=false {1000 50 0 0 0}",
		"10:07:00 feat/receipt claude-test-1 fast=false {3 9 300 0 40}",
	})
	check(t, "actions", actions(s), []string{
		`10:01:01 feat/receipt read "/work/demo/a.go" +0 -0`,
		`10:01:02 feat/receipt edit "/work/demo/a.go" +2 -1`,
		`10:01:30 feat/receipt search "func Read" +0 -0`,
		`10:01:40 feat/receipt edit "/work/demo/w.go" +0 -0`,
		`10:02:00 feat/receipt edit "/work/demo/b.go" +1 -2`,
		`10:04:00 other/branch command "make deploy" +0 -0`,
		`10:05:00 feat/receipt edit "/work/demo/c.go" +3 -0`,
		`10:05:00 feat/receipt command "go test ./..." +0 -0`,
		`10:05:00 feat/receipt search "TODO" +0 -0`,
		`10:05:00 feat/receipt search "**/*.go" +0 -0`,
		`10:05:00 feat/receipt web "https://example.com/doc" +0 -0`,
		`10:05:00 feat/receipt web "go bufio" +0 -0`,
		`10:05:00 feat/receipt edit "/work/demo/n.ipynb" +0 -0`,
		`10:05:00 feat/receipt other "mcp__srv__tool" +0 -0`,
		`10:05:00 feat/receipt other "Task" +0 -0`,
	})
	if s.Turns[0].CWD != "/work/demo" {
		t.Errorf("cwd %q", s.Turns[0].CWD)
	}
}

func TestBranchHint(t *testing.T) {
	sessions := read(t, root, activity.Filter{BranchHint: "feat/receipt"})
	check(t, "sessions", ids(sessions), []string{mainID})
	for _, tu := range sessions[0].Turns {
		if tu.Branch != "feat/receipt" {
			t.Errorf("turn on %q", tu.Branch)
		}
	}
	for _, a := range sessions[0].Actions {
		if a.Branch != "feat/receipt" {
			t.Errorf("action on %q: %s", a.Branch, a.Target)
		}
	}
	if n, m := len(sessions[0].Turns), len(sessions[0].Actions); n != 8 || m != 14 {
		t.Errorf("%d turns, %d actions; want 8, 14", n, m)
	}

	// Claude Code writes & raw; encoding/json's default would escape it.
	sessions = read(t, root, activity.Filter{BranchHint: "fix/a&b"})
	check(t, "sessions", ids(sessions), []string{otherID})
	check(t, "actions", actions(sessions[0]), []string{`11:01:00 fix/a&b command "echo amp" +0 -0`})
}

// copyLog puts the main fixture under a fresh root, gzipped or not.
func copyLog(t *testing.T, gz bool) string {
	t.Helper()
	data, err := os.ReadFile(mainFile)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	name := filepath.Join(dir, "-p", mainID+".jsonl")
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if !gz {
		if err := os.WriteFile(name, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	f, err := os.Create(name + ".gz")
	if err != nil {
		t.Fatal(err)
	}
	w := gzip.NewWriter(f)
	w.Write(data)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestGzip(t *testing.T) {
	plain := read(t, copyLog(t, false), activity.Filter{})
	gz := read(t, copyLog(t, true), activity.Filter{})
	if len(plain) != 1 || !reflect.DeepEqual(plain, gz) {
		t.Errorf("gzip read differs:\n%v\n%v", plain, gz)
	}
}

func TestSince(t *testing.T) {
	dir := copyLog(t, false)
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(filepath.Join(dir, "-p", mainID+".jsonl"), old, old); err != nil {
		t.Fatal(err)
	}
	if got := read(t, dir, activity.Filter{Since: time.Now().Add(-24 * time.Hour)}); len(got) != 0 {
		t.Errorf("old file read: %v", ids(got))
	}
	if got := read(t, dir, activity.Filter{Since: time.Now().Add(-72 * time.Hour)}); len(got) != 1 {
		t.Errorf("recent file skipped")
	}
}

// A corrupt .jsonl.gz is skipped; the other logs are still read.
func TestCorruptGzipSkipped(t *testing.T) {
	dir := copyLog(t, false)
	if err := os.WriteFile(filepath.Join(dir, "-p", "cccccccc.jsonl.gz"), []byte("not gzip"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := read(t, dir, activity.Filter{}); len(got) != 1 || got[0].ID != mainID {
		t.Errorf("got %v", ids(got))
	}
}

func TestMissingRoot(t *testing.T) {
	if got := read(t, filepath.Join(t.TempDir(), "none"), activity.Filter{}); len(got) != 0 {
		t.Errorf("got %v", ids(got))
	}
}

// TestRealLogs measures Read on a real log folder; it prints counts only.
//
//	CLAUDELOG_ROOT=~/.claude/projects CLAUDELOG_SINCE=168h CLAUDELOG_BRANCH=main go test -run RealLogs -v ./internal/claudelog
func TestRealLogs(t *testing.T) {
	root := os.Getenv("CLAUDELOG_ROOT")
	if root == "" {
		t.Skip("set CLAUDELOG_ROOT to measure on real logs")
	}
	f := activity.Filter{BranchHint: os.Getenv("CLAUDELOG_BRANCH")}
	if d, err := time.ParseDuration(os.Getenv("CLAUDELOG_SINCE")); err == nil {
		f.Since = time.Now().Add(-d)
	}
	start := time.Now()
	sessions := read(t, root, f)
	elapsed := time.Since(start)
	var turns, actions int
	for _, s := range sessions {
		turns += len(s.Turns)
		actions += len(s.Actions)
	}
	t.Logf("%v: %d sessions, %d turns, %d actions", elapsed, len(sessions), turns, actions)
}

// A response's early lines can log partial usage: the streamed output so far,
// and no advisor call yet. The final counts on a later line are what is billed.
func TestSplitLinesKeepFinalUsage(t *testing.T) {
	dir := t.TempDir()
	line := func(out int, advisor string) string {
		return `{"type":"assistant","sessionId":"s1","cwd":"/w","gitBranch":"b","timestamp":"2026-01-01T10:00:00.000Z",` +
			`"message":{"model":"claude-test-1","id":"msg_P","content":[],"usage":{"input_tokens":3,"output_tokens":` + fmt.Sprint(out) +
			`,"cache_read_input_tokens":100,"cache_creation_input_tokens":0,"iterations":[{"input_tokens":3,"output_tokens":1,"type":"message"}` + advisor + `]}}}` + "\n"
	}
	advisor := `,{"input_tokens":900,"output_tokens":40,"type":"advisor_message","model":"claude-advisor-1"}`
	log := line(5, "") + line(50, advisor) + line(50, advisor)
	if err := os.MkdirAll(filepath.Join(dir, "-w"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "-w", "s1.jsonl"), []byte(log), 0o644); err != nil {
		t.Fatal(err)
	}
	sessions := read(t, dir, activity.Filter{})
	if len(sessions) != 1 {
		t.Fatalf("sessions %v", ids(sessions))
	}
	check(t, "turns", turns(sessions[0]), []string{
		"10:00:00 b claude-test-1 fast=false {3 50 100 0 0}",
		"10:00:00 b claude-advisor-1 fast=false {900 40 0 0 0}",
	})
}
