// SPDX-License-Identifier: GPL-3.0-or-later

package server_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"

	"github.com/inful/base/lifecycle"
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
