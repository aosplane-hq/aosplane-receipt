// Package receipt picks the agent activity that belongs to a pull request,
// prices it, and renders the comment.
package receipt

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/aosplane-hq/aosplane-receipt/internal/activity"
	"github.com/aosplane-hq/aosplane-receipt/internal/pricing"
	"github.com/aosplane-hq/aosplane-receipt/internal/redact"
)

// Marker identifies the receipt comment on a pull request.
const Marker = "<!-- aosplane-receipt:v1 -->"

// Input is everything Build needs.
type Input struct {
	Sessions []activity.Session
	// Contains reports whether a logged working folder is in the repository.
	Contains func(cwd string) bool
	// Branch is the pull request's head branch. Records on another branch are
	// dropped; records without a branch are kept from Since on, and only when
	// their folder is inside RepoRoot.
	Branch string
	Since  time.Time
	// RepoRoot is this worktree's top folder. Edited paths inside it are shown
	// relative to it, and commands show it as ".".
	RepoRoot string
	Now      time.Time
}

// Totals adds up billed responses.
type Totals struct {
	Turns int
	Usage activity.Usage
	USD   float64
}

func (t *Totals) add(u activity.Usage, usd float64) {
	t.Turns++
	t.Usage = t.Usage.Add(u)
	t.USD += usd
}

// HarnessTotal is one agent's share.
type HarnessTotal struct {
	Harness  activity.Harness
	Sessions int
	Totals
}

// ModelTotal is one model's share. Model is the normalized name, with
// " (fast)" for fast-mode responses.
type ModelTotal struct {
	Model string
	Totals
}

// FileChange is the line churn on one edited file.
type FileChange struct {
	Path           string
	Added, Removed int
}

// SessionReport is what one agent conversation did for the pull request.
type SessionReport struct {
	Harness     activity.Harness
	ID          string // first 8 characters of the session id
	First, Last time.Time
	Turns       int
	USD         float64
	Files       []FileChange // most churn first
	Commands    []string     // redacted, distinct, in order
	Reads       int          // distinct files read
	Searches    int
	Web         int
	Other       int
}

// Report is a priced summary of the activity on a pull request.
type Report struct {
	Total       Totals
	Harnesses   []HarnessTotal
	Models      []ModelTotal
	Unknown     []string // model names pricing does not know; priced at $0
	Sessions    []SessionReport
	FilesEdited int // distinct paths across sessions
	Commands    int // commands run across sessions
	PricesAsOf  string
	Now         time.Time
}

// Build selects and prices the activity in in.
func Build(in Input) Report {
	r := Report{PricesAsOf: pricing.AsOf, Now: in.Now}
	keep := func(cwd, branch string, at time.Time) bool {
		if branch != in.Branch && (branch != "" || at.Before(in.Since)) {
			return false
		}
		if branch == "" {
			// Codex often logs no branch. Contains accepts every worktree of
			// the repository, and another worktree is on another branch, so
			// only this one counts.
			if _, ok := under(cwd, in.RepoRoot); !ok {
				return false
			}
		}
		return in.Contains(cwd)
	}
	home, _ := os.UserHomeDir()
	harnesses := map[activity.Harness]*HarnessTotal{}
	models := map[string]*ModelTotal{}
	unknown := map[string]bool{}
	edited := map[string]bool{}

	// Reader order must not change the sums, or Fingerprint would flap.
	sessions := slices.Clone(in.Sessions)
	slices.SortStableFunc(sessions, func(a, b activity.Session) int {
		return cmp.Or(cmp.Compare(a.Harness, b.Harness), cmp.Compare(a.ID, b.ID))
	})
	for _, s := range sessions {
		sr := SessionReport{Harness: s.Harness, ID: s.ID}
		if len(sr.ID) > 8 {
			sr.ID = sr.ID[:8]
		}
		ht := harnesses[s.Harness]
		if ht == nil {
			ht = &HarnessTotal{Harness: s.Harness}
		}
		kept := 0
		seen := func(at time.Time) {
			kept++
			if sr.First.IsZero() || at.Before(sr.First) {
				sr.First = at
			}
			if at.After(sr.Last) {
				sr.Last = at
			}
		}

		for _, t := range s.Turns {
			if t.Usage.Total() == 0 || !keep(t.CWD, t.Branch, t.At) {
				continue
			}
			seen(t.At)
			usd, ok := pricing.Cost(t.Model, t.Usage, t.Fast)
			name := cmp.Or(pricing.Normalize(t.Model), t.Model)
			if !ok {
				unknown[name] = true
			}
			if t.Fast {
				name += " (fast)"
			}
			m := models[name]
			if m == nil {
				m = &ModelTotal{Model: name}
				models[name] = m
			}
			m.add(t.Usage, usd)
			ht.add(t.Usage, usd)
			r.Total.add(t.Usage, usd)
			sr.Turns++
			sr.USD += usd
		}

		files := map[string]*FileChange{}
		reads := map[string]bool{}
		cmds := map[string]bool{}
		for _, a := range s.Actions {
			if !keep(a.CWD, a.Branch, a.At) {
				continue
			}
			seen(a.At)
			switch a.Kind {
			case activity.Edit:
				if a.Target == "" {
					continue
				}
				p, ok := repoPath(a.Target, a.CWD, in.RepoRoot)
				if !ok {
					continue
				}
				p = redact.Scrub(p)
				f := files[p]
				if f == nil {
					f = &FileChange{Path: p}
					files[p] = f
				}
				f.Added += a.Added
				f.Removed += a.Removed
				edited[p] = true
			case activity.Command:
				r.Commands++
				if c := command(a.Target, in.RepoRoot, home); c != "" && !cmds[c] {
					cmds[c] = true
					sr.Commands = append(sr.Commands, c)
				}
			case activity.Read:
				reads[a.Target] = true
			case activity.Search:
				sr.Searches++
			case activity.Web:
				sr.Web++
			default:
				sr.Other++
			}
		}
		if kept == 0 {
			continue
		}
		sr.Reads = len(reads)
		for _, f := range files {
			sr.Files = append(sr.Files, *f)
		}
		slices.SortFunc(sr.Files, func(a, b FileChange) int {
			return cmp.Or(cmp.Compare(b.Added+b.Removed, a.Added+a.Removed), cmp.Compare(a.Path, b.Path))
		})
		r.Sessions = append(r.Sessions, sr)
		ht.Sessions++
		harnesses[s.Harness] = ht
	}

	for _, h := range harnesses {
		r.Harnesses = append(r.Harnesses, *h)
	}
	slices.SortFunc(r.Harnesses, func(a, b HarnessTotal) int {
		return cmp.Or(cmp.Compare(b.Sessions, a.Sessions), cmp.Compare(a.Harness, b.Harness))
	})
	for _, m := range models {
		r.Models = append(r.Models, *m)
	}
	slices.SortFunc(r.Models, func(a, b ModelTotal) int {
		return cmp.Or(cmp.Compare(b.USD, a.USD), cmp.Compare(b.Usage.Total(), a.Usage.Total()), cmp.Compare(a.Model, b.Model))
	})
	for m := range unknown {
		r.Unknown = append(r.Unknown, m)
	}
	slices.Sort(r.Unknown)
	slices.SortFunc(r.Sessions, func(a, b SessionReport) int {
		return cmp.Or(a.First.Compare(b.First), cmp.Compare(a.Harness, b.Harness), cmp.Compare(a.ID, b.ID))
	})
	r.FilesEdited = len(edited)
	return r
}

// repoPath shows p relative to the repository root, or to the session's
// folder (a worktree of the same repository) when it is not under the root.
// ok is false for a file outside both: an agent editing another repository
// from this session must not show up on this pull request.
func repoPath(p, cwd, root string) (string, bool) {
	if !filepath.IsAbs(p) && cwd != "" {
		p = filepath.Join(cwd, p)
	}
	p = filepath.Clean(p)
	for _, base := range []string{root, cwd} {
		if rel, ok := under(p, base); ok {
			return rel, true
		}
	}
	return "", false
}

// under returns p relative to dir when p is dir or inside it.
func under(p, dir string) (string, bool) {
	if dir == "" {
		return "", false
	}
	rel, err := filepath.Rel(dir, p)
	if err != nil || !filepath.IsLocal(rel) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

const maxCommand = 100

// command shows s on one line of at most maxCommand characters, with secrets
// masked and the repository root shown as "." and the home folder as "~", so
// a public comment shows neither the user name nor the folder layout.
func command(s, root, home string) string {
	s = shorten(shorten(s, root, "."), home, "~")
	c := strings.Join(strings.Fields(redact.Scrub(s)), " ")
	if utf8.RuneCountInString(c) > maxCommand {
		c = string([]rune(c)[:maxCommand-1]) + "…"
	}
	return c
}

// shorten replaces dir with to where dir is a whole absolute path in s, not
// the tail of a relative path (src/app for /app) or the head of a longer name
// (/application).
func shorten(s, dir, to string) string {
	// Skip "" (Clean makes it ".") and "/": either would rewrite everything.
	if dir = filepath.Clean(dir); filepath.Dir(dir) == dir {
		return s
	}
	var b strings.Builder
	last := 0
	for i := 0; ; {
		j := strings.Index(s[i:], dir)
		if j < 0 {
			break
		}
		j += i
		end := j + len(dir)
		i = j + 1
		if (j == 0 || !inName(s[j-1]) && s[j-1] != '/') && (end == len(s) || !inName(s[end])) {
			b.WriteString(s[last:j] + to)
			last, i = end, end
		}
	}
	return b.String() + s[last:]
}

// inName reports whether c can be part of a file name.
func inName(c byte) bool {
	return c >= 0x80 || strings.IndexByte("_.-~", c) >= 0 ||
		'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9'
}

// Fingerprint identifies the rendered receipt without its timestamp, so an
// unchanged receipt is not posted again.
func Fingerprint(r Report) string {
	sum := sha256.Sum256([]byte(render(r, false)))
	return hex.EncodeToString(sum[:])
}

// Render formats the receipt as a GitHub comment.
func Render(r Report) string { return render(r, true) }

// maxBody keeps the comment under GitHub's 65,536-character limit.
const maxBody = 60000

// levels trim the details, files and commands per session, until the body fits.
var levels = []struct{ files, commands int }{{15, 10}, {5, 3}, {0, 0}, {-1, -1}}

func render(r Report, stamp bool) string {
	for i, lv := range levels {
		// Pick the level on the stamped body so both variants trim alike.
		full := body(r, lv.files, lv.commands, true)
		if len(full) <= maxBody || i == len(levels)-1 {
			if stamp {
				return full
			}
			return body(r, lv.files, lv.commands, false)
		}
	}
	panic("unreachable")
}

var harnessName = map[activity.Harness]string{activity.ClaudeCode: "Claude Code", activity.Codex: "Codex"}

func label(h activity.Harness) string { return cmp.Or(harnessName[h], string(h)) }

// body renders the receipt; files < 0 leaves the details out.
// ponytail: past the last level the body is not cut further; a receipt with
// thousands of distinct models would need it.
func body(r Report, files, commands int, stamp bool) string {
	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format, a...) }

	w("%s\n### AOSplane PR Receipt\n\n", Marker)
	var hs []string
	for _, h := range r.Harnesses {
		hs = append(hs, fmt.Sprintf("%s %d", label(h.Harness), h.Sessions))
	}
	w("**%s** estimated · %s (%s) · %s tokens · %s · %s\n\n",
		money(r.Total.USD), plural(len(r.Sessions), "session"), strings.Join(hs, ", "),
		tokens(r.Total.Usage.Total()), plural(r.FilesEdited, "file")+" edited", plural(r.Commands, "command"))

	w("| Model | Responses | Input | Output | Cache read | Cache write | Cost |\n")
	w("|---|--:|--:|--:|--:|--:|--:|\n")
	row := func(name string, t Totals, cost string) {
		u := t.Usage
		w("| %s | %d | %s | %s | %s | %s | %s |\n", name, t.Turns, tokens(u.Input), tokens(u.Output),
			tokens(u.CacheRead), tokens(u.CacheWrite5m+u.CacheWrite1h), cost)
	}
	for _, m := range r.Models {
		cost := money(m.USD)
		if slices.Contains(r.Unknown, strings.TrimSuffix(m.Model, " (fast)")) {
			cost = "—"
		}
		row(code(m.Model), m.Totals, cost)
	}
	if len(r.Models) > 1 {
		row("**Total**", r.Total, money(r.Total.USD))
	}
	b.WriteString("\n")

	if files >= 0 && len(r.Sessions) > 0 {
		w("<details><summary>What the agents did</summary>\n\n")
		for _, s := range r.Sessions {
			w("**%s** %s · %s · %s · %s\n\n", label(s.Harness), code(s.ID), span(s.First, s.Last),
				plural(s.Turns, "response"), money(s.USD))
			mark := b.Len()
			if len(s.Files) > 0 {
				w("- Edited\n")
				for _, f := range s.Files[:min(files, len(s.Files))] {
					w("  - %s +%d −%d\n", code(f.Path), f.Added, f.Removed)
				}
				if n := len(s.Files) - files; n > 0 {
					w("  - and %s\n", plural(n, "more file"))
				}
			}
			if len(s.Commands) > 0 {
				w("- Ran\n")
				for _, c := range s.Commands[:min(commands, len(s.Commands))] {
					w("  - %s\n", code(c))
				}
				if n := len(s.Commands) - commands; n > 0 {
					w("  - and %s\n", plural(n, "more command"))
				}
			}
			var tools []string
			if s.Reads > 0 {
				tools = append(tools, "Read "+plural(s.Reads, "file"))
			}
			if s.Searches > 0 {
				tools = append(tools, plural(s.Searches, "search"))
			}
			if s.Web > 0 {
				tools = append(tools, plural(s.Web, "web lookup"))
			}
			if s.Other > 0 {
				tools = append(tools, plural(s.Other, "other tool call"))
			}
			if len(tools) > 0 {
				w("- %s\n", strings.Join(tools, " · "))
			}
			if b.Len() > mark {
				b.WriteString("\n")
			}
		}
		w("</details>\n\n")
	}

	w("<sub>Estimated at list prices (as of %s) from local Claude Code and Codex logs; "+
		"Codex on a ChatGPT plan shows the API-price equivalent.", r.PricesAsOf)
	if len(r.Unknown) > 0 {
		var us []string
		for _, u := range r.Unknown {
			us = append(us, code(u))
		}
		w(" Unknown models, not priced: %s.", strings.Join(us, ", "))
	}
	if stamp {
		w(" Updated %s UTC", r.Now.UTC().Format("2006-01-02 15:04"))
	}
	w(" by [AOSplane PR Receipt](https://aosplane.io)</sub>\n")
	return b.String()
}

func span(first, last time.Time) string {
	first, last = first.UTC(), last.UTC()
	if first.YearDay() == last.YearDay() && first.Year() == last.Year() {
		return first.Format("Jan 2, 15:04") + "–" + last.Format("15:04") + " UTC"
	}
	return first.Format("Jan 2, 15:04") + " – " + last.Format("Jan 2, 15:04") + " UTC"
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	if strings.HasSuffix(noun, "ch") {
		return fmt.Sprintf("%d %ses", n, noun)
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func money(usd float64) string {
	if usd > 0 && usd < 0.005 {
		return "<$0.01"
	}
	return fmt.Sprintf("$%.2f", usd)
}

func tokens(n int64) string {
	var s string
	switch {
	case n < 1000:
		return fmt.Sprint(n)
	case n < 999_950:
		s = fmt.Sprintf("%.1fk", float64(n)/1e3)
	default:
		s = fmt.Sprintf("%.1fM", float64(n)/1e6)
	}
	return strings.Replace(s, ".0", "", 1)
}

// code makes s an inline code span, so log text cannot mention people, link
// issues or inject markup. A line break or other control character would end
// the span, so each becomes a space.
func code(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	longest, run := 0, 0
	for _, c := range s {
		if c == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", longest+1)
	if longest > 0 {
		return fence + " " + s + " " + fence
	}
	return fence + s + fence
}
