package gitinfo

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func run(t *testing.T, dir string, env []string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), env...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestRepo(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	other := filepath.Join(tmp, "other")
	cfg := []string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}
	commit := func(dir, msg, date string) {
		run(t, dir, []string{"GIT_COMMITTER_DATE=" + date, "GIT_AUTHOR_DATE=" + date},
			append(cfg, "commit", "--allow-empty", "-q", "-m", msg)...)
	}

	run(t, tmp, nil, "init", "-q", "-b", "main", repo)
	run(t, tmp, nil, "init", "-q", "-b", "main", other)
	commit(repo, "base", "2026-12-01T00:00:00Z")
	commit(other, "base", "2026-12-01T00:00:00Z")
	// The reflog entry for the new branch takes the committer date.
	run(t, repo, []string{"GIT_COMMITTER_DATE=2026-12-02T09:00:00Z"}, "switch", "-q", "-c", "feature")
	// "one" was rebased: authored on the 3rd, committed again on the 5th.
	run(t, repo, []string{"GIT_AUTHOR_DATE=2026-12-03T10:00:00Z", "GIT_COMMITTER_DATE=2026-12-05T00:00:00Z"},
		append(cfg, "commit", "--allow-empty", "-q", "-m", "one")...)
	commit(repo, "two", "2026-12-04T10:00:00Z")
	wt := filepath.Join(repo, ".claude", "worktrees", "wt")
	run(t, repo, nil, "worktree", "add", "-q", "-b", "wt-branch", wt)
	sub := filepath.Join(repo, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	r, err := Open(wt)
	if err != nil {
		t.Fatal(err)
	}
	if r.Branch != "wt-branch" || filepath.Base(r.Root) != "wt" || filepath.Base(r.CommonDir) != ".git" {
		t.Fatalf("Open = %+v", r)
	}

	for cwd, want := range map[string]bool{
		repo: true,
		sub:  true,
		wt:   true,
		filepath.Join(repo, ".claude", "worktrees", "gone"): true, // removed worktree
		filepath.Join(tmp, "elsewhere", "gone"):             false,
		other:                                               false,
		tmp:                                                 false,
		"":                                                  false,
	} {
		if got := r.Contains(cwd); got != want {
			t.Errorf("Contains(%q) = %v, want %v", cwd, got, want)
		}
	}

	start := func(dir, base string) (time.Time, error) {
		t.Helper()
		r, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		return r.BranchStart(base)
	}
	day := func(d, h int) time.Time { return time.Date(2026, 12, d, h, 0, 0, 0, time.UTC) }

	// Created on the 2nd, first commit authored on the 3rd: the creation wins.
	if got, err := start(repo, "main"); err != nil || !got.Equal(day(2, 9)) {
		t.Errorf("BranchStart = %v, %v; want %v", got, err, day(2, 9))
	}
	// A rebase moves committer time, not author time.
	run(t, repo, []string{"GIT_COMMITTER_DATE=2026-12-05T10:00:00Z"}, append(cfg, "commit", "--amend", "-q", "--allow-empty", "-m", "two'")...)
	// Created on the 10th from the same commits: the oldest author time wins.
	run(t, repo, []string{"GIT_COMMITTER_DATE=2026-12-10T00:00:00Z"}, "switch", "-q", "-c", "late")
	if got, err := start(repo, "main"); err != nil || !got.Equal(day(3, 10)) {
		t.Errorf("BranchStart after a later checkout = %v, %v; want %v", got, err, day(3, 10))
	}
	// No reflog (expired or never written): author time alone.
	run(t, repo, nil, "reflog", "expire", "--expire=all", "refs/heads/late")
	if got, err := start(repo, "main"); err != nil || !got.Equal(day(3, 10)) {
		t.Errorf("BranchStart with no reflog = %v, %v; want %v", got, err, day(3, 10))
	}
	if _, err := start(repo, "no-such-base"); err == nil {
		t.Error("BranchStart with a missing base: want an error")
	}
	// On the base itself, with no reflog: nothing is known.
	run(t, repo, nil, "switch", "-q", "main")
	run(t, repo, nil, "reflog", "expire", "--expire=all", "refs/heads/main")
	if got, err := start(repo, "main"); err != nil || !got.IsZero() {
		t.Errorf("BranchStart on base = %v, %v; want zero", got, err)
	}
}

func TestPushRemote(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	run(t, dir, nil, "init", "-q", "-b", "feat")
	run(t, dir, nil, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-q", "-m", "x")
	r, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	push := func() string {
		t.Helper()
		got, err := r.PushRemote("feat")
		if err != nil {
			return "error"
		}
		return got.Name + " " + got.Host + " " + got.Repo
	}
	set := func(kv ...string) {
		t.Helper()
		run(t, dir, nil, append([]string{"config"}, kv...)...)
	}

	if got := push(); got != "error" {
		t.Errorf("no remotes: %q", got)
	}
	run(t, dir, nil, "remote", "add", "origin", "git@github.com:Acme/widgets.git")
	run(t, dir, nil, "remote", "add", "upstream", "https://github.com/Big/widgets.git")
	run(t, dir, nil, "remote", "add", "fork", "https://github.com/me/widgets")
	for _, c := range []struct {
		kv   []string
		want string
	}{
		{nil, "origin github.com Acme/widgets"}, // nothing configured
		{[]string{"branch.feat.remote", "upstream"}, "upstream github.com Big/widgets"},
		{[]string{"remote.pushDefault", "fork"}, "fork github.com me/widgets"},
		{[]string{"branch.feat.pushRemote", "origin"}, "origin github.com Acme/widgets"},
		{[]string{"remote.origin.pushurl", "ssh://git@ghe.example.com:2222/Team/widgets.git"}, "origin ghe.example.com Team/widgets"},
		// gh pr checkout stores the fork's URL in place of a remote name.
		{[]string{"branch.feat.pushRemote", "https://github.com/someone/widgets.git"}, "https://github.com/someone/widgets.git github.com someone/widgets"},
		{[]string{"branch.feat.pushRemote", "."}, "error"},
	} {
		if c.kv != nil {
			set(c.kv...)
		}
		if got := push(); got != c.want {
			t.Errorf("after %v: PushRemote = %q, want %q", c.kv, got, c.want)
		}
	}
}

func TestParseRemoteURL(t *testing.T) {
	for raw, want := range map[string]string{
		"git@github.com:Acme/widgets.git":           "github.com Acme/widgets",
		"git@github.com:Acme/widgets":               "github.com Acme/widgets",
		"github-work:Acme/widgets.git":              "github-work Acme/widgets",
		"https://github.com/Acme/widgets.git":       "github.com Acme/widgets",
		"https://github.com/Acme/widgets/":          "github.com Acme/widgets",
		"https://user:tok@github.com/Acme/widgets":  "github.com Acme/widgets",
		"ssh://git@github.com/Acme/widgets.git":     "github.com Acme/widgets",
		"ssh://git@github.com:22/Acme/widgets":      "github.com Acme/widgets",
		"git://github.com/Acme/widgets.git":         "github.com Acme/widgets",
		"/srv/git/widgets.git":                      "",
		"file:///srv/git/widgets.git":               "",
		"https://github.com/Acme":                   "",
		"https://gitlab.example.com/group/sub/proj": "",
		"": "",
	} {
		host, repo, ok := ParseRemoteURL(raw)
		got := ""
		if ok {
			got = host + " " + repo
		}
		if got != want {
			t.Errorf("ParseRemoteURL(%q) = %q, want %q", raw, got, want)
		}
	}
}
