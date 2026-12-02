package deliver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/continuum-dev/continuum/internal/proc"
)

func runIn(dir string, env []string, timeout time.Duration, argv []string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd, err := proc.CommandContext(ctx, argv[0], argv[1:]...)
	if err != nil {
		return "", err
	}
	cmd.Dir = dir
	cmd.Env = env
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err = cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return out.String(), fmt.Errorf("timed out: %w", context.DeadlineExceeded)
	}
	if errors.Is(err, exec.ErrWaitDelay) {
		return out.String(), fmt.Errorf("%w: output pipes stayed open after the command exited", ErrUnconfirmed)
	}
	if err != nil {
		msg := strings.TrimSpace(out.String())
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return out.String(), errors.New(err.Error() + ": " + msg)
	}
	return out.String(), nil
}
