//go:build !windows

package runner

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

const (
	scannerInitBuf = 64 * 1024
	scannerMaxBuf  = 4 * 1024 * 1024
)

type processOutcome struct {
	ExitCode  int
	Cancelled bool
	TimedOut  bool
	Err       error
}

// runStreamingProcess starts cmd in its own Unix process group, streams stdout/stderr
// line-by-line, and terminates the entire process group cleanly on ctx cancellation/timeout.
func runStreamingProcess(
	ctx context.Context,
	cmd *exec.Cmd,
	gracePeriod time.Duration,
	onStdoutLine func(string),
	onStderrLine func(string),
) processOutcome {
	if gracePeriod <= 0 {
		gracePeriod = defaultGracePeriod
	}

	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return processOutcome{ExitCode: -1, Err: err}
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return processOutcome{ExitCode: -1, Err: err}
	}

	if err := cmd.Start(); err != nil {
		return processOutcome{ExitCode: -1, Err: err}
	}

	pgid := cmd.Process.Pid
	doneCh := make(chan struct{})
	watchDone := make(chan struct{})

	var cancelled, timedOut bool
	go func() {
		defer close(watchDone)
		select {
		case <-doneCh:
			return
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				timedOut = true
			} else {
				cancelled = true
			}
			// Send SIGTERM to the entire process group first so subshells/child tools exit cleanly.
			_ = syscall.Kill(-pgid, syscall.SIGTERM)

			timer := time.NewTimer(gracePeriod)
			select {
			case <-doneCh:
				timer.Stop()
				return
			case <-timer.C:
				_ = syscall.Kill(-pgid, syscall.SIGKILL)
			}
		}
	}()

	var ioWG sync.WaitGroup
	scanPipe := func(r io.Reader, cb func(string)) {
		defer ioWG.Done()
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, scannerInitBuf), scannerMaxBuf)
		for sc.Scan() {
			if cb != nil {
				cb(sc.Text())
			}
		}
	}

	ioWG.Add(2)
	go scanPipe(stdout, onStdoutLine)
	go scanPipe(stderr, onStderrLine)

	ioWG.Wait()
	waitErr := cmd.Wait()
	close(doneCh)
	<-watchDone

	exitCode := 0
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}
	}

	// Ensure any lingering background children in the process group are cleaned up.
	_ = syscall.Kill(-pgid, syscall.SIGKILL)

	if cancelled || timedOut {
		return processOutcome{
			ExitCode:  exitCode,
			Cancelled: cancelled,
			TimedOut:  timedOut,
			Err:       ctx.Err(),
		}
	}

	return processOutcome{
		ExitCode: exitCode,
		Err:      waitErr,
	}
}
