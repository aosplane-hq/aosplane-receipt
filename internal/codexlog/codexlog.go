// Package codexlog reads OpenAI Codex rollout logs: one JSON object per line,
// in <root>/YYYY/MM/DD/rollout-<time>-<uuid>.jsonl or .jsonl.zst.
package codexlog

import (
	"bufio"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/aosplane-hq/aosplane-receipt/internal/activity"
)

// Read scans Codex rollout logs under root (normally ~/.codex/sessions; the
// caller also passes ~/.codex/archived_sessions) and returns one Session per
// Codex session.
//
// A session is keyed by session_meta.session_id, so the subagent and guardian
// threads a session spawned (each in its own file) belong to it. Files are
// walked in lexical order, which is chronological, and actions are deduped by
// call_id across the session: a forked subagent file replays the parent's
// calls, and the parent's original wins. A session split across two roots
// comes back from two Read calls with the same ID; the caller merges.
func Read(root string, f activity.Filter) ([]activity.Session, error) {
	type sess struct {
		s    activity.Session
		seen map[string]bool
	}
	var order []*sess
	byID := map[string]*sess{}
	// A missing root, or a folder or file that cannot be read, is skipped:
	// one bad file must not stop the receipt. The walk itself never fails.
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() || !strings.HasPrefix(name, "rollout-") ||
			!(strings.HasSuffix(name, ".jsonl") || strings.HasSuffix(name, ".jsonl.zst")) {
			return nil
		}
		if !f.Since.IsZero() {
			info, err := d.Info()
			if err != nil || info.ModTime().Before(f.Since) {
				return nil
			}
		}
		r, err := readFile(path)
		if err != nil {
			return nil
		}
		s := byID[r.id]
		if s == nil {
			s = &sess{s: activity.Session{Harness: activity.Codex, ID: r.id}, seen: map[string]bool{}}
			byID[r.id] = s
			order = append(order, s)
		}
		s.s.Turns = append(s.s.Turns, r.turns...)
		for _, c := range r.calls {
			if c.id != "" {
				if s.seen[c.id] {
					continue
				}
				s.seen[c.id] = true
			}
			s.s.Actions = append(s.s.Actions, c.actions...)
		}
		return nil
	})
	out := make([]activity.Session, len(order))
	for i, s := range order {
		out[i] = s.s
	}
	return out, nil
}

type call struct {
	id      string // call_id; "" is never deduped
	actions []activity.Action
}

type fileResult struct {
	id    string
	turns []activity.Turn
	calls []call
}

type envelope struct {
	Timestamp string          `json:"timestamp"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
}

type tokenUsage struct {
	Input      int64 `json:"input_tokens"`
	Cached     int64 `json:"cached_input_tokens"`
	CacheWrite int64 `json:"cache_write_input_tokens"`
	Output     int64 `json:"output_tokens"`
	Reasoning  int64 `json:"reasoning_output_tokens"`
}

// usage maps OpenAI counts, where cached input is part of input_tokens and
// reasoning is part of output_tokens, onto activity.Usage.
func (u tokenUsage) usage() activity.Usage {
	return activity.Usage{
		Input:        max(u.Input-u.Cached, 0),
		CacheRead:    u.Cached,
		Output:       u.Output,
		CacheWrite5m: u.CacheWrite,
	}
}

// payload is the union of the payload fields this reader uses.
type payload struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	SessionID string `json:"session_id"`
	CWD       string `json:"cwd"`
	Git       *struct {
		Branch string `json:"branch"`
	} `json:"git"`
	Model string `json:"model"`
	Info  *struct {
		Last  tokenUsage `json:"last_token_usage"`
		Total tokenUsage `json:"total_token_usage"`
	} `json:"info"`
	ResponseID string      `json:"response_id"`
	Usage      *tokenUsage `json:"usage"`
	Name       string      `json:"name"`
	Namespace  string      `json:"namespace"`
	Arguments  string      `json:"arguments"`
	Input      string      `json:"input"`
	CallID     string      `json:"call_id"`
	Action     *struct {
		Command []string `json:"command"`
		Query   string   `json:"query"`
		URL     string   `json:"url"`
	} `json:"action"`
}

func readFile(path string) (fileResult, error) {
	fh, err := os.Open(path)
	if err != nil {
		return fileResult{}, err
	}
	defer fh.Close()
	var src io.Reader = fh
	if strings.HasSuffix(path, ".zst") {
		dec, err := zstd.NewReader(fh, zstd.WithDecoderConcurrency(1))
		if err != nil {
			return fileResult{}, err
		}
		defer dec.Close()
		src = dec
	}
	br := bufio.NewReaderSize(src, 1<<20)

	var (
		res              fileResult
		metaSeen         bool
		cwd, branch, mdl string
		records, counts  []activity.Turn
		seenResp         = map[string]bool{}
		lastTotal        tokenUsage
		haveTotal        bool
	)
	turn := func(at time.Time, u tokenUsage) activity.Turn {
		return activity.Turn{At: at, CWD: cwd, Branch: branch, Model: mdl, Usage: u.usage()}
	}
	for {
		// ReadBytes, not a Scanner: lines run to megabytes. A read error
		// (truncated zstd frame, file still being written) ends the file.
		line, rerr := br.ReadBytes('\n')
		var env envelope
		if len(line) > 0 && json.Unmarshal(line, &env) == nil {
			at, _ := time.Parse(time.RFC3339Nano, env.Timestamp)
			var p payload
			switch env.Type {
			case "session_meta", "turn_context", "event_msg", "token_usage_record", "response_item":
				if json.Unmarshal(env.Payload, &p) != nil {
					break
				}
				switch env.Type {
				case "session_meta":
					// A forked subagent file repeats its parent's meta after
					// its own; only the first one describes this file.
					if metaSeen {
						break
					}
					metaSeen = true
					res.id = p.SessionID
					if res.id == "" {
						res.id = p.ID
					}
					cwd = p.CWD
					if p.Git != nil {
						branch = p.Git.Branch
					}
				case "turn_context":
					if p.CWD != "" {
						cwd = p.CWD
					}
					if p.Model != "" {
						mdl = p.Model
					}
				case "event_msg":
					if p.Type != "token_count" || p.Info == nil || (haveTotal && p.Info.Total == lastTotal) {
						break
					}
					lastTotal, haveTotal = p.Info.Total, true
					counts = append(counts, turn(at, p.Info.Last))
				case "token_usage_record":
					if p.Usage == nil || (p.ResponseID != "" && seenResp[p.ResponseID]) {
						break
					}
					seenResp[p.ResponseID] = true
					records = append(records, turn(at, *p.Usage))
				case "response_item":
					if c, ok := toCall(p); ok {
						for i := range c.actions {
							c.actions[i].At, c.actions[i].CWD, c.actions[i].Branch = at, cwd, branch
						}
						res.calls = append(res.calls, c)
					}
				}
			}
		}
		if rerr != nil {
			break
		}
	}
	// Token source: newer Codex writes a token_usage_record per billed
	// response next to the token_count event. The records also cover
	// responses token_count never reports (a context compaction), so a file
	// with any record is counted from records, one per response_id. Older
	// files only have token_count, counted once per change in
	// total_token_usage, since Codex can repeat the event.
	// ponytail: per-file choice; a file that starts writing records midway
	// undercounts its earlier part. Per-turn choice if that format appears.
	res.turns = counts
	if len(records) > 0 {
		res.turns = records
	}
	if res.id == "" {
		res.id = idFromName(filepath.Base(path))
	}
	return res, nil
}

func idFromName(name string) string {
	name = strings.TrimSuffix(strings.TrimSuffix(name, ".zst"), ".jsonl")
	if len(name) >= 36 {
		return name[len(name)-36:]
	}
	return name
}

// toCall maps one response_item to the actions of its tool call.
func toCall(p payload) (call, bool) {
	switch p.Type {
	case "function_call":
		name := p.Name
		if p.Namespace != "" {
			name = p.Namespace + "__" + name // Codex's own spelling: web__run
		}
		return call{p.CallID, actionsFor(name, p.Arguments)}, true
	case "custom_tool_call":
		if p.Name == "exec" {
			return call{p.CallID, codeMode(p.Input)}, true
		}
		return call{p.CallID, actionsFor(p.Name, p.Input)}, true
	case "local_shell_call":
		cmd := "local_shell_call"
		if p.Action != nil && len(p.Action.Command) > 0 {
			cmd = strings.Join(p.Action.Command, " ")
		}
		return call{p.CallID, command(cmd)}, true
	case "web_search_call":
		target := "web_search"
		if p.Action != nil && p.Action.Query != "" {
			target = p.Action.Query
		} else if p.Action != nil && p.Action.URL != "" {
			target = p.Action.URL
		}
		id := p.CallID
		if id == "" {
			id = p.ID
		}
		return call{id, []activity.Action{{Kind: activity.Web, Target: target}}}, true
	}
	return call{}, false
}

var toolCallRE = regexp.MustCompile(`tools\.(\w+)\s*\(`)

// codeMode maps the "exec" custom tool, whose input is JavaScript calling
// tools.<name>(...), to one action per tool call in it.
// ponytail: regex over the script, no JS parser. Targets come only from
// plain string literals; anything computed reports the tool name.
func codeMode(js string) []activity.Action {
	ms := toolCallRE.FindAllStringSubmatchIndex(js, -1)
	if len(ms) == 0 {
		return []activity.Action{{Kind: activity.Other, Target: "exec"}}
	}
	var out []activity.Action
	for i, m := range ms {
		end := len(js)
		if i+1 < len(ms) {
			end = ms[i+1][0]
		}
		out = append(out, actionsFor(js[m[2]:m[3]], js[m[1]:end])...)
	}
	return out
}

// actionsFor maps a tool name and its arguments (a JSON object, a raw patch,
// or a code-mode argument list) to actions.
func actionsFor(name, args string) []activity.Action {
	switch {
	case name == "shell" || name == "shell_command" || name == "exec_command" ||
		name == "container.exec" || name == "local_shell":
		cmd := jsonArg(args, "cmd", "command")
		if cmd == "" {
			cmd = quotedArg(cmdRE, args)
		}
		if cmd == "" {
			cmd = name
		}
		return command(cmd)
	case name == "apply_patch":
		text := jsonArg(args, "input", "patch")
		if text == "" {
			text = args
		}
		if edits := patchEdits(text); len(edits) > 0 {
			return edits
		}
	case name == "web_search" || strings.HasPrefix(name, "web__"):
		target := jsonArg(args, "query", "q", "url")
		if target == "" {
			target = quotedArg(webRE, args)
		}
		if target == "" {
			target = name
		}
		return []activity.Action{{Kind: activity.Web, Target: target}}
	}
	return []activity.Action{{Kind: activity.Other, Target: name}}
}

// command is a Command action, or the Edits of a patch the shell ran
// (older Codex calls apply_patch through the shell).
func command(cmd string) []activity.Action {
	if strings.Contains(cmd, "*** Begin Patch") {
		if edits := patchEdits(cmd); len(edits) > 0 {
			return edits
		}
	}
	return []activity.Action{{Kind: activity.Command, Target: cmd}}
}

// jsonArg returns the first of keys in a JSON object: a string, or an argv
// array joined with spaces.
func jsonArg(args string, keys ...string) string {
	var m map[string]any
	if json.Unmarshal([]byte(args), &m) != nil {
		return ""
	}
	for _, k := range keys {
		switch v := m[k].(type) {
		case string:
			return v
		case []any:
			parts := make([]string, 0, len(v))
			for _, e := range v {
				if s, ok := e.(string); ok {
					parts = append(parts, s)
				}
			}
			return strings.Join(parts, " ")
		}
	}
	return ""
}

var (
	cmdRE = argRE("cmd|command")
	webRE = argRE("q|query|url")
)

// argRE matches key: followed by a "double", 'single' or `backtick` string
// literal; a backtick literal with ${...} interpolation does not match.
func argRE(keys string) *regexp.Regexp {
	return regexp.MustCompile(`(?:"|\b)(?:` + keys + `)"?\s*:\s*` +
		`("(?:[^"\\\n]|\\.)*"|'(?:[^'\\\n]|\\.)*'|` + "`[^`$]*`)")
}

// quotedArg finds key: <literal> in JSON or JavaScript text and decodes it.
func quotedArg(re *regexp.Regexp, text string) string {
	m := re.FindStringSubmatch(text)
	if m == nil {
		return ""
	}
	lit, inner := m[1], m[1][1:len(m[1])-1]
	switch lit[0] {
	case '`':
		return inner
	case '\'':
		lit = `"` + strings.ReplaceAll(strings.ReplaceAll(inner, `\'`, `'`), `"`, `\"`) + `"`
	}
	var s string
	if json.Unmarshal([]byte(lit), &s) != nil {
		return ""
	}
	return s
}

// patchEdits returns one Edit per file in a Codex patch ("*** Begin Patch"
// ... "*** End Patch"), with +/- line counts from its hunks.
func patchEdits(text string) []activity.Action {
	i := strings.Index(text, "*** Begin Patch")
	if i < 0 {
		return nil
	}
	var out []activity.Action
	for _, l := range strings.Split(text[i:], "\n") {
		l = strings.TrimSuffix(l, "\r")
		if l == "*** End Patch" {
			break
		}
		if path, ok := patchFile(l); ok {
			out = append(out, activity.Action{Kind: activity.Edit, Target: path})
			continue
		}
		if len(out) == 0 || strings.HasPrefix(l, "*** ") {
			continue
		}
		switch {
		case strings.HasPrefix(l, "+"):
			out[len(out)-1].Added++
		case strings.HasPrefix(l, "-"):
			out[len(out)-1].Removed++
		}
	}
	return out
}

func patchFile(l string) (string, bool) {
	for _, p := range []string{"*** Add File: ", "*** Update File: ", "*** Delete File: "} {
		if strings.HasPrefix(l, p) {
			return strings.TrimSpace(l[len(p):]), true
		}
	}
	return "", false
}
