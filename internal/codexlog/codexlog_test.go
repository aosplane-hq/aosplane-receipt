package codexlog

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/aosplane-hq/aosplane-receipt/internal/activity"
)

type obj = map[string]any

const t0 = "2026-11-01T10:00:00.000Z"

func ts(sec int) string {
	return time.Date(2026, 11, 1, 10, 0, sec, 0, time.UTC).Format(time.RFC3339Nano)
}

func rec(at, typ string, payload any) string {
	b, err := json.Marshal(obj{"timestamp": at, "type": typ, "payload": payload})
	if err != nil {
		panic(err)
	}
	return string(b)
}

func meta(id, sessionID, cwd string, git any) string {
	return rec(t0, "session_meta", obj{"id": id, "session_id": sessionID, "cwd": cwd, "git": git, "cli_version": "0.167.0"})
}

func turnCtx(at, model, cwd string) string {
	return rec(at, "turn_context", obj{"model": model, "cwd": cwd})
}

func usage(in, cached, out int64) obj {
	return obj{"input_tokens": in, "cached_input_tokens": cached, "cache_write_input_tokens": 0,
		"output_tokens": out, "reasoning_output_tokens": 0, "total_tokens": in + out}
}

func tokenCount(at string, last, total obj) string {
	var info any
	if last != nil {
		info = obj{"last_token_usage": last, "total_token_usage": total}
	}
	return rec(at, "event_msg", obj{"type": "token_count", "info": info})
}

func usageRecord(at, responseID string, u obj) string {
	return rec(at, "token_usage_record", obj{"response_id": responseID, "usage": u})
}

func fnCall(at, callID, name string, args any) string {
	b, _ := json.Marshal(args)
	return rec(at, "response_item", obj{"type": "function_call", "call_id": callID, "name": name, "arguments": string(b)})
}

func customCall(at, callID, name, input string) string {
	return rec(at, "response_item", obj{"type": "custom_tool_call", "call_id": callID, "name": name, "input": input})
}

// write puts lines in root/2026/11/01/rollout-...-<uuid>.jsonl, zstd-compressed
// when zst is set, and returns the path.
func write(t *testing.T, root, uuid string, zst bool, lines ...string) string {
	t.Helper()
	dir := filepath.Join(root, "2026", "11", "01")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	data := []byte(strings.Join(lines, "\n") + "\n")
	path := filepath.Join(dir, "rollout-2026-11-01T10-00-00-"+uuid+".jsonl")
	if zst {
		enc, err := zstd.NewWriter(nil)
		if err != nil {
			t.Fatal(err)
		}
		data = enc.EncodeAll(data, nil)
		path += ".zst"
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func read(t *testing.T, root string, f activity.Filter) map[string]activity.Session {
	t.Helper()
	ss, err := Read(root, f)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]activity.Session{}
	for _, s := range ss {
		if s.Harness != activity.Codex {
			t.Errorf("harness %q", s.Harness)
		}
		out[s.ID] = s
	}
	return out
}

func TestMissingRoot(t *testing.T) {
	ss, err := Read(filepath.Join(t.TempDir(), "nope"), activity.Filter{})
	if len(ss) != 0 || err != nil {
		t.Fatalf("got %v, %v", ss, err)
	}
}

// A file that cannot be opened is skipped; the others are still read.
func TestUnreadableFileSkipped(t *testing.T) {
	root := t.TempDir()
	good := write(t, root, "good", false, meta("G", "G", "/r", nil))
	// A dangling symlink fails to open even for root.
	bad := filepath.Join(filepath.Dir(good), "rollout-2026-11-01T09-00-00-bad.jsonl")
	if err := os.Symlink(filepath.Join(root, "missing"), bad); err != nil {
		t.Skip("no symlinks here:", err)
	}
	if got := read(t, root, activity.Filter{}); len(got) != 1 || got["G"].ID != "G" {
		t.Errorf("got %v", got)
	}
}

// One session, read from plain and from zstd files, covers token_count with
// null info, cached-input subtraction, the token_count fallback dedupe, a
// model switch, and a git branch.
func TestPlainAndZstd(t *testing.T) {
	lines := []string{
		meta("S", "S", "/repo", obj{"commit_hash": "abc", "branch": "feat/x", "repository_url": "git@example:o/r"}),
		turnCtx(ts(1), "gpt-a", "/repo"),
		tokenCount(ts(2), nil, nil), // info null: not billed
		tokenCount(ts(3), usage(1000, 800, 50), usage(1000, 800, 50)),
		tokenCount(ts(4), usage(1000, 800, 50), usage(1000, 800, 50)), // repeat
		turnCtx(ts(5), "gpt-b", "/repo/sub"),
		tokenCount(ts(6), usage(300, 0, 7), usage(1300, 800, 57)),
		`{"timestamp":"` + ts(7) + `","type":"event_msg","payload":{"type":"token_cou`, // torn last line
	}
	want := []activity.Turn{
		{At: mustTime(ts(3)), CWD: "/repo", Branch: "feat/x", Model: "gpt-a",
			Usage: activity.Usage{Input: 200, CacheRead: 800, Output: 50}},
		{At: mustTime(ts(6)), CWD: "/repo/sub", Branch: "feat/x", Model: "gpt-b",
			Usage: activity.Usage{Input: 300, Output: 7}},
	}
	for _, zst := range []bool{false, true} {
		root := t.TempDir()
		write(t, root, "S", zst, lines...)
		got := read(t, root, activity.Filter{})
		if len(got) != 1 || !reflect.DeepEqual(got["S"].Turns, want) {
			t.Errorf("zst=%v: turns %+v, want %+v", zst, got["S"].Turns, want)
		}
	}
}

// Newer files carry a token_usage_record next to each token_count; records
// win, once per response_id, and include a compaction response that
// token_count never reports.
func TestUsageRecordsWinOverTokenCount(t *testing.T) {
	root := t.TempDir()
	u1, u2, comp := usage(100, 40, 10), usage(200, 150, 20), usage(5000, 0, 300)
	write(t, root, "R", false,
		meta("R", "R", "/repo", nil),
		turnCtx(ts(1), "gpt-a", "/repo"),
		tokenCount(ts(2), u1, u1),
		usageRecord(ts(2), "resp_1", u1),
		tokenCount(ts(3), u2, usage(300, 190, 30)),
		usageRecord(ts(3), "resp_2", u2),
		usageRecord(ts(3), "resp_2", u2), // duplicate line
		usageRecord(ts(4), "resp_compact", comp),
	)
	turns := read(t, root, activity.Filter{})["R"].Turns
	var total activity.Usage
	for _, tr := range turns {
		total = total.Add(tr.Usage)
		if tr.Branch != "" {
			t.Errorf("branch %q with null git", tr.Branch)
		}
	}
	want := activity.Usage{Input: 60 + 50 + 5000, CacheRead: 190, Output: 330}
	if len(turns) != 3 || total != want {
		t.Errorf("got %d turns, total %+v; want 3, %+v", len(turns), total, want)
	}
}

// Cache writes and reasoning: reasoning is already inside output_tokens.
func TestCacheWriteAndReasoning(t *testing.T) {
	root := t.TempDir()
	write(t, root, "W", false,
		meta("W", "W", "/r", nil),
		usageRecord(ts(1), "r1", obj{"input_tokens": 1000, "cached_input_tokens": 600,
			"cache_write_input_tokens": 300, "output_tokens": 90, "reasoning_output_tokens": 70}),
	)
	got := read(t, root, activity.Filter{})["W"].Turns
	want := activity.Usage{Input: 400, CacheRead: 600, CacheWrite5m: 300, Output: 90}
	if len(got) != 1 || got[0].Usage != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

// session_id falls back to id, then to the uuid in the file name.
func TestSessionIDFallbacks(t *testing.T) {
	root := t.TempDir()
	write(t, root, "only-id", false, rec(t0, "session_meta", obj{"id": "I", "cwd": "/r"}))
	write(t, root, "0198a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b", false, turnCtx(ts(1), "gpt-a", "/r"))
	got := read(t, root, activity.Filter{})
	_, okID := got["I"]
	_, okName := got["0198a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"]
	if len(got) != 2 || !okID || !okName {
		t.Errorf("got ids %v", got)
	}
}

func TestActions(t *testing.T) {
	root := t.TempDir()
	patch := strings.Join([]string{
		"*** Begin Patch",
		"*** Add File: a.go",
		"+package a",
		"+",
		"*** Update File: b.go",
		"@@ func b",
		" ctx",
		"-old",
		"+new1",
		"+new2",
		"*** Delete File: c.go",
		"*** End Patch",
	}, "\n")
	write(t, root, "A", false,
		meta("A", "A", "/repo", obj{"branch": "main"}),
		turnCtx(ts(1), "gpt-a", "/repo/w"),
		fnCall(ts(2), "c1", "exec_command", obj{"cmd": "go test ./..."}),
		fnCall(ts(3), "c2", "shell", obj{"command": []string{"bash", "-lc", "ls -la"}}),
		rec(ts(4), "response_item", obj{"type": "local_shell_call", "call_id": "c3",
			"action": obj{"type": "exec", "command": []string{"git", "status"}}}),
		customCall(ts(5), "c4", "apply_patch", patch),
		fnCall(ts(6), "c5", "apply_patch", obj{"input": patch}),
		fnCall(ts(7), "c6", "shell", obj{"command": []string{"apply_patch", patch}}),
		rec(ts(8), "response_item", obj{"type": "web_search_call", "id": "ws1", "status": "completed",
			"action": obj{"type": "search", "query": "zstd go"}}),
		rec(ts(9), "response_item", obj{"type": "function_call", "call_id": "c7", "namespace": "mcp__srv",
			"name": "js", "arguments": "{}"}),
		customCall(ts(10), "c8", "exec",
			"const r = await tools.exec_command({cmd: \"make \\\"all\\\"\", yield_time_ms: 1});\n"+
				"await tools.web__run({search_query: [{q: `codex rollout`}]});\n"+
				"await tools.exec_command({cmd: 'echo \\'hi\\' \"x\"'});\n"+
				"await tools.web__run({search_query: [{q: `${topic} news`}]});\n"+
				"await tools.write_stdin({session_id: 1, chars: \"\"});"),
		customCall(ts(11), "c9", "exec", "text('no tools')"),
		fnCall(ts(12), "c1", "exec_command", obj{"cmd": "go test ./..."}), // repeated call_id
		rec(ts(13), "response_item", obj{"type": "reasoning", "encrypted_content": "gAAAA"}),
	)
	edits := func(at int) []activity.Action {
		e := func(p string, add, rm int) activity.Action {
			return activity.Action{At: mustTime(ts(at)), CWD: "/repo/w", Branch: "main", Kind: activity.Edit, Target: p, Added: add, Removed: rm}
		}
		return []activity.Action{e("a.go", 2, 0), e("b.go", 2, 1), e("c.go", 0, 0)}
	}
	a := func(at int, k activity.ActionKind, target string) activity.Action {
		return activity.Action{At: mustTime(ts(at)), CWD: "/repo/w", Branch: "main", Kind: k, Target: target}
	}
	want := []activity.Action{
		a(2, activity.Command, "go test ./..."),
		a(3, activity.Command, "bash -lc ls -la"),
		a(4, activity.Command, "git status"),
	}
	want = append(want, edits(5)...)
	want = append(want, edits(6)...)
	want = append(want, edits(7)...)
	want = append(want,
		a(8, activity.Web, "zstd go"),
		a(9, activity.Other, "mcp__srv__js"),
		a(10, activity.Command, `make "all"`),
		a(10, activity.Web, "codex rollout"),
		a(10, activity.Command, `echo 'hi' "x"`),
		a(10, activity.Web, "web__run"), // interpolated: tool name
		a(10, activity.Other, "write_stdin"),
		a(11, activity.Other, "exec"),
	)
	got := read(t, root, activity.Filter{})["A"].Actions
	if !reflect.DeepEqual(got, want) {
		t.Errorf("actions:\n got %+v\nwant %+v", got, want)
	}
}

// A subagent thread has its own file, keyed to the parent's session_id, and
// replays the parent's meta and forked calls; it merges into the parent.
func TestSubagentMergesAndDedupes(t *testing.T) {
	root := t.TempDir()
	write(t, root, "1-parent", false,
		meta("P", "P", "/repo", nil),
		turnCtx(ts(1), "gpt-a", "/repo"),
		usageRecord(ts(2), "r1", usage(10, 0, 1)),
		fnCall(ts(2), "c1", "exec_command", obj{"cmd": "ls"}),
	)
	write(t, root, "2-child", true,
		meta("C", "P", "/repo", nil),
		meta("P", "P", "/elsewhere", nil), // the parent's, ignored
		turnCtx(ts(3), "gpt-mini", "/repo"),
		fnCall(ts(3), "c1", "exec_command", obj{"cmd": "ls"}), // fork replay
		usageRecord(ts(4), "r2", usage(20, 0, 2)),
		fnCall(ts(4), "c2", "exec_command", obj{"cmd": "pwd"}),
	)
	got := read(t, root, activity.Filter{})
	s := got["P"]
	if len(got) != 1 || len(s.Turns) != 2 || len(s.Actions) != 2 {
		t.Fatalf("got %d sessions; P has %d turns, %d actions", len(got), len(s.Turns), len(s.Actions))
	}
	if s.Turns[1].Model != "gpt-mini" || s.Actions[0].At != mustTime(ts(2)) || s.Actions[1].Target != "pwd" {
		t.Errorf("turns %+v actions %+v", s.Turns, s.Actions)
	}
}

func TestSinceSkipsOldFiles(t *testing.T) {
	root := t.TempDir()
	old := write(t, root, "old", false, meta("O", "O", "/r", nil))
	write(t, root, "new", false, meta("N", "N", "/r", nil))
	cut := time.Now().Add(-time.Hour)
	if err := os.Chtimes(old, cut.Add(-time.Hour), cut.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	got := read(t, root, activity.Filter{Since: cut})
	if _, ok := got["O"]; ok || len(got) != 1 {
		t.Errorf("got %v", got)
	}
	if got := read(t, root, activity.Filter{}); len(got) != 2 {
		t.Errorf("zero filter: %d sessions", len(got))
	}
}

// CODEXLOG_REAL=1 go test -run Real -v reads ~/.codex/sessions and logs
// counts only.
func TestReal(t *testing.T) {
	if os.Getenv("CODEXLOG_REAL") == "" {
		t.Skip("set CODEXLOG_REAL=1")
	}
	home, _ := os.UserHomeDir()
	for _, dir := range []string{"sessions", "archived_sessions"} {
		start := time.Now()
		ss, err := Read(filepath.Join(home, ".codex", dir), activity.Filter{})
		if err != nil {
			t.Fatal(err)
		}
		turns, actions := 0, 0
		var total activity.Usage
		kinds := map[activity.ActionKind]int{}
		for _, s := range ss {
			turns += len(s.Turns)
			actions += len(s.Actions)
			for _, tr := range s.Turns {
				total = total.Add(tr.Usage)
			}
			for _, a := range s.Actions {
				kinds[a.Kind]++
			}
		}
		t.Logf("%s: sessions=%d turns=%d actions=%d kinds=%v usage=%+v elapsed=%v", dir, len(ss), turns, actions, kinds, total, time.Since(start))
	}
}

func mustTime(s string) time.Time {
	at, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		panic(err)
	}
	return at
}
