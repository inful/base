// SPDX-License-Identifier: GPL-3.0-or-later

package lifecycle_test

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"syscall"

	"github.com/inful/base/cli"
	"github.com/inful/base/lifecycle"
)

// serveCmd is the command of the service in the example.
type serveCmd struct{}

func (s *serveCmd) Run(ctx context.Context, c *serviceCLI, logger *slog.Logger) error {
	return nil
}

// serviceCLI is the root command of the service in the example.
type serviceCLI struct {
	cli.Globals

	Serve serveCmd `cmd:"" default:"1"`
}

// Example is a complete service: the command line is parsed, the
// background work is supervised, and the process stops when it is asked
// to.
//
// The signal that stops the process reaches the runner through the
// context that cli.Parse hands over, and the runner that was stopped the
// hard way would be reported instead of a clean exit.
func Example() {
	var c serviceCLI
	var stdout, stderr strings.Builder

	cmd, err := cli.Parse([]string{"--log-level=info"}, &c, cli.App{
		Name:        "myworker",
		Description: "Do the thing in the background.",
		EnvPrefix:   "MYWORKER_",
		Globals:     &c.Globals,
		// The .env files of the working directory are not wanted here.
		EnvFiles: []string{},
		Stdout:   &stdout,
		Stderr:   &stderr,
	})
	if err != nil {
		fmt.Println("exit:", cli.ExitCode(err))
		return
	}
	defer cmd.Stop()

	// The work is done, so the process is asked to stop, the way an
	// operator does it.
	work := make(chan struct{})
	go func() {
		<-work
		_ = syscall.Kill(os.Getpid(), syscall.SIGINT)
	}()

	err = lifecycle.Run(cmd.Ctx, lifecycle.App{
		Logger: cmd.Logger,
		Runners: []lifecycle.Runner{{
			Name: "worker",
			Run: func(ctx context.Context) error {
				fmt.Println("the worker did a thing")
				close(work)
				<-ctx.Done()
				fmt.Println("the worker is finishing")
				return ctx.Err()
			},
			// Stop closes what the runner is blocked on. It is also what
			// releases what the runner holds.
			Stop: func(context.Context) error {
				fmt.Println("the worker released its resources")
				return nil
			},
		}},
	})
	fmt.Println("exit:", cli.ExitCode(err))
	// Output:
	// the worker did a thing
	// the worker is finishing
	// the worker released its resources
	// exit: 0
}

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
