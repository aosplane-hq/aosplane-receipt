package receipt

import (
	"flag"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aosplane-hq/aosplane-receipt/internal/activity"
)

var update = flag.Bool("update", false, "rewrite testdata/render.golden")

var (
	since = time.Date(2026, 12, 6, 8, 0, 0, 0, time.UTC)
	at    = since.Add(time.Hour)
	use   = activity.Usage{Input: 100, Output: 50}
)

// inRepo stands for gitinfo's Contains: /repo is this worktree, /wt another
// worktree of the same repository.
func inRepo(cwd string) bool {
	return cwd == "/repo" || strings.HasPrefix(cwd, "/repo/") || strings.HasPrefix(cwd, "/wt/")
}

func TestBuildSelects(t *testing.T) {
	turn := func(cwd, branch string, when time.Time, u activity.Usage) activity.Turn {
		return activity.Turn{At: when, CWD: cwd, Branch: branch, Model: "claude-sonnet-4-5", Usage: u}
	}
	r := Build(Input{
		Contains: inRepo, Branch: "feat", Since: since, RepoRoot: "/repo", Now: at,
		Sessions: []activity.Session{
			{Harness: activity.ClaudeCode, ID: "aaaaaaaa-1111", Turns: []activity.Turn{
				turn("/repo", "feat", at, use),                        // branch match
				turn("/repo/sub", "feat", since.Add(-time.Hour), use), // branch match before Since still counts
				turn("/repo", "", at, use),                            // branch-less inside the window
				turn("/repo/sub", "", at, use),                        // branch-less in a subfolder
				turn("/repo", "", since.Add(-time.Minute), use),       // branch-less before the window
				turn("/repo", "other", at, use),                       // another branch
				turn("/elsewhere", "feat", at, use),                   // another repository
				turn("/repo", "feat", at, activity.Usage{}),           // nothing billed
				turn("/wt/x", "feat", at, use),                        // another worktree on this branch
			}},
			{Harness: activity.Codex, ID: "bbbbbbbb-2222", Turns: []activity.Turn{
				turn("/elsewhere", "", at, use),
			}, Actions: []activity.Action{
				{At: at, CWD: "/elsewhere", Kind: activity.Edit, Target: "/elsewhere/x.go", Added: 1},
			}},
			// A branch-less Codex session in another worktree is on another
			// branch, even though Contains accepts its folder.
			{Harness: activity.Codex, ID: "cccccccc-3333", Turns: []activity.Turn{
				turn("/wt/x", "", at, use),
			}, Actions: []activity.Action{
				{At: at, CWD: "/wt/x", Kind: activity.Edit, Target: "/wt/x/y.go", Added: 1},
			}},
		},
	})
	if r.Total.Turns != 5 || len(r.Sessions) != 1 || r.Sessions[0].ID != "aaaaaaaa" {
		t.Fatalf("Build kept %d turns in %d sessions: %+v", r.Total.Turns, len(r.Sessions), r.Sessions)
	}
	if r.Total.Usage != (activity.Usage{Input: 500, Output: 250}) {
		t.Errorf("usage = %+v", r.Total.Usage)
	}
	s := r.Sessions[0]
	if !s.First.Equal(since.Add(-time.Hour)) || !s.Last.Equal(at) {
		t.Errorf("span = %v – %v", s.First, s.Last)
	}
	if len(r.Harnesses) != 1 || r.Harnesses[0].Sessions != 1 || r.Harnesses[0].Turns != 5 {
		t.Errorf("harnesses = %+v", r.Harnesses)
	}
	if r.FilesEdited != 0 {
		t.Errorf("files edited = %d", r.FilesEdited)
	}
}

func TestBuildHidesLocalPaths(t *testing.T) {
	t.Setenv("HOME", "/home/dev")
	t.Setenv("USERPROFILE", "/home/dev") // os.UserHomeDir on Windows
	token := "gh" + "p_" + strings.Repeat("a1", 18)
	act := func(kind activity.ActionKind, target string) activity.Action {
		return activity.Action{At: at, CWD: "/home/dev/src/app", Branch: "feat", Kind: kind, Target: target}
	}
	r := Build(Input{
		Contains: func(string) bool { return true }, Branch: "feat", Since: since, RepoRoot: "/home/dev/src/app", Now: at,
		Sessions: []activity.Session{{Harness: activity.ClaudeCode, ID: "s1", Actions: []activity.Action{
			act(activity.Command, "go test /home/dev/src/app/internal/... && cat /home/dev/.npmrc"),
			act(activity.Edit, "/home/dev/src/app/notes/"+token+".txt"),
		}}},
	})
	if len(r.Sessions) != 1 {
		t.Fatalf("sessions = %+v", r.Sessions)
	}
	s := r.Sessions[0]
	if want := []string{"go test ./internal/... && cat ~/.npmrc"}; !reflect.DeepEqual(s.Commands, want) {
		t.Errorf("commands = %q, want %q", s.Commands, want)
	}
	if len(s.Files) != 1 || s.Files[0].Path != "notes/[REDACTED].txt" {
		t.Errorf("files = %+v", s.Files)
	}
}

func TestCommand(t *testing.T) {
	const root, home = "/home/dev/src/app", "/home/dev"
	for _, c := range []struct{ root, home, in, want string }{
		{root, home, "cd /home/dev/src/app/sub && ls /home/dev/src/app", "cd ./sub && ls ."},
		{root, home, "cp /home/dev/.netrc /tmp/x", "cp ~/.netrc /tmp/x"},
		{root, home, "/home/dev/bin/tool --token " + "abc" + "123", "~/bin/tool --token [REDACTED]"},
		{root, home, "go   test\n ./...", "go test ./..."},
		{"", "", "ls /home/dev", "ls /home/dev"},   // no root or home known
		{"/", "/", "ls /home/dev", "ls /home/dev"}, // a root of "/" is not shortened
		// Only whole absolute paths, as with the short folders of a container.
		{"/app", "/root", "git add src/app/layout.tsx && ls /app/src", "git add src/app/layout.tsx && ls ./src"},
		{"/x", "/root", "cat app/root.tsx /root/a", "cat app/root.tsx ~/a"},
		{"/app", "/root", `make --dir=/app/x "/app/y" /app /app`, `make --dir=./x "./y" . .`},
		{"/app", "/root", "ls /application /rootfs ~/app /app/app", "ls /application /rootfs ~/app ./app"},
	} {
		if got := command(c.in, c.root, c.home); got != c.want {
			t.Errorf("command(%q, %q, %q) = %q, want %q", c.in, c.root, c.home, got, c.want)
		}
	}
}

func TestCode(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"a\r</details>\r\r@octocat", "`a </details>  @octocat`"},
		{"a\tb\nc\x00d\x1be\u0085f", "`a b c d e f`"},
		{"x`y", "`` x`y ``"},
	} {
		if got := code(c.in); got != c.want {
			t.Errorf("code(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestBuildActions(t *testing.T) {
	act := func(kind activity.ActionKind, cwd, target string, added, removed int) activity.Action {
		return activity.Action{At: at, CWD: cwd, Branch: "feat", Kind: kind, Target: target, Added: added, Removed: removed}
	}
	r := Build(Input{
		Contains: inRepo, Branch: "feat", Since: since, RepoRoot: "/repo", Now: at,
		Sessions: []activity.Session{{Harness: activity.Codex, ID: "s1", Actions: []activity.Action{
			act(activity.Edit, "/repo", "/repo/a.go", 3, 1),
			act(activity.Edit, "/repo/sub", "b.go", 40, 0), // relative to the working folder
			act(activity.Edit, "/repo", "/repo/a.go", 3, 1),
			act(activity.Edit, "/repo", "/opt/outside.txt", 1, 0),
			act(activity.Command, "/repo", "go   test\n ./...", 0, 0),
			act(activity.Command, "/repo", "go test ./...", 0, 0),
			act(activity.Command, "/repo", "x"+strings.Repeat("y", 200), 0, 0),
			act(activity.Read, "/repo", "/repo/a.go", 0, 0),
			act(activity.Read, "/repo", "/repo/a.go", 0, 0),
			act(activity.Search, "/repo", "foo", 0, 0),
			act(activity.Web, "/repo", "https://example.com", 0, 0),
			act(activity.Other, "/repo", "TodoWrite", 0, 0),
			act(activity.Edit, "/other", "/other/z.go", 9, 9), // another repository
		}}},
	})
	if len(r.Sessions) != 1 {
		t.Fatalf("sessions = %+v", r.Sessions)
	}
	s := r.Sessions[0]
	wantFiles := []FileChange{{"sub/b.go", 40, 0}, {"a.go", 6, 2}} // /opt/outside.txt is outside the repository
	if !reflect.DeepEqual(s.Files, wantFiles) {
		t.Errorf("files = %+v, want %+v", s.Files, wantFiles)
	}
	if len(s.Commands) != 2 || s.Commands[0] != "go test ./..." || len([]rune(s.Commands[1])) != maxCommand {
		t.Errorf("commands = %q", s.Commands)
	}
	if s.Reads != 1 || s.Searches != 1 || s.Web != 1 || s.Other != 1 || r.Commands != 3 || r.FilesEdited != 2 {
		t.Errorf("counts = %+v, commands %d, files %d", s, r.Commands, r.FilesEdited)
	}
	if s.Turns != 0 || r.Total.Turns != 0 {
		t.Errorf("turns = %d", s.Turns)
	}
}

func TestRepoPath(t *testing.T) {
	for _, c := range []struct {
		p, cwd, want string
		ok           bool
	}{
		{"/repo/internal/a.go", "/repo", "internal/a.go", true},
		{"a.go", "/repo/cmd", "cmd/a.go", true},
		{"/repo/.claude/worktrees/x/a.go", "/repo/.claude/worktrees/x", ".claude/worktrees/x/a.go", true},
		{"/wt/a.go", "/wt", "a.go", true},
		{"/repository/a.go", "/repo", "", false},
		{"/home/u/.claude/notes.md", "/repo", "", false},
		{"/tmp/x", "/repo", "", false},
	} {
		got, ok := repoPath(c.p, c.cwd, "/repo")
		if got != c.want || ok != c.ok {
			t.Errorf("repoPath(%q, %q) = %q, %v; want %q, %v", c.p, c.cwd, got, ok, c.want, c.ok)
		}
	}
}

func golden() Report {
	day := time.Date(2026, 12, 6, 9, 12, 0, 0, time.UTC)
	var files []FileChange
	for i := range 17 {
		files = append(files, FileChange{Path: "pkg/file" + string(rune('a'+i)) + ".go", Added: 20 - i, Removed: i % 3})
	}
	var cmds []string
	for i := range 11 {
		cmds = append(cmds, "go test ./pkg/"+string(rune('a'+i)))
	}
	cmds[1] = "git log --format=`%h` @someone #12"
	opus := Totals{Turns: 120, USD: 8.1, Usage: activity.Usage{Input: 12_400, Output: 310_000, CacheRead: 3_200_000, CacheWrite5m: 150_000, CacheWrite1h: 50_000}}
	gpt := Totals{Turns: 30, USD: 0.004, Usage: activity.Usage{Input: 900, Output: 4_000, CacheRead: 120_000}}
	odd := Totals{Turns: 2, Usage: activity.Usage{Input: 10, Output: 5}}
	total := Totals{Turns: 152, USD: 8.104, Usage: opus.Usage.Add(gpt.Usage).Add(odd.Usage)}
	return Report{
		Total: total,
		Harnesses: []HarnessTotal{
			{Harness: activity.ClaudeCode, Sessions: 2, Totals: Totals{Turns: 122, USD: 8.1}},
			{Harness: activity.Codex, Sessions: 1, Totals: gpt},
		},
		Models: []ModelTotal{
			{Model: "claude-opus-4-5", Totals: opus},
			{Model: "gpt-5.1-codex", Totals: gpt},
			{Model: "mystery-1", Totals: odd},
		},
		Unknown: []string{"mystery-1"},
		Sessions: []SessionReport{
			{Harness: activity.ClaudeCode, ID: "a1b2c3d4", First: day, Last: day.Add(148 * time.Minute), Turns: 100, USD: 7.5,
				Files: files, Commands: cmds, Reads: 23, Searches: 9, Web: 2},
			{Harness: activity.Codex, ID: "019ae3f2", First: day.Add(3 * time.Hour), Last: day.Add(3*time.Hour + 20*time.Minute), Turns: 30, USD: 0.004,
				Files: []FileChange{{Path: "README.md", Added: 1, Removed: 1}}, Reads: 1, Other: 1},
			{Harness: activity.ClaudeCode, ID: "ffff0000", First: day.Add(14 * time.Hour), Last: day.Add(16 * time.Hour), Turns: 22, USD: 0.6},
		},
		FilesEdited: 18,
		Commands:    42,
		PricesAsOf:  "2026-12-01",
		Now:         day.Add(17 * time.Hour),
	}
}

func TestRender(t *testing.T) {
	got := Render(golden())
	const path = "testdata/render.golden"
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("Render differs from %s (go test -update to accept):\n%s", path, got)
	}
}

func TestFingerprintIgnoresTime(t *testing.T) {
	a, b := golden(), golden()
	b.Now = b.Now.Add(time.Hour)
	if Fingerprint(a) != Fingerprint(b) {
		t.Error("Fingerprint changed with the update time")
	}
	b.Total.USD += 1
	if Fingerprint(a) == Fingerprint(b) {
		t.Error("Fingerprint ignored a cost change")
	}
}

func TestRenderTrims(t *testing.T) {
	r := golden()
	for range 80 {
		r.Sessions = append(r.Sessions, r.Sessions[0])
	}
	got := Render(r)
	if len(got) > maxBody || !strings.Contains(got, "and 12 more files") || !strings.Contains(got, Marker) {
		t.Errorf("trimmed body is %d bytes", len(got))
	}
}
