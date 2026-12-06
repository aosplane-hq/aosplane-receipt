// Package github finds a branch's pull request and keeps one comment on it,
// through the gh CLI so the user's existing gh login is the only credential.
package github

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// PR is the pull request a branch is open in.
type PR struct {
	Number    int
	URL       string
	Repo      string // owner/name
	HeadRef   string
	BaseRef   string
	State     string // OPEN, CLOSED or MERGED
	CreatedAt time.Time
}

// run executes gh in dir with stdin and returns its stdout. Tests replace it.
var run = func(dir string, stdin []byte, args ...string) ([]byte, error) {
	cmd := exec.Command("gh", args...)
	cmd.Dir = dir
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("gh %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// FindPR returns the pull request whose head is branch in headRepo
// (owner/name, the repository the branch pushes to), or nil when there is
// none. The pull request lives in gh's base repository; in a fork workflow
// that is the upstream and headRepo is the fork.
//
// It lists by head branch name rather than `gh pr view <branch>`: gh reads a
// branch named 123 as pull request #123, and finds no pull request from a
// fork unless given owner:branch. The listing can still hold strangers' pull
// requests from same-named branches, so each one is checked.
func FindPR(dir, branch, headRepo string) (*PR, error) {
	if branch == "" || headRepo == "" {
		return nil, nil
	}
	out, err := run(dir, nil, "pr", "list", "--head", branch, "--state", "all", "--limit", "100",
		"--json", "number,url,headRefName,headRepository,headRepositoryOwner,baseRefName,state,createdAt")
	if err != nil {
		return nil, err
	}
	var list []struct {
		Number         int
		URL            string
		HeadRefName    string
		HeadRepository *struct {
			Name string
		}
		HeadRepositoryOwner *struct {
			Login string
		}
		BaseRefName string
		State       string
		CreatedAt   time.Time
	}
	if err := json.Unmarshal(out, &list); err != nil {
		return nil, fmt.Errorf("gh pr list: %w", err)
	}
	// gh lists newest first. Take the newest open match, else the newest.
	best := -1
	for i, v := range list {
		// A deleted fork leaves no head repository.
		if v.HeadRefName != branch || v.HeadRepository == nil || v.HeadRepositoryOwner == nil ||
			!strings.EqualFold(v.HeadRepositoryOwner.Login+"/"+v.HeadRepository.Name, headRepo) {
			continue
		}
		if best < 0 || (v.State == "OPEN" && list[best].State != "OPEN") {
			best = i
		}
	}
	if best < 0 {
		return nil, nil
	}
	v := list[best]
	var parts []string
	if u, err := url.Parse(v.URL); err == nil {
		parts = strings.Split(strings.Trim(u.Path, "/"), "/")
	}
	if len(parts) < 4 || parts[2] != "pull" {
		return nil, fmt.Errorf("gh pr list: unexpected pull request url %q", v.URL)
	}
	return &PR{
		Number:    v.Number,
		URL:       v.URL,
		Repo:      parts[0] + "/" + parts[1],
		HeadRef:   v.HeadRefName,
		BaseRef:   v.BaseRefName,
		State:     v.State,
		CreatedAt: v.CreatedAt,
	}, nil
}

type comment struct {
	ID      int64  `json:"id"`
	Body    string `json:"body"`
	HTMLURL string `json:"html_url"`
	User    struct {
		Login string `json:"login"`
	} `json:"user"`
}

// UpsertComment edits the caller's own comment on pr that starts with marker, or
// adds one, and returns the comment's URL.
func UpsertComment(dir string, pr *PR, marker, body string) (string, error) {
	u, err := url.Parse(pr.URL)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("pull request url %q has no host", pr.URL)
	}
	api := func(stdin []byte, args ...string) ([]byte, error) {
		return run(dir, stdin, append([]string{"api", "--hostname", u.Host}, args...)...)
	}

	out, err := api(nil, "user", "--jq", ".login")
	if err != nil {
		return "", err
	}
	login := strings.TrimSpace(string(out))

	out, err = api(nil, "--paginate", fmt.Sprintf("repos/%s/issues/%d/comments?per_page=100", pr.Repo, pr.Number))
	if err != nil {
		return "", err
	}
	// Older gh prints one JSON array per page; newer gh merges them.
	var id int64
	dec := json.NewDecoder(bytes.NewReader(out))
	for id == 0 {
		var page []comment
		if err := dec.Decode(&page); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return "", fmt.Errorf("list comments: %w", err)
		}
		for _, c := range page {
			// A prefix, not anywhere: a comment that quotes the marker is
			// someone's words, not the receipt.
			if c.User.Login == login && strings.HasPrefix(strings.TrimSpace(c.Body), marker) {
				id = c.ID
				break
			}
		}
	}

	payload, err := json.Marshal(map[string]string{"body": body})
	if err != nil {
		return "", err
	}
	if id != 0 {
		out, err = api(payload, "--method", "PATCH", "repos/"+pr.Repo+"/issues/comments/"+strconv.FormatInt(id, 10), "--input", "-")
	} else {
		out, err = api(payload, "--method", "POST", fmt.Sprintf("repos/%s/issues/%d/comments", pr.Repo, pr.Number), "--input", "-")
	}
	if err != nil {
		return "", err
	}
	var c comment
	if err := json.Unmarshal(out, &c); err != nil {
		return "", fmt.Errorf("comment response: %w", err)
	}
	return c.HTMLURL, nil
}
