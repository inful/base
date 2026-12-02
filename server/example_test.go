// SPDX-License-Identifier: GPL-3.0-or-later

package server_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/inful/base/cli"
	"github.com/inful/base/lifecycle"
	"github.com/inful/base/logging"
	"github.com/inful/base/server"
)

// ExampleServer shows a server that is a runner of the lifecycle.
//
// The process is stopped with Ctrl+C, the context is done, and the server
// drains the requests in flight before it goes. The server is a runner, so
// the lifecycle stops it the way it stops everything else.
func ExampleServer() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ping", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "pong")
	})

	// The logger writes to nowhere, so the answer of the example is the
	// only thing on the output.
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	srv, err := server.New(logger, "127.0.0.1:0", server.Chain(logger)(mux), server.Options{})
	if err != nil {
		fmt.Println("error:", err)
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// The server is a runner of the lifecycle: the lifecycle starts it,
	// stops it, and reports what it ended with.
	done := make(chan error, 1)
	go func() {
		done <- lifecycle.Run(ctx, lifecycle.App{
			Runners: []lifecycle.Runner{{Name: "http", Run: srv.Run, Stop: srv.Stop}},
		})
	}()

	resp, err := http.Get("http://" + srv.Addr() + "/ping")
	if err != nil {
		fmt.Println("error:", err)
		return
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		fmt.Println("error:", err)
		return
	}
	fmt.Println("the answer:", string(body))

	// The process is asked to stop, the way Ctrl+C asks it.
	cancel()

	if err := <-done; err != nil {
		fmt.Println("error:", err)
		return
	}
	fmt.Println("the server stopped")
	// Output:
	// the answer: pong
	// the server stopped
}

// toolCLI is the root command of the tool in the example. It embeds the
// shared globals, so it has the same flags and the same environment
// variables as every other tool of the family.
type toolCLI struct {
	cli.Globals
}

// Example shows a whole tool of the family: every package of base is in
// it, in the order a tool uses them.
//
// The command line is parsed, the logger comes out of the parse, the HTTP
// server is a runner of the lifecycle, and Ctrl+C stops the process. The
// program is the one the README shows, so it cannot drift away from it.
func Example() {
	var c toolCLI
	var stdout, stderr strings.Builder

	cmd, err := cli.Parse(nil, &c, cli.App{
		Name:      "mytool",
		EnvPrefix: "MYTOOL_",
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

	mux := http.NewServeMux()
	mux.HandleFunc("GET /ping", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "pong")
	})

	srv, err := server.New(cmd.Logger, "127.0.0.1:0", server.Chain(cmd.Logger)(mux), server.Options{})
	if err != nil {
		fmt.Println("error:", err)
		return
	}

	// The server is a runner of the lifecycle, and the context of the
	// command line is the lifetime of the process: Ctrl+C stops it.
	done := make(chan error, 1)
	go func() {
		done <- lifecycle.Run(cmd.Context, lifecycle.App{
			Logger:  cmd.Logger,
			Runners: []lifecycle.Runner{{Name: "http", Run: srv.Run, Stop: srv.Stop}},
		})
	}()

	// A request goes to the server.
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get("http://" + srv.Addr() + "/ping")
	if err != nil {
		fmt.Println("error:", err)
		return
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		fmt.Println("error:", err)
		return
	}
	fmt.Println("the answer:", string(body))

	// The process is asked to stop, the way Ctrl+C asks it.
	cmd.Stop()

	if err := <-done; err != nil {
		// The logger of the family writes the failure in the shape every
		// tool writes it.
		cmd.Logger.Error("the tool stopped", logging.Error(err))
		fmt.Println("error:", err)
		return
	}
	fmt.Println("the server stopped")
	// Output:
	// the answer: pong
	// the server stopped
}
