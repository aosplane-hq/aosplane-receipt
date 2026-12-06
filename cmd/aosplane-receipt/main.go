// Command aosplane-receipt keeps one comment on the current branch's pull
// request with the estimated API cost of the coding agents that worked on it,
// read from their local logs.
package main

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/aosplane-hq/aosplane-receipt/internal/activity"
	"github.com/aosplane-hq/aosplane-receipt/internal/claudelog"
	"github.com/aosplane-hq/aosplane-receipt/internal/codexlog"
	"github.com/aosplane-hq/aosplane-receipt/internal/github"
	"github.com/aosplane-hq/aosplane-receipt/internal/gitinfo"
	"github.com/aosplane-hq/aosplane-receipt/internal/hook"
	"github.com/aosplane-hq/aosplane-receipt/internal/receipt"
)

var version = "dev"

const usage = `usage:
  aosplane-receipt post [--cwd DIR] [--quiet] [--dry-run]
  aosplane-receipt preview [--cwd DIR] [--branch NAME] [--since DURATION]
  aosplane-receipt hook <claude|codex>
  aosplane-receipt version
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	args := os.Args[2:]
	switch os.Args[1] {
	case "post":
		os.Exit(post(args))
	case "preview":
		if err := preview(args); err != nil {
			fmt.Fprintln(os.Stderr, "aosplane-receipt:", err)
			os.Exit(1)
		}
	case "hook":
		// A hook must never fail the agent's turn.
		if len(args) != 1 {
			fmt.Fprint(os.Stderr, usage)
			return
		}
		self, err := os.Executable()
		if err != nil {
			self = os.Args[0]
		}
		if err := hook.Run(args[0], os.Stdin, self); err != nil {
			fmt.Fprintln(os.Stderr, "aosplane-receipt hook:", err)
		}
	case "version":
		fmt.Println(version)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
}

// post updates the receipt comment and returns the exit code. With --quiet
// every failure is one line on stderr and exit 0, since hooks run it.
func post(args []string) int {
	fs := flag.NewFlagSet("post", flag.ContinueOnError)
	cwd := fs.String("cwd", ".", "folder inside the repository")
	quiet := fs.Bool("quiet", false, "print nothing unless something fails; never exit non-zero")
	dryRun := fs.Bool("dry-run", false, "print the comment instead of posting it")
	settle := fs.String("settle", "", "hook token: wait, and post only if no later turn started a post")
	quietArg := false
	for _, a := range args {
		quietArg = quietArg || strings.HasPrefix(a, "--quiet") || strings.HasPrefix(a, "-quiet")
	}
	if quietArg {
		fs.SetOutput(io.Discard)
	}
	if err := fs.Parse(args); err != nil {
		if quietArg {
			fmt.Fprintln(os.Stderr, "aosplane-receipt post:", err)
			return 0
		}
		return 2
	}
	say := func(format string, a ...any) {
		if !*quiet {
			fmt.Printf(format+"\n", a...)
		}
	}
	err := func() error {
		switch strings.ToLower(os.Getenv("AOSPLANE_RECEIPT")) {
		case "off", "0", "false":
			return nil
		}
		if *settle != "" {
			time.Sleep(hook.Settle)
			if !hook.Latest(*cwd, *settle) {
				return nil // a later turn's post covers this one
			}
		}
		repo, err := gitinfo.Open(*cwd)
		if err != nil {
			return err
		}
		if repo.Branch == "HEAD" {
			say("Detached HEAD: no branch to post a receipt for.")
			return nil
		}
		push, err := repo.PushRemote(repo.Branch)
		if err != nil {
			// Without the head repository a same-named branch could be anyone's.
			say("No GitHub push remote for branch %s: %v", repo.Branch, err)
			return nil
		}
		pr, err := github.FindPR(repo.Root, repo.Branch, push.Repo)
		if err != nil {
			return err
		}
		if pr == nil {
			say("No pull request for branch %s.", repo.Branch)
			return nil
		}
		if repo.Branch == pr.BaseRef {
			return nil
		}
		if pr.State != "OPEN" {
			// A merged or closed pull request keeps the receipt it had.
			say("Pull request #%d is %s: receipt left as it was.", pr.Number, strings.ToLower(pr.State))
			return nil
		}
		start, _ := repo.BranchStart(pr.BaseRef) // unknown: the pull request's creation alone
		r, err := build(repo, repo.Branch, prWindow(start, pr.CreatedAt))
		if err != nil {
			return err
		}
		if r.Total.Turns == 0 {
			say("No agent activity found for branch %s.", repo.Branch)
			return nil
		}
		body := receipt.Render(r)
		if *dryRun {
			fmt.Print(body)
			return nil
		}
		// Two posts at once could both find no comment and both add one.
		unlock, ok := lockPR(cachePath(pr, ".lock"), lockWait, lockStale)
		if !ok {
			say("Another post is updating the receipt on %s.", pr.URL)
			return nil
		}
		defer unlock()
		fp := receipt.Fingerprint(r)
		fpPath := cachePath(pr, ".fp")
		if old, err := os.ReadFile(fpPath); err == nil && string(old) == fp {
			say("Receipt on %s is up to date.", pr.URL)
			return nil
		}
		url, err := github.UpsertComment(repo.Root, pr, receipt.Marker, body)
		if err != nil {
			return err
		}
		if fpPath != "" {
			// A lost fingerprint only costs one redundant update next time.
			_ = os.MkdirAll(filepath.Dir(fpPath), 0o700)
			_ = os.WriteFile(fpPath, []byte(fp), 0o600)
		}
		say("%s", url)
		return nil
	}()
	if err != nil {
		fmt.Fprintln(os.Stderr, "aosplane-receipt post:", err)
		if *quiet {
			return 0
		}
		return 1
	}
	return 0
}

// cachePath is the file with extension ext kept for pr, or "" when there is
// no cache folder.
func cachePath(pr *github.PR, ext string) string {
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	sum := sha256.Sum256([]byte(pr.Repo + "#" + strconv.Itoa(pr.Number)))
	return filepath.Join(dir, "aosplane-receipt", hex.EncodeToString(sum[:])+ext)
}

const (
	lockWait  = 30 * time.Second
	lockStale = 2 * time.Minute
)

// lockPR takes the lock file at path, waiting up to wait while another post
// holds it, and reports false when the wait runs out. A lock older than
// stale was left by a post that died, and is taken over. An empty path, or a
// folder where no lock can be made, locks nothing.
func lockPR(path string, wait, stale time.Duration) (unlock func(), ok bool) {
	none := func() {}
	if path == "" || os.MkdirAll(filepath.Dir(path), 0o700) != nil {
		return none, true
	}
	deadline := time.Now().Add(wait)
	for {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			f.Close()
			return func() { os.Remove(path) }, true
		}
		if !errors.Is(err, fs.ErrExist) {
			return none, true
		}
		// ponytail: two posts that find the same stale lock at the same
		// moment can both take it over. A stale lock needs a crash first.
		if fi, err := os.Stat(path); err == nil && time.Since(fi.ModTime()) > stale && os.Remove(path) == nil {
			continue
		}
		if !time.Now().Before(deadline) {
			return nil, false
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// window is how far back the readers and the receipt look.
type window struct {
	// claude only bounds the scan: Claude Code records the branch on every
	// line, so a line matches the branch exactly whenever it was written. A
	// subagent file last written hours before the first commit still counts.
	claude time.Time
	codex  time.Time
	// receipt is when records that carry no branch start to count.
	receipt time.Time
}

// prWindow starts at the earlier of the branch's start and the pull
// request's creation.
func prWindow(branchStart, prCreated time.Time) window {
	start := prCreated
	if !branchStart.IsZero() && branchStart.Before(start) {
		start = branchStart
	}
	return window{
		claude:  start.Add(-7 * 24 * time.Hour),
		codex:   start.Add(-time.Hour),
		receipt: start.Add(-time.Hour),
	}
}

func preview(args []string) error {
	fs := flag.NewFlagSet("preview", flag.ContinueOnError)
	cwd := fs.String("cwd", ".", "folder inside the repository")
	branch := fs.String("branch", "", "branch to report on (default: the checked-out branch)")
	back := fs.Duration("since", 720*time.Hour, "how far back to read logs")
	if err := fs.Parse(args); err != nil {
		return err
	}
	repo, err := gitinfo.Open(*cwd)
	if err != nil {
		return err
	}
	b := cmp.Or(*branch, repo.Branch)
	since := time.Now().Add(-*back)
	r, err := build(repo, b, window{since, since, since})
	if err != nil {
		return err
	}
	if r.Total.Turns == 0 {
		return fmt.Errorf("no agent activity found for branch %s in the last %s", b, *back)
	}
	fmt.Print(receipt.Render(r))
	return nil
}

// build reads both agents' logs and builds the receipt for branch.
func build(repo *gitinfo.Repo, branch string, w window) (receipt.Report, error) {
	claudeHome, codexHome := os.Getenv("CLAUDE_CONFIG_DIR"), os.Getenv("CODEX_HOME")
	if home, err := os.UserHomeDir(); err == nil {
		claudeHome = cmp.Or(claudeHome, filepath.Join(home, ".claude"))
		codexHome = cmp.Or(codexHome, filepath.Join(home, ".codex"))
	}
	if claudeHome == "" || codexHome == "" {
		return receipt.Report{}, errors.New("cannot find the home folder; set CLAUDE_CONFIG_DIR and CODEX_HOME")
	}
	sessions, err := claudelog.Read(filepath.Join(claudeHome, "projects"), activity.Filter{Since: w.claude, BranchHint: branch})
	if err != nil {
		return receipt.Report{}, err
	}
	// codexlog returns a session split across both roots twice; merge by id.
	codex := map[string]int{}
	for _, dir := range []string{"sessions", "archived_sessions"} {
		got, err := codexlog.Read(filepath.Join(codexHome, dir), activity.Filter{Since: w.codex})
		if err != nil {
			return receipt.Report{}, err
		}
		for _, s := range got {
			if i, ok := codex[s.ID]; ok {
				sessions[i].Turns = append(sessions[i].Turns, s.Turns...)
				sessions[i].Actions = append(sessions[i].Actions, s.Actions...)
				continue
			}
			codex[s.ID] = len(sessions)
			sessions = append(sessions, s)
		}
	}
	return receipt.Build(receipt.Input{
		Sessions: sessions,
		Contains: repo.Contains,
		Branch:   branch,
		Since:    w.receipt,
		RepoRoot: repo.Root,
		Now:      time.Now(),
	}), nil
}
