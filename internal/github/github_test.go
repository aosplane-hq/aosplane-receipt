package github

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

type call struct {
	dir, args string
	stdin     []byte
}

// fake answers gh calls from a table keyed by the joined args.
func fake(t *testing.T, replies map[string]string) *[]call {
	t.Helper()
	var calls []call
	old := run
	t.Cleanup(func() { run = old })
	run = func(dir string, stdin []byte, args ...string) ([]byte, error) {
		key := strings.Join(args, " ")
		calls = append(calls, call{dir, key, stdin})
		out, ok := replies[key]
		if !ok {
			t.Fatalf("unexpected gh %s", key)
		}
		if strings.HasPrefix(out, "ERR ") {
			return nil, errors.New(strings.TrimPrefix(out, "ERR "))
		}
		return []byte(out), nil
	}
	return &calls
}

const list1 = "pr list --head %s --state all --limit 100 --json number,url,headRefName,headRepository,headRepositoryOwner,baseRefName,state,createdAt"

// item is one gh pr list entry.
func item(number int, head, owner, name, state string) string {
	return fmt.Sprintf(`{"baseRefName":"develop","createdAt":"2026-12-06T11:01:52Z","headRefName":%q,`+
		`"headRepository":{"id":"R_1","name":%q,"nameWithOwner":"%s/%s"},"headRepositoryOwner":{"id":"U_1","login":%q},`+
		`"number":%d,"state":%q,"url":"https://github.com/acme/widgets/pull/%d"}`, head, name, owner, name, owner, number, state, number)
}

func TestFindPR(t *testing.T) {
	fake(t, map[string]string{fmt.Sprintf(list1, "feat"): "[" + item(2845, "feat", "acme", "widgets", "OPEN") + "]"})
	pr, err := FindPR("/repo", "feat", "Acme/Widgets") // owner/name match ignores case
	if err != nil {
		t.Fatal(err)
	}
	want := PR{Number: 2845, URL: "https://github.com/acme/widgets/pull/2845", Repo: "acme/widgets",
		HeadRef: "feat", BaseRef: "develop", State: "OPEN", CreatedAt: time.Date(2026, 12, 6, 11, 1, 52, 0, time.UTC)}
	if pr == nil || *pr != want {
		t.Fatalf("FindPR = %+v, want %+v", pr, want)
	}
}

func TestFindPRChecksHead(t *testing.T) {
	for _, c := range []struct {
		name, branch, pushRepo, list string
		want                         int // pull request number, 0 for none
	}{
		{"none", "feat", "acme/widgets", `[]`, 0},
		// A local branch named like a stranger's branch on the upstream.
		{"upstream stranger", "feat", "me/widgets", "[" + item(5, "feat", "acme", "widgets", "OPEN") + "]", 0},
		// Fork workflow: pushed to the fork, pull request on the upstream.
		{"fork", "feat", "me/widgets", "[" + item(5, "feat", "acme", "widgets", "OPEN") + "," + item(6, "feat", "me", "widgets", "OPEN") + "]", 6},
		{"fork renamed", "feat", "me/widgets", "[" + item(6, "feat", "me", "widgets-fork", "OPEN") + "]", 0},
		// gh pr view reads a branch named 1 as pull request #1; a listing
		// holding another branch's pull request must not match either.
		{"digits", "1", "acme/widgets", "[" + item(1, "main-fix", "acme", "widgets", "OPEN") + "]", 0},
		{"digits own", "1", "acme/widgets", "[" + item(9, "1", "acme", "widgets", "OPEN") + "]", 9},
		{"open beats newer merged", "feat", "acme/widgets", "[" + item(8, "feat", "acme", "widgets", "MERGED") + "," + item(7, "feat", "acme", "widgets", "OPEN") + "]", 7},
		{"newest closed", "feat", "acme/widgets", "[" + item(8, "feat", "acme", "widgets", "MERGED") + "," + item(7, "feat", "acme", "widgets", "CLOSED") + "]", 8},
		{"deleted fork", "feat", "me/widgets", `[{"headRefName":"feat","headRepository":null,"headRepositoryOwner":{"login":"me"},"number":3,"state":"OPEN","url":"https://github.com/acme/widgets/pull/3"}]`, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			fake(t, map[string]string{fmt.Sprintf(list1, c.branch): c.list})
			pr, err := FindPR("/repo", c.branch, c.pushRepo)
			got := 0
			if pr != nil {
				got = pr.Number
			}
			if err != nil || got != c.want {
				t.Errorf("FindPR = #%d, %v; want #%d", got, err, c.want)
			}
		})
	}
}

func TestFindPRNoPushRepo(t *testing.T) {
	fake(t, nil) // gh must not be called
	if pr, err := FindPR("/repo", "feat", ""); pr != nil || err != nil {
		t.Fatalf("FindPR = %v, %v; want nil, nil", pr, err)
	}
}

var pr = &PR{Number: 7, URL: "https://github.com/acme/widgets/pull/7", Repo: "acme/widgets"}

const (
	user = "api --hostname github.com user --jq .login"
	list = "api --hostname github.com --paginate repos/acme/widgets/issues/7/comments?per_page=100"
)

func TestUpsertCommentEditsOwn(t *testing.T) {
	calls := fake(t, map[string]string{
		user: "me\n",
		// Two pages the way older gh prints them. Someone else's receipt, and
		// my own comment quoting the marker, come before my receipt.
		list: `[{"id":1,"body":"<!-- m --> quoted","user":{"login":"other"}},{"id":2,"body":"hi","user":{"login":"me"}}]` + "\n" +
			`[{"id":3,"body":"x <!-- m --> y","user":{"login":"me"}},{"id":4,"body":"\n<!-- m -->\n### r","user":{"login":"me"}}]`,
		"api --hostname github.com --method PATCH repos/acme/widgets/issues/comments/4 --input -": `{"id":4,"html_url":"https://github.com/acme/widgets/pull/7#issuecomment-4"}`,
	})
	got, err := UpsertComment("/repo", pr, "<!-- m -->", "new body")
	if err != nil {
		t.Fatal(err)
	}
	if got != "https://github.com/acme/widgets/pull/7#issuecomment-4" {
		t.Errorf("url = %q", got)
	}
	last := (*calls)[len(*calls)-1]
	var payload map[string]string
	if err := json.Unmarshal(last.stdin, &payload); err != nil || payload["body"] != "new body" || last.dir != "/repo" {
		t.Errorf("PATCH stdin = %s (%v), dir %q", last.stdin, err, last.dir)
	}
}

func TestUpsertCommentAdds(t *testing.T) {
	fake(t, map[string]string{
		user: "me",
		list: `[{"id":1,"body":"<!-- m -->","user":{"login":"other"}},{"id":2,"body":"> <!-- m -->","user":{"login":"me"}}]`,
		"api --hostname github.com --method POST repos/acme/widgets/issues/7/comments --input -": `{"id":9,"html_url":"https://github.com/acme/widgets/pull/7#issuecomment-9"}`,
	})
	got, err := UpsertComment("/repo", pr, "<!-- m -->", "body")
	if err != nil || got != "https://github.com/acme/widgets/pull/7#issuecomment-9" {
		t.Fatalf("UpsertComment = %q, %v", got, err)
	}
}
