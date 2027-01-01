//go:build windows

package cli

import "context"

func watchReloadSignal(ctx context.Context, onReload func()) func() {
	return func() {}
}

func signalProcessReload(pid int) error {
	return nil
}
