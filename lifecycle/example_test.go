// SPDX-License-Identifier: GPL-3.0-or-later

package lifecycle_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/inful/base/lifecycle"
)

// Example_server shows a server that is stopped the way a process is
// stopped: the runner ends when the context is done.
//
// A runner that waits for its Stop function instead waits for the grace
// period to run out first, and the error it ends with is not a failure.
func Example_server() {
	srv := &http.Server{Addr: "127.0.0.1:0", Handler: http.NotFoundHandler()}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		// The work is done, so the process is asked to stop.
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()

	err := lifecycle.Run(ctx, lifecycle.App{
		Runners: []lifecycle.Runner{{
			Name: "http",
			Run: func(ctx context.Context) error {
				// The server is shut down when the context is done.
				go func() {
					<-ctx.Done()
					// The context is done, so the shutdown needs a
					// new one: it has to be allowed to finish.
					_ = srv.Shutdown(context.WithoutCancel(ctx))
				}()
				// A server that was closed on purpose is not a
				// failure.
				if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
					return err
				}
				return nil
			},
			Stop: func(ctx context.Context) error { return srv.Shutdown(ctx) },
		}},
	})
	fmt.Println("error:", err)
	// Output:
	// error: <nil>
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
