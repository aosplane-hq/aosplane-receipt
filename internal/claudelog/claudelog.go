// Package claudelog reads Claude Code session logs: one JSON object per line
// in <root>/<project>/<sessionId>.jsonl, with subagent conversations below
// <root>/<project>/<sessionId>/subagents/ (agent-*.jsonl, and
// workflows/wf_*/agent-*.jsonl for Workflow agents) under the parent's
// sessionId.
package claudelog

import (
	"bufio"
	"bytes"
	"cmp"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/aosplane-hq/aosplane-receipt/internal/activity"
)

// Read scans Claude Code session logs under root (normally ~/.claude/projects)
// and returns one Session per Claude Code session id.
func Read(root string, f activity.Filter) ([]activity.Session, error) {
	r := reader{hint: f.BranchHint, sessions: map[string]*activity.Session{}, msgs: map[string]*response{}, seenTool: map[string]bool{}}
	if f.BranchHint != "" {
		r.needle = branchNeedle(f.BranchHint)
	}
	// Every .jsonl at any depth: subagents nest at more than one level, and
	// lines that are not assistant turns are skipped anyway. WalkDir goes in
	// lexical order, so a line logged twice is attributed the same way on
	// every run.
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !(strings.HasSuffix(path, ".jsonl") || strings.HasSuffix(path, ".jsonl.gz")) {
			return nil // an unreadable entry, or a missing root, is skipped
		}
		info, err := d.Info()
		if err != nil || info.ModTime().Before(f.Since) {
			return nil // vanished since listed, or too old
		}
		// A file that cannot be read, or a corrupt .gz, ends there and the
		// walk goes on: one bad file must not stop the receipt.
		_ = r.file(path)
		return nil
	})

	for _, id := range r.order {
		p := r.msgs[id]
		s := r.session(p.session)
		s.Turns = append(s.Turns, p.turn)
		s.Turns = append(s.Turns, p.extra...)
	}

	out := make([]activity.Session, 0, len(r.sessions))
	for _, s := range r.sessions {
		// Subagent files interleave with the main one.
		slices.SortStableFunc(s.Turns, func(a, b activity.Turn) int { return a.At.Compare(b.At) })
		slices.SortStableFunc(s.Actions, func(a, b activity.Action) int { return a.At.Compare(b.At) })
		out = append(out, *s)
	}
	slices.SortFunc(out, func(a, b activity.Session) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

// branchNeedle is the gitBranch field as Claude Code (JSON.stringify, which
// does not escape &, < or >) writes it.
func branchNeedle(branch string) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.Encode(branch) // a string always encodes
	return append([]byte(`"gitBranch":`), bytes.TrimSuffix(b.Bytes(), []byte("\n"))...)
}

var assistantTag = []byte(`"type":"assistant"`)

// response is one billed response, merged across the lines that log it.
type response struct {
	session string
	turn    activity.Turn
	extra   []activity.Turn // advisor calls listed in usage.iterations
}

type reader struct {
	hint     string
	needle   []byte
	sessions map[string]*activity.Session
	msgs     map[string]*response // message.id: one response spans several lines
	order    []string             // message ids in first-seen order
	seenTool map[string]bool      // tool_use id
	buf      []byte
}

func (r *reader) file(path string) error {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	var src io.Reader = f
	if strings.HasSuffix(path, ".gz") {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return err
		}
		defer gz.Close()
		src = gz
	}
	br := bufio.NewReaderSize(src, 1<<20)
	for {
		line, err := br.ReadSlice('\n')
		if err == bufio.ErrBufferFull { // a line longer than the buffer
			r.buf = append(r.buf[:0], line...)
			for err == bufio.ErrBufferFull {
				line, err = br.ReadSlice('\n')
				r.buf = append(r.buf, line...)
			}
			line = r.buf
		}
		if len(line) > 0 {
			r.line(line)
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

type logLine struct {
	Type      string `json:"type"`
	SessionID string `json:"sessionId"`
	Timestamp string `json:"timestamp"`
	CWD       string `json:"cwd"`
	GitBranch string `json:"gitBranch"`
	Message   struct {
		ID      string  `json:"id"`
		Model   string  `json:"model"`
		Usage   *usage  `json:"usage"`
		Content []block `json:"content"`
	} `json:"message"`
}

type usage struct {
	Input       int64 `json:"input_tokens"`
	Output      int64 `json:"output_tokens"`
	CacheRead   int64 `json:"cache_read_input_tokens"`
	CacheCreate int64 `json:"cache_creation_input_tokens"`
	Breakdown   *struct {
		M5 int64 `json:"ephemeral_5m_input_tokens"`
		H1 int64 `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
	Speed string `json:"speed"`
	// Iterations are the model calls behind one response. Top-level usage
	// sums only the "message" ones; an "advisor_message" is a separate call
	// to another model, billed on its own.
	Iterations []usage `json:"iterations"`
	Type       string  `json:"type"`  // iterations only
	Model      string  `json:"model"` // iterations only
}

func (u usage) tokens() activity.Usage {
	t := activity.Usage{Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, CacheWrite5m: u.CacheCreate}
	if b := u.Breakdown; b != nil && b.M5+b.H1 > 0 {
		t.CacheWrite5m, t.CacheWrite1h = b.M5, b.H1
	}
	return t
}

type block struct {
	Type  string `json:"type"`
	ID    string `json:"id"`
	Name  string `json:"name"`
	Input input  `json:"input"`
}

type input struct {
	FilePath     string `json:"file_path"`
	NotebookPath string `json:"notebook_path"`
	OldString    string `json:"old_string"`
	NewString    string `json:"new_string"`
	Content      string `json:"content"`
	Edits        []struct {
		OldString string `json:"old_string"`
		NewString string `json:"new_string"`
	} `json:"edits"`
	Command string `json:"command"`
	Pattern string `json:"pattern"`
	URL     string `json:"url"`
	Query   string `json:"query"`
}

func (r *reader) line(b []byte) {
	if !bytes.Contains(b, assistantTag) || (r.needle != nil && !bytes.Contains(b, r.needle)) {
		return
	}
	var l logLine
	if err := json.Unmarshal(b, &l); err != nil {
		// A field of an unexpected type is skipped and the rest decoded;
		// anything else (a line cut off mid-write) is not a line.
		var te *json.UnmarshalTypeError
		if !errors.As(err, &te) {
			return
		}
	}
	// The prefilter matched bytes anywhere in the line; check the fields.
	if l.Type != "assistant" || (r.hint != "" && l.GitBranch != r.hint) {
		return
	}
	at, _ := time.Parse(time.RFC3339Nano, l.Timestamp)
	m := l.Message
	if u := m.Usage; u != nil && m.Model != "" && m.Model != "<synthetic>" {
		tokens := u.tokens()
		// Rarely (2 lines in 62k) top-level usage is all zero while the
		// iterations carry the real counts.
		if u.Input+u.Output+u.CacheRead+u.CacheCreate == 0 {
			tokens = activity.Usage{}
			for _, it := range u.Iterations {
				if it.Type == "message" {
					tokens = tokens.Add(it.tokens())
				}
			}
		}
		turn := activity.Turn{At: at, CWD: l.CWD, Branch: l.GitBranch, Model: m.Model, Fast: u.Speed == "fast", Usage: tokens}
		var extra []activity.Turn
		for _, it := range u.Iterations {
			if it.Type != "message" && it.Model != "" {
				extra = append(extra, activity.Turn{At: at, CWD: l.CWD, Branch: l.GitBranch, Model: it.Model, Usage: it.tokens()})
			}
		}
		r.add(m.ID, l.SessionID, turn, extra)
	}
	for _, c := range m.Content {
		if c.Type != "tool_use" || !first(r.seenTool, c.ID) {
			continue
		}
		a := classify(c.Name, c.Input)
		a.At, a.CWD, a.Branch = at, l.CWD, l.GitBranch
		s := r.session(l.SessionID)
		s.Actions = append(s.Actions, a)
	}
}

// add records one line's view of a response. The lines of one response
// repeat its usage, but an early line can carry partial counts: output grows
// while the response streams, and advisor calls appear once they finish.
// Claude Code bills the final counts, so keep each field's maximum.
func (r *reader) add(id, session string, turn activity.Turn, extra []activity.Turn) {
	if id == "" {
		s := r.session(session)
		s.Turns = append(s.Turns, turn)
		s.Turns = append(s.Turns, extra...)
		return
	}
	p := r.msgs[id]
	if p == nil {
		r.msgs[id] = &response{session: session, turn: turn, extra: extra}
		r.order = append(r.order, id)
		return
	}
	p.turn.Usage = maxUsage(p.turn.Usage, turn.Usage)
	p.turn.Fast = p.turn.Fast || turn.Fast
	for i, e := range extra {
		if i < len(p.extra) {
			p.extra[i].Usage = maxUsage(p.extra[i].Usage, e.Usage)
		} else {
			p.extra = append(p.extra, e)
		}
	}
}

func maxUsage(a, b activity.Usage) activity.Usage {
	return activity.Usage{
		Input:        max(a.Input, b.Input),
		Output:       max(a.Output, b.Output),
		CacheRead:    max(a.CacheRead, b.CacheRead),
		CacheWrite5m: max(a.CacheWrite5m, b.CacheWrite5m),
		CacheWrite1h: max(a.CacheWrite1h, b.CacheWrite1h),
	}
}

// first reports whether id is new, and records it. An empty id is always new.
func first(seen map[string]bool, id string) bool {
	if id == "" {
		return true
	}
	if seen[id] {
		return false
	}
	seen[id] = true
	return true
}

func (r *reader) session(id string) *activity.Session {
	s := r.sessions[id]
	if s == nil {
		s = &activity.Session{Harness: activity.ClaudeCode, ID: id}
		r.sessions[id] = s
	}
	return s
}

func classify(name string, in input) activity.Action {
	path := cmp.Or(in.FilePath, in.NotebookPath)
	switch name {
	case "Read", "NotebookRead":
		return activity.Action{Kind: activity.Read, Target: path}
	case "Edit":
		added, removed := lineDiff(in.OldString, in.NewString)
		return activity.Action{Kind: activity.Edit, Target: path, Added: added, Removed: removed}
	case "MultiEdit":
		a := activity.Action{Kind: activity.Edit, Target: path}
		for _, e := range in.Edits {
			added, removed := lineDiff(e.OldString, e.NewString)
			a.Added += added
			a.Removed += removed
		}
		return a
	case "Write":
		added, _ := lineDiff("", in.Content)
		return activity.Action{Kind: activity.Edit, Target: path, Added: added}
	case "NotebookEdit":
		return activity.Action{Kind: activity.Edit, Target: path}
	case "Bash":
		return activity.Action{Kind: activity.Command, Target: in.Command}
	case "Grep", "Glob":
		return activity.Action{Kind: activity.Search, Target: in.Pattern}
	case "WebFetch":
		return activity.Action{Kind: activity.Web, Target: in.URL}
	case "WebSearch":
		return activity.Action{Kind: activity.Web, Target: in.Query}
	}
	return activity.Action{Kind: activity.Other, Target: name}
}

// lineDiff counts the lines of new not in old and of old not in new, as
// multisets.
// ponytail: no LCS, so a moved line counts as neither added nor removed.
func lineDiff(old, new string) (added, removed int) {
	left := map[string]int{}
	for _, l := range lines(old) {
		left[l]++
	}
	for _, l := range lines(new) {
		if left[l] > 0 {
			left[l]--
		} else {
			added++
		}
	}
	for _, n := range left {
		removed += n
	}
	return added, removed
}

func lines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}
