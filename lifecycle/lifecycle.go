// Package lifecycle runs the long-running part of a process: it turns a
// signal into a context, supervises the pieces of work that run at the
// same time, and releases them in a defined order when the process is
// asked to stop.
//
// Every project in this family wrote its own version of this: ten copies
// of signal.NotifyContext and three different shutdown strategies, none of
// which agreed on when a failure should stop the process.
package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"golang.org/x/sync/errgroup"
)

// defaultShutdownTimeout bounds a shutdown that does not say how long it
// may take.
const defaultShutdownTimeout = 30 * time.Second

// SignalContext returns a context that is cancelled when the process
// receives SIGINT or SIGTERM, and a function that stops the handler and
// releases the context.
//
// The returned function must be called, usually with defer. The signal
// handler stays registered until it is.
func SignalContext(parent context.Context) (context.Context, context.CancelFunc) {
	return signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
}

// Shutdown calls the functions in reverse order, under one deadline.
//
// Every function is called even when an earlier one returns an error; the
// errors are joined. A function that panics stops the shutdown: the rest
// are not called.
//
// The deadline comes from ctx, so pass a context that is not already
// cancelled: a cancelled context has no time left in it.
func Shutdown(ctx context.Context, fns ...func(context.Context) error) error {
	var errs []error
	for i := len(fns) - 1; i >= 0; i-- {
		if fns[i] == nil {
			continue
		}
		if err := fns[i](ctx); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Runner is one long-running unit of work.
type Runner struct {
	// Name identifies the runner in the logs and in the error it produces.
	Name string
	// Run blocks until ctx is done or the runner fails. A runner that
	// returns nil has nothing left to do. A nil Run means the runner only
	// holds resources that have to be released.
	Run func(context.Context) error
	// Close releases what the runner holds. It is called during the
	// shutdown, after every runner has stopped. It may be nil.
	Close func(context.Context) error
}

// App is a long-running service.
type App struct {
	// Logger reports what the runners do. A nil logger means slog.Default.
	Logger *slog.Logger
	// Runners are the units of work that run at the same time.
	Runners []Runner
	// ShutdownTimeout bounds the whole shutdown. The default is 30 seconds.
	ShutdownTimeout time.Duration
}

// Run runs the runners until ctx is done, the process is interrupted, or a
// runner fails.
//
// The runners start at the same time. The first runner that fails cancels
// the others. Run then waits for all of them to return, and calls the Close
// function of each runner in reverse order under one deadline.
//
// The order of the runners is the order they start in, so the Close
// functions run from the last runner to the first. Put what has to stop
// first at the end of the list.
//
// A runner must return when the context is done. It must not wait for its
// own Close: the Close functions run after every runner has returned, and a
// runner that waits for them waits forever.
//
// The deadline bounds the Close functions only. A runner that ignores its
// context holds the shutdown for as long as it likes.
//
// The first failure is the one that is reported. The errors of the runners
// that failed after it are not.
//
// A cancellation is not a failure: Run returns nil when the context was
// cancelled. Any other error is returned with the name of the runner that
// produced it.
//
// With no runners Run returns straight away.
func Run(ctx context.Context, app App) error {
	logger := app.Logger
	if logger == nil {
		logger = slog.Default()
	}

	group, groupCtx := errgroup.WithContext(ctx)
	for _, runner := range app.Runners {
		if runner.Run == nil {
			continue
		}
		group.Go(func() error {
			logger.Debug("runner started", slog.String("runner", runner.Name))
			err := runner.Run(groupCtx)
			logger.Debug("runner stopped", slog.String("runner", runner.Name))
			if err != nil && !errors.Is(err, context.Canceled) {
				return fmt.Errorf("runner %q: %w", runner.Name, err)
			}
			return nil
		})
	}

	runErr := group.Wait()

	timeout := app.ShutdownTimeout
	if timeout <= 0 {
		timeout = defaultShutdownTimeout
	}
	// The deadline must not come from the context that was just cancelled:
	// it would have expired before the first call.
	shutdownCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer stop()

	closers := make([]func(context.Context) error, 0, len(app.Runners))
	for _, runner := range app.Runners {
		if runner.Close != nil {
			closers = append(closers, runner.Close)
		}
	}
	shutdownErr := Shutdown(shutdownCtx, closers...)

	return errors.Join(runErr, shutdownErr)
}
