// Package hook is what Claude Code and Codex run at the end of a turn. It
// must never slow down or fail the agent: it reads the hook's JSON, starts
// `aosplane-receipt post` in the background and returns.
//
// The post settles first: it waits Settle and posts only if no later turn in
// the same folder started a post of its own meanwhile. A burst of turns makes
// one comment update, after the last turn, so the comment always ends on the
// final state even in Codex, which has no session-end hook.
package hook

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Settle is how long a turn's background post waits for a later turn.
const Settle = 30 * time.Second

// maxLog is the size past which hook.log is emptied before the next write.
const maxLog = 1 << 20

// Seams for tests.
var (
	now      = time.Now
	cacheDir = os.UserCacheDir
	spawn    = spawnDetached
)

// Run handles one hook call from harness ("claude" or "codex"). self is the
// path of the running aosplane-receipt binary. It returns nil on every
// expected path, so the agent's turn never fails because of the receipt.
func Run(harness string, stdin io.Reader, self string) (err error) {
	defer func() {
		if recover() != nil {
			err = nil
		}
	}()

	switch strings.ToLower(strings.TrimSpace(os.Getenv("AOSPLANE_RECEIPT"))) {
	case "off", "0", "false":
		return nil
	}

	var in struct {
		Cwd   string `json:"cwd"`
		Event string `json:"hook_event_name"`
	}
	// Malformed or empty input leaves the zero value; the fallbacks cover it.
	_ = json.NewDecoder(stdin).Decode(&in)
	cwd := in.Cwd
	if cwd == "" {
		if cwd, err = os.Getwd(); err != nil {
			return nil
		}
	}

	stamp, err := stampPath(cwd)
	if err != nil {
		return nil
	}
	t := now()
	token := t.UTC().Format(time.RFC3339Nano)
	if os.WriteFile(stamp, []byte(token+"\n"), 0o600) != nil {
		return nil
	}

	dir := filepath.Dir(stamp)
	logPath := filepath.Join(dir, "hook.log")
	args := []string{"post", "--quiet", "--cwd", cwd}
	if in.Event != "SessionEnd" { // the session is over: post now
		args = append(args, "--settle", token)
	}
	header := fmt.Sprintf("%s %s %s: %s\n",
		t.UTC().Format(time.RFC3339), harness, in.Event, strings.Join(args, " "))
	_ = spawn(self, args, logPath, header)
	return nil
}

// Latest reports whether token is still the newest hook stamp for cwd. A
// later turn rewrote it otherwise, and that turn's post will run instead.
func Latest(cwd, token string) bool {
	stamp, err := stampPath(cwd)
	if err != nil {
		return true
	}
	b, err := os.ReadFile(stamp)
	return err != nil || strings.TrimSpace(string(b)) == token
}

// stampPath is the file holding the newest hook token for cwd.
func stampPath(cwd string) (string, error) {
	base, err := cacheDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, "aosplane-receipt")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(cwd))
	return filepath.Join(dir, "hook-"+hex.EncodeToString(sum[:])+".stamp"), nil
}

// spawnDetached starts self with args in its own session or process group,
// with output appended to logPath, and does not wait for it.
func spawnDetached(self string, args []string, logPath, header string) error {
	if fi, err := os.Stat(logPath); err == nil && fi.Size() > maxLog {
		_ = os.Truncate(logPath, 0)
	}
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, _ = f.WriteString(header)

	cmd := command(self, args...)
	cmd.Stdout, cmd.Stderr = f, f // stdin stays nil: the child reads /dev/null
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(f, "start failed: %v\n", err)
		return err
	}
	return cmd.Process.Release()
}
