// Package hooks defines the per-app lifecycle hooks a registry manifest can
// declare and runs them. A hook is a single shell command line executed with
// `sh -c` before or after an install, update, or uninstall.
package hooks

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// Event identifies one hook point. Its string form is also the manifest key.
type Event string

// The six supported hook points.
const (
	PreInstall    Event = "pre_install"
	PostInstall   Event = "post_install"
	PreUpdate     Event = "pre_update"
	PostUpdate    Event = "post_update"
	PreUninstall  Event = "pre_uninstall"
	PostUninstall Event = "post_uninstall"
)

// Label is a human-readable step name, e.g. "Pre-install hook".
func (e Event) Label() string {
	s := strings.ReplaceAll(string(e), "_", "-")
	return strings.ToUpper(s[:1]) + s[1:] + " hook"
}

// Hooks holds the optional hook commands of one app. It is embedded in the
// registry manifest (flattened, so each key sits at the manifest top level)
// and in the installed-state record.
type Hooks struct {
	PreInstall    string `toml:"pre_install" json:"pre_install,omitempty"`
	PostInstall   string `toml:"post_install" json:"post_install,omitempty"`
	PreUpdate     string `toml:"pre_update" json:"pre_update,omitempty"`
	PostUpdate    string `toml:"post_update" json:"post_update,omitempty"`
	PreUninstall  string `toml:"pre_uninstall" json:"pre_uninstall,omitempty"`
	PostUninstall string `toml:"post_uninstall" json:"post_uninstall,omitempty"`
}

// MaxLen bounds a single hook command line.
const MaxLen = 4096

// Command returns the command line for an event ("" when unset).
func (h Hooks) Command(e Event) string {
	switch e {
	case PreInstall:
		return h.PreInstall
	case PostInstall:
		return h.PostInstall
	case PreUpdate:
		return h.PreUpdate
	case PostUpdate:
		return h.PostUpdate
	case PreUninstall:
		return h.PreUninstall
	case PostUninstall:
		return h.PostUninstall
	}
	return ""
}

// Any reports whether at least one hook is set.
func (h Hooks) Any() bool { return h != Hooks{} }

// Validate rejects oversized or NUL-containing commands.
func (h Hooks) Validate() error {
	for _, e := range All {
		c := h.Command(e)
		if len(c) > MaxLen {
			return fmt.Errorf("hook %s is too long (%d > %d bytes)", e, len(c), MaxLen)
		}
		if strings.ContainsRune(c, 0) {
			return fmt.Errorf("hook %s contains a NUL byte", e)
		}
	}
	return nil
}

// All lists every event in lifecycle order.
var All = []Event{PreInstall, PostInstall, PreUpdate, PostUpdate, PreUninstall, PostUninstall}

// DefaultTimeout is how long a hook may run before it is killed.
const DefaultTimeout = 5 * time.Minute

// Run executes command via `sh -c` with extraEnv appended to the current
// environment. stdin is empty, the working directory is $HOME, and the whole
// process group is killed on timeout or cancellation. It returns the
// combined stdout/stderr and, on failure, an error that includes the tail of
// that output.
func Run(ctx context.Context, command string, extraEnv []string, timeout time.Duration) (string, error) {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var buf bytes.Buffer
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	cmd.Env = append(os.Environ(), extraEnv...)
	cmd.Stdout, cmd.Stderr = &buf, &buf
	if home, err := os.UserHomeDir(); err == nil {
		cmd.Dir = home
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second

	err := cmd.Run()
	out := strings.TrimRight(buf.String(), "\n")
	if err == nil {
		return out, nil
	}
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		err = fmt.Errorf("timed out after %s", timeout)
	case ctx.Err() != nil:
		err = ctx.Err()
	}
	if tail := tailLines(out, 15); tail != "" {
		err = fmt.Errorf("%w\n%s", err, tail)
	}
	return out, err
}

func tailLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
