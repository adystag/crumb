// Command crumb runs Crumb, a personal Linux inventory and setup-drift auditor.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/adystag/crumb/internal/cli"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	ctx, cancel := context.WithCancelCause(context.Background())
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	done := make(chan struct{})
	go func() {
		defer close(done)
		select {
		case sig := <-sigCh:
			cancel(cli.NewSignalError(sig))
		case <-ctx.Done():
		}
	}()

	code := cli.Run(ctx, args, cli.Options{})

	signal.Stop(sigCh)
	cancel(nil)
	<-done
	return code
}
