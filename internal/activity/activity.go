// Package activity holds the harness-neutral records the log readers produce
// and the receipt consumes. Readers stay dumb: they report every billed turn
// and every tool action with the working folder and git branch it happened
// on, and the receipt decides which of them belong to a pull request.
package activity

import "time"

// Harness names the coding agent that wrote a log.
type Harness string

const (
	ClaudeCode Harness = "claude-code"
	Codex      Harness = "codex"
)

// Usage is the token count of one billed model response.
//
// Input excludes cached tokens on every harness: Codex reports cached input
// as part of input_tokens, and its reader subtracts it before filling Input.
// Output includes reasoning tokens.
type Usage struct {
	Input        int64
	Output       int64
	CacheRead    int64
	CacheWrite5m int64
	CacheWrite1h int64
}

// Add returns the sum of two usages.
func (u Usage) Add(o Usage) Usage {
	return Usage{
		Input:        u.Input + o.Input,
		Output:       u.Output + o.Output,
		CacheRead:    u.CacheRead + o.CacheRead,
		CacheWrite5m: u.CacheWrite5m + o.CacheWrite5m,
		CacheWrite1h: u.CacheWrite1h + o.CacheWrite1h,
	}
}

// Total is every token the response consumed or produced.
func (u Usage) Total() int64 {
	return u.Input + u.Output + u.CacheRead + u.CacheWrite5m + u.CacheWrite1h
}

// Turn is one billed model response. A response the log splits across
// several lines is one Turn.
type Turn struct {
	At     time.Time
	CWD    string
	Branch string // "" when the log does not record it
	Model  string // as the log spells it; pricing normalizes it
	Fast   bool   // fast mode, billed at a premium
	Usage  Usage
}

// ActionKind classifies what a tool call did.
type ActionKind string

const (
	Read    ActionKind = "read"
	Edit    ActionKind = "edit"
	Command ActionKind = "command"
	Search  ActionKind = "search"
	Web     ActionKind = "web"
	Other   ActionKind = "other"
)

// Action is one tool call the agent made.
type Action struct {
	At     time.Time
	CWD    string
	Branch string
	Kind   ActionKind
	// Target is the file path for Read and Edit, the command line for
	// Command, the pattern or query for Search, the URL or query for Web, and
	// the tool name for Other. It is raw log text: the receipt redacts it.
	Target  string
	Added   int // lines added, Edit only
	Removed int // lines removed, Edit only
}

// Session is one agent conversation. Subagent conversations a Claude Code
// session started belong to that session.
type Session struct {
	Harness Harness
	ID      string
	Turns   []Turn
	Actions []Action
}

// Filter narrows what a reader scans. The zero value scans everything.
type Filter struct {
	// Since skips log files last modified before it.
	Since time.Time
	// BranchHint, when set, lets a reader skip log lines whose bytes cannot
	// contain the branch (Claude Code records the branch on every line). A
	// reader whose logs may lack branch names ignores it.
	BranchHint string
}
