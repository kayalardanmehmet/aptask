//go:build !windows

package cli

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

func watchReloadSignal(ctx context.Context, onReload func()) func() {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGHUP)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-ch:
				if onReload != nil {
					onReload()
				}
			}
		}
	}()
	return func() {
		signal.Stop(ch)
	}
}

func signalProcessReload(pid int) error {
	if pid <= 0 {
		return nil
	}
	return syscall.Kill(pid, syscall.SIGHUP)
}
