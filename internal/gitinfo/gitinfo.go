// Package gitinfo asks git about the repository a receipt is built for.
package gitinfo

import (
	"bytes"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Repo is the checkout a receipt is built from.
type Repo struct {
	Root      string // top level of the working tree
	CommonDir string // absolute; shared by every worktree of the repository
	Branch    string // "HEAD" when detached

	contains map[string]bool
}

// Open describes the repository dir belongs to.
func Open(dir string) (*Repo, error) {
	out, err := git(dir, "rev-parse", "--path-format=absolute",
		"--show-toplevel", "--git-common-dir", "--abbrev-ref", "HEAD")
	if err != nil {
		return nil, err
	}
	lines := strings.Split(out, "\n")
	if len(lines) != 3 {
		return nil, fmt.Errorf("git rev-parse in %s: unexpected output %q", dir, out)
	}
	return &Repo{
		Root:      filepath.Clean(lines[0]),
		CommonDir: filepath.Clean(lines[1]),
		Branch:    lines[2],
	}, nil
}

// Contains reports whether a working folder recorded in an agent log belongs
// to this repository: the main checkout or any of its worktrees. A folder
// that no longer exists, such as a removed worktree, belongs when it sits
// inside the main checkout.
func (r *Repo) Contains(cwd string) bool {
	if cwd == "" {
		return false
	}
	if v, ok := r.contains[cwd]; ok {
		return v
	}
	if r.contains == nil {
		r.contains = map[string]bool{}
	}
	v := r.contains1(cwd)
	r.contains[cwd] = v
	return v
}

func (r *Repo) contains1(cwd string) bool {
	if _, err := os.Stat(cwd); err == nil {
		out, err := git(cwd, "rev-parse", "--path-format=absolute", "--git-common-dir")
		return err == nil && filepath.Clean(out) == r.CommonDir
	}
	if filepath.Base(r.CommonDir) != ".git" {
		return false
	}
	main := filepath.Dir(r.CommonDir)
	p := resolve(cwd)
	return p == main || strings.HasPrefix(p, main+string(filepath.Separator))
}

// resolve follows symlinks in the deepest existing ancestor of p, so a removed
// folder under /var compares equal to git's /private/var on macOS.
func resolve(p string) string {
	p = filepath.Clean(p)
	rest := ""
	for d := p; ; d = filepath.Dir(d) {
		if real, err := filepath.EvalSymlinks(d); err == nil {
			return filepath.Join(real, rest)
		}
		if filepath.Dir(d) == d {
			return p
		}
		rest = filepath.Join(filepath.Base(d), rest)
	}
}

// BranchStart is when work on r.Branch began: the earlier of the
// branch's creation in this checkout (its oldest reflog entry) and the author
// time of its oldest commit not on origin/<base> (or <base> when there is no
// such remote branch). Author time survives an amend or a rebase; committer
// time does not. It is the zero time when neither is known.
func (r *Repo) BranchStart(base string) (time.Time, error) {
	var oldest int64
	keep := func(n int64) {
		if n > 0 && (oldest == 0 || n < oldest) {
			oldest = n
		}
	}
	// %gd with --date=unix is the reflog entry's own time, "b@{1796560330}";
	// %ct would be the time of the commit the entry points at.
	if out, err := git(r.Root, "log", "-g", "--date=unix", "--format=%gd", "refs/heads/"+r.Branch, "--"); err == nil && out != "" {
		last := out[strings.LastIndexByte(out, '\n')+1:]
		if i := strings.LastIndex(last, "@{"); i >= 0 {
			n, _ := strconv.ParseInt(strings.TrimSuffix(last[i+2:], "}"), 10, 64)
			keep(n)
		}
	}

	ref := "origin/" + base
	if _, err := git(r.Root, "rev-parse", "--verify", "--quiet", ref+"^{commit}"); err != nil {
		ref = base
	}
	out, err := git(r.Root, "log", "--format=%at", "refs/heads/"+r.Branch, "^"+ref, "--")
	if err != nil {
		return time.Time{}, err
	}
	for _, f := range strings.Fields(out) {
		n, err := strconv.ParseInt(f, 10, 64)
		if err != nil {
			return time.Time{}, fmt.Errorf("git log: bad author time %q", f)
		}
		keep(n)
	}
	if oldest == 0 {
		return time.Time{}, nil
	}
	return time.Unix(oldest, 0).UTC(), nil
}

// Remote is the GitHub repository a branch pushes to.
type Remote struct {
	Name string // git remote name, or the URL when the config holds one
	Host string // as the URL spells it; an ssh alias is not resolved
	Repo string // owner/name
}

// PushRemote is the repository branch pushes to: the push remote git would
// use (branch.<b>.pushRemote, remote.pushDefault, branch.<b>.remote), or
// origin when none is set. In a fork workflow it is the fork, which is the
// head repository of the branch's pull request.
func (r *Repo) PushRemote(branch string) (Remote, error) {
	name, _ := git(r.Root, "for-each-ref", "--format=%(push:remotename)", "refs/heads/"+branch)
	if name == "" {
		name = "origin"
	}
	if name == "." {
		return Remote{}, fmt.Errorf("branch %s pushes to the local repository", branch)
	}
	u, err := git(r.Root, "remote", "get-url", "--push", name)
	if err != nil {
		u = name // gh pr checkout can store a URL in place of a remote name
	}
	host, repo, ok := ParseRemoteURL(u)
	if !ok && err != nil {
		return Remote{}, fmt.Errorf("no remote named %s", name)
	}
	if !ok {
		// Not the URL itself: it can hold a token.
		return Remote{}, fmt.Errorf("push remote %s is not a GitHub repository URL", name)
	}
	return Remote{Name: name, Host: host, Repo: repo}, nil
}

// ParseRemoteURL splits a git remote URL into its host and owner/name. It
// takes scp-like ssh (git@host:owner/name.git), ssh://, https:// and git://
// URLs, with or without .git and a trailing slash.
func ParseRemoteURL(raw string) (host, repo string, ok bool) {
	raw = strings.TrimSpace(raw)
	var path string
	if u, err := url.Parse(raw); err == nil && u.Scheme != "" && u.Host != "" {
		host, path = u.Hostname(), u.Path
	} else if at, rest, found := strings.Cut(raw, ":"); found && !strings.Contains(at, "/") {
		// scp-like: [user@]host:path
		host, path = at[strings.LastIndexByte(at, '@')+1:], rest
	} else {
		return "", "", false
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	owner, name, found := strings.Cut(path, "/")
	if host == "" || !found || owner == "" || name == "" || strings.Contains(name, "/") {
		return "", "", false
	}
	return host, owner + "/" + name, true
}

func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(out)), nil
}
