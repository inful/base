package lifecycle_test

import (
	"context"
	"fmt"
	"os"
	"syscall"

	"github.com/inful/base/lifecycle"
)

func ExampleSignalContext() {
	ctx, stop := lifecycle.SignalContext(context.Background())
	defer stop()

	go func() {
		// The process was asked to stop, the way an operator does it.
		_ = syscall.Kill(os.Getpid(), syscall.SIGINT)
	}()

	<-ctx.Done()
	fmt.Println("the process was asked to stop")
	// Output:
	// the process was asked to stop
}

func ExampleShutdown() {
	var order []string

	err := lifecycle.Shutdown(context.Background(),
		func(context.Context) error { order = append(order, "database"); return nil },
		func(context.Context) error { order = append(order, "http"); return nil },
	)
	fmt.Println(order)
	fmt.Println(err)
	// Output:
	// [http database]
	// <nil>
}

func ExampleRun() {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	started := make(chan struct{})
	go func() {
		<-started
		cancel()
	}()

	err := lifecycle.Run(ctx, lifecycle.App{
		Runners: []lifecycle.Runner{{
			Name: "worker",
			Run: func(ctx context.Context) error {
				close(started)
				<-ctx.Done()
				return ctx.Err()
			},
			// Stop closes what the runner is blocked on. It is also what
			// releases what the runner holds.
			Stop: func(context.Context) error {
				fmt.Println("the worker was stopped")
				return nil
			},
		}},
	})
	fmt.Println("error:", err)
	// Output:
	// the worker was stopped
	// error: <nil>
}
