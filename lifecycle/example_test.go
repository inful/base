// SPDX-License-Identifier: GPL-3.0-or-later

package lifecycle_test

import (
	"context"
	"fmt"

	"github.com/inful/base/lifecycle"
)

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
