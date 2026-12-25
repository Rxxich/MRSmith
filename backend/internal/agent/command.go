package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

const (
	// maxOutput is how much of a command's output is kept: a container may
	// print without end.
	maxOutput = 16 << 20
	// waitDelay is how long a command that ended or was stopped may leave its
	// output open: a program it started can hold it for hours.
	waitDelay = 5 * time.Second
)

// limited keeps the first maxOutput bytes and drops the rest.
type limited struct{ buf bytes.Buffer }

func (l *limited) Write(p []byte) (int, error) {
	l.buf.Write(p[:min(len(p), maxOutput-l.buf.Len())])
	return len(p), nil
}

func (l *limited) String() string { return l.buf.String() }

func execute(cmd *exec.Cmd) error {
	cmd.WaitDelay = waitDelay
	if err := cmd.Run(); !errors.Is(err, exec.ErrWaitDelay) {
		return err
	}
	return nil // the command itself ended well
}

// runCmd runs a fixed command and returns its output; a failure carries the
// last lines of it. Tests replace it.
var runCmd = func(ctx context.Context, timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "DEBIAN_FRONTEND=noninteractive", "LC_ALL=C")
	var out limited
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := execute(cmd); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return out.String(), fmt.Errorf("%s: не уложилось в %s", name, timeout)
		}
		return out.String(), fmt.Errorf("%s %s: %v: %s", name, strings.Join(firstN(args, 3), " "), err, tail(out.String(), 6))
	}
	return out.String(), nil
}

// stdoutOf runs a command and returns what it printed, without its messages.
func stdoutOf(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var out, msg limited
	cmd.Stdout, cmd.Stderr = &out, &msg
	if err := execute(cmd); err != nil {
		if text := strings.TrimSpace(msg.String()); text != "" {
			return nil, errors.New(text)
		}
		return nil, err
	}
	return out.buf.Bytes(), nil
}
