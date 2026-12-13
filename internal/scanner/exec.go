package scanner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Output limits for a scanner process. A scanner that prints more than
// this is misbehaving; cutting it off protects worker memory.
const (
	maxStdout = 16 << 20
	maxStderr = 8 << 10
)

// command describes one scanner process.
type command struct {
	bin   string
	args  []string
	stdin []byte
	dir   string
	// passEnv lists variables copied from the worker's environment.
	// Everything else is dropped, so secrets meant for one scanner are
	// not visible to the other.
	passEnv []string
}

// result is what a finished process produced.
type result struct {
	stdout   []byte
	stderr   string
	exitCode int
}

// run starts the process, enforces the deadline in ctx and caps output.
// A non-zero exit is not an error here; callers decide what each exit
// code means for their scanner.
func run(ctx context.Context, c command) (result, error) {
	// bin comes from operator config and args are built by the runners
	// from validated input; no shell is involved.
	cmd := exec.CommandContext(ctx, c.bin, c.args...) //nolint:gosec // G204: see above
	cmd.Dir = c.dir
	cmd.Stdin = bytes.NewReader(c.stdin)
	cmd.Env = buildEnv(c.dir, c.passEnv, os.Getenv)
	configureProcess(cmd)
	// Give the process a moment to exit after the kill before Wait gives
	// up on its output pipes.
	cmd.WaitDelay = 2 * time.Second

	stdout := &limitedBuffer{max: maxStdout}
	stderr := &limitedBuffer{max: maxStderr}
	cmd.Stdout, cmd.Stderr = stdout, stderr

	err := cmd.Run()
	if ctx.Err() != nil {
		return result{}, Permanent(fmt.Errorf("scan did not finish in time: %w", ctx.Err()))
	}
	if stdout.overflow {
		return result{}, Permanent(fmt.Errorf("scanner output exceeded %d bytes", maxStdout))
	}
	var exitErr *exec.ExitError
	switch {
	case errors.As(err, &exitErr):
		return result{stdout: stdout.Bytes(), stderr: stderr.String(), exitCode: exitErr.ExitCode()}, nil
	case err != nil:
		// Could not start at all: missing binary, no permission. Retrying
		// will not help until an operator fixes the image.
		return result{}, Permanent(fmt.Errorf("start %s: %w", c.bin, err))
	}
	return result{stdout: stdout.Bytes(), stderr: stderr.String()}, nil
}

func buildEnv(home string, pass []string, getenv func(string) string) []string {
	env := []string{"PATH=" + getenv("PATH"), "HOME=" + home, "LANG=C.UTF-8"}
	for _, k := range pass {
		if v := getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return env
}

// limitedBuffer keeps up to max bytes and records whether more arrived.
// It never returns an error so the child is not killed by EPIPE, which
// would hide the real cause. The buffer is a field, not embedded:
// embedding would expose bytes.Buffer.ReadFrom, and io.Copy would use
// it and bypass the limit.
type limitedBuffer struct {
	buf      bytes.Buffer
	max      int
	overflow bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := b.max - b.buf.Len(); room < len(p) {
		b.overflow = true
		if room > 0 {
			b.buf.Write(p[:room])
		}
		return len(p), nil
	}
	return b.buf.Write(p)
}

func (b *limitedBuffer) Bytes() []byte  { return b.buf.Bytes() }
func (b *limitedBuffer) String() string { return b.buf.String() }

var _ io.Writer = (*limitedBuffer)(nil)

// tail returns the last line of a scanner's stderr for error messages.
func tail(stderr string) string {
	s := strings.TrimSpace(stderr)
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		s = s[i+1:]
	}
	const limit = 300
	if len(s) > limit {
		s = s[:limit] + "…"
	}
	return s
}
