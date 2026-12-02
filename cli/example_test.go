// SPDX-License-Identifier: GPL-3.0-or-later

package cli_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/inful/base/cli"
	"github.com/inful/base/lifecycle"
	"github.com/inful/base/logging"
)

// runCmd is one of the commands of the tool in the examples.
type runCmd struct {
	Pages int `name:"pages" default:"10"`
}

func (r *runCmd) Run(ctx context.Context, c *CLI, logger *slog.Logger) error {
	c.pages = r.Pages
	return nil
}

// serveCmd is the long-running command of the tool in the examples. It
// supervises a service of its own.
type serveCmd struct{}

func (s *serveCmd) Run(ctx context.Context, c *CLI, logger *slog.Logger) error {
	return lifecycle.Run(ctx, lifecycle.App{
		Logger: logger,
		Runners: []lifecycle.Runner{{
			Name: "worker",
			Run: func(ctx context.Context) error {
				<-ctx.Done()
				return ctx.Err()
			},
		}},
	})
}

// CLI is the root command of the tool in the examples. It embeds the
// shared globals, so it has the same flags and the same environment
// variables as every other tool in the family.
type CLI struct {
	cli.Globals

	Version cli.VersionFlag `name:"version" help:"Show the version and exit."`

	Config string   `name:"config" default:"mytool.yaml"`
	Run    runCmd   `cmd:"" default:"1"`
	Serve  serveCmd `cmd:""`

	pages int
}

// Example is a complete one-shot tool: it parses the command line, does
// the work, and exits with a code from the standard table.
//
// The three lines that matter are the ones in every tool of the family:
// the command line is parsed, the logger comes out of the parse, and the
// exit code comes out of the error.
func Example() {
	var c CLI
	var stdout, stderr strings.Builder

	cmd, err := cli.Parse([]string{"run", "--pages=3"}, &c, cli.App{
		Name:        "mytool",
		Description: "Do the thing.",
		EnvPrefix:   "MYTOOL_",
		// The .env files of the working directory are not wanted here: a
		// test must not read the directory it runs in. A tool of the
		// family usually wants them.
		EnvFiles: []string{},
		Stdout:   &stdout,
		Stderr:   &stderr,
	})
	if err != nil {
		// The command line could not be parsed. Parse printed the reason.
		fmt.Println("exit:", cli.ExitCode(err))
		return
	}
	defer cmd.Stop()

	if err := cmd.Run(&c); err != nil {
		cmd.Logger.Error("failed", logging.Error(err))
		fmt.Println("exit:", cli.ExitCode(err))
		return
	}
	fmt.Println("classified", c.Run.Pages, "bookmarks")
	fmt.Println("exit:", cli.ExitOK)
	// Output:
	// classified 3 bookmarks
	// exit: 0
}

func ExampleParse() {
	var c CLI
	var stdout, stderr strings.Builder

	cmd, err := cli.Parse([]string{"--log-level=debug", "run", "--pages=3"}, &c, cli.App{
		Name:        "mytool",
		Description: "Do the thing.",
		EnvPrefix:   "MYTOOL_",
		// The .env files of the working directory are not wanted here: a
		// test must not read the directory it runs in. A tool of the
		// family usually wants them.
		EnvFiles: []string{},
		Stdout:   &stdout,
		Stderr:   &stderr,
	})
	if err != nil {
		fmt.Println("error:", err)
		return
	}
	defer cmd.Stop()

	if err := cmd.Run(&c); err != nil {
		fmt.Println("error:", err)
		return
	}
	fmt.Println("log level:", c.LogLevel)
	fmt.Println("pages:", c.Run.Pages)
	// Output:
	// log level: debug
	// pages: 3
}

// ExampleApp shows the version line: the name of the tool and the
// version it was built with.
func ExampleApp() {
	var c CLI
	var stdout, stderr strings.Builder

	_, err := cli.Parse([]string{"--version"}, &c, cli.App{
		Name:     "mytool",
		Version:  "v1.2.3",
		EnvFiles: []string{},
		Stdout:   &stdout,
		Stderr:   &stderr,
	})
	if err != nil && cli.ExitCode(err) != cli.ExitOK {
		fmt.Println("error:", err)
		return
	}
	// The version was printed and the process was asked to exit, so the
	// error is how Parse says so.
	fmt.Print(stdout.String())
	// Output:
	// mytool v1.2.3
}

// ExampleApp_parent shows a tool that owns the life of the process: it
// gives Parse its own context, and the commands get a child of it. The
// application decides when the process ends.
func ExampleApp_parent() {
	var c CLI
	var stdout, stderr strings.Builder

	// The application owns the life of the process: it builds the context
	// and hands it over, and the commands get a child of it. The signal
	// handling is the one of the family, so no tool can get it wrong.
	ctx, stop := lifecycle.SignalContext(context.Background())
	defer stop()

	cmd, err := cli.Parse([]string{"run"}, &c, cli.App{
		Name:     "mytool",
		Parent:   ctx,
		EnvFiles: []string{},
		Stdout:   &stdout,
		Stderr:   &stderr,
	})
	if err != nil {
		fmt.Println("error:", err)
		return
	}
	defer cmd.Stop()

	// The application stops the process. The command sees it, because its
	// context is a child of this one.
	stop()
	fmt.Println("the command's context is done:", cmd.Context.Err() != nil)
	// Output:
	// the command's context is done: true
}

// Example_serve shows a command that supervises a service of its own.
//
// The context that the command receives is the one that cli.Parse handed
// over, so the signal that stops the process reaches the runner.
func Example_serve() {
	var c CLI
	var stdout, stderr strings.Builder

	cmd, err := cli.Parse([]string{"serve"}, &c, cli.App{
		Name:     "mytool",
		EnvFiles: []string{},
		Stdout:   &stdout,
		Stderr:   &stderr,
	})
	if err != nil {
		fmt.Println("error:", err)
		return
	}
	defer cmd.Stop()

	// The process is asked to stop, the way an operator does it.
	go func() {
		time.Sleep(50 * time.Millisecond)
		cmd.Stop()
	}()

	err = cmd.Run(&c)
	fmt.Println("error:", err)
	// Output:
	// error: <nil>
}

func ExampleErrorf() {
	err := cli.Errorf(cli.ExitNotFound, "the merge request %s is gone", "42")
	fmt.Println(err)
	fmt.Println(cli.ExitCode(err))
	// Output:
	// the merge request 42 is gone
	// 4
}

func ExampleExitCode() {
	fmt.Println(cli.ExitCode(nil))
	fmt.Println(cli.ExitCode(cli.Errorf(cli.ExitAuth, "the token was refused")))
	fmt.Println(cli.ExitCode(context.Canceled))
	fmt.Println(cli.ExitCode(errors.New("something else")))
	// Output:
	// 0
	// 3
	// 0
	// 7
}
