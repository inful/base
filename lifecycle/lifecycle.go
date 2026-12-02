// SPDX-License-Identifier: GPL-3.0-or-later

// Package lifecycle runs the long-running part of a process: it turns a
// signal into a context, supervises the pieces of work that run at the
// same time, and releases them in a defined order when the process is
// asked to stop.
//
// Every project in this family wrote its own version of this: ten copies
// of signal.NotifyContext and three different shutdown strategies, none of
// which agreed on when a failure should stop the process.
//
// A goroutine cannot be killed, so a runner cannot be forced to stop by
// cancelling its context. What a runner can be made to do is release the
// thing it is blocked on: a listener, a channel, a select. That is what
// the Stop function is for. The shutdown is therefore in two phases. The
// cancellation asks the runners to stop; the Stop functions make the ones
// that did not stop actually stop.
package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"slices"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sync/errgroup"
)

const (
	// defaultStopTimeout is how long the runners get to stop on their own
	// after the cancellation.
	defaultStopTimeout = 10 * time.Second
	// defaultShutdownTimeout is the deadline for the whole shutdown: the
	// grace period, the Stop functions and the last wait all share it.
	defaultShutdownTimeout = 20 * time.Second
)

// SignalContext returns a context that is cancelled when the process
// receives SIGINT or SIGTERM, and a function that stops the handler and
// releases the context.
//
// The first signal asks the process to stop. The handler is released then,
// so the second signal has its default effect and ends the process: a
// shutdown can hang, and the operator has to be able to end it.
//
// The returned function must be called, usually with defer.
func SignalContext(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)

	go func() {
		select {
		case <-signals:
			// The first signal asks the process to stop.
			cancel()
		case <-ctx.Done():
		}
		// The handler of this context is released, so the next signal
		// has its default effect and ends the process.
		//
		// Only this handler is released: signal.Reset would take the
		// handlers of every other context of the process with it, and
		// the signal would reach a context that is already done instead
		// of the one that is running.
		signal.Stop(signals)
	}()

	return ctx, func() {
		signal.Stop(signals)
		cancel()
	}
}

// coder is an error that carries the exit code of the process.
//
// The lifecycle does not know the type of the error, only the shape: an
// error that carries a code keeps it, even when it holds a cancellation.
// The code of the tool wins over the cancellation, because the tool said
// what kind of problem it is.
//
// The cli package has the error that carries the code. A tool with an
// error of its own gives it the same shape and its code is kept too.
type coder interface {
	ExitCode() int
}

// asFailure returns the error of a runner or a Stop function that failed.
//
// A failure that holds a cancellation must not look like a clean stop: the
// exit code of a cancellation is the exit code of a clean stop. The reason
// stays in the text, not in the chain of causes, so the failure is a
// failure.
//
// An error that carries the code of the tool keeps its chain: the code is
// found in the chain, and it wins over the cancellation.
func asFailure(err error) error {
	if !errors.Is(err, context.Canceled) {
		return err
	}
	var coded coder
	if errors.As(err, &coded) {
		return err
	}
	return errors.New("a cancellation of its own: " + err.Error())
}

// shutdown calls the functions in reverse order, under one deadline.
//
// Every function is called even when an earlier one returns an error; the
// errors are joined. A function that panics stops the shutdown: the rest
// are not called.
//
// The deadline comes from ctx, so pass a context that is not already
// cancelled: a cancelled context has no time left in it.
func shutdown(ctx context.Context, fns ...func(context.Context) error) error {
	var errs []error
	for _, fn := range slices.Backward(fns) {
		if err := fn(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Runner is one long-running unit of work.
type Runner struct {
	// Name identifies the runner in the logs and in the error it produces.
	Name string
	// Run blocks until the runner is stopped. It should return when the
	// context is done, and it must not wait for its own Stop.
	//
	// A runner that was closed on purpose returns nil: the hard stop
	// writes the error of a runner that ends with one at error level.
	Run func(context.Context) error
	// Stop releases what the runner holds and unblocks Run.
	//
	// Stop is called once, in reverse order, after the runners have had
	// their grace period. It must be safe to call while Run is executing,
	// and it must unblock Run: that is what makes a runner that ignores
	// its context stoppable. Closing the listener a server is blocked on
	// is the shape of it.
	//
	// It is called even for a runner that stopped on its own, where it
	// releases what the runner holds.
	//
	// A runner with no Run only has a Stop: it holds something that has
	// to be released and it runs nothing.
	Stop func(context.Context) error
}

// App is a long-running service.
type App struct {
	// Logger reports what the runners do. A nil logger means slog.Default.
	Logger *slog.Logger
	// Runners are the units of work that run at the same time.
	Runners []Runner
	// StopTimeout is how long the runners get to stop on their own after
	// the cancellation, before they are stopped the hard way. It never
	// goes past half of the shutdown deadline: the other half is for the
	// hard stop. The default is 10 seconds.
	StopTimeout time.Duration
	// ShutdownTimeout is the deadline for the whole shutdown: the grace
	// period, the Stop functions and the last wait all share it, so the
	// shutdown takes at most this long, unless a Stop function ignores the
	// context it is given. The default is 20 seconds.
	ShutdownTimeout time.Duration
}

// Run runs the runners until ctx is done, the process is interrupted, or a
// runner fails.
//
// The runners start at the same time. The first runner that fails cancels
// the others and is reported with its name; the app decides what to exit
// with. The runners that were cancelled get to close up shop properly.
// The failure is reported even when another runner never stops.
//
// The order of the runners is the order they start in, so the Stop
// functions run from the last runner to the first. Put what has to stop
// first at the end of the list.
//
// The shutdown is in two phases. The cancellation asks the runners to
// stop. They get at most StopTimeout to do it on their own. The ones that
// did not are stopped the hard way: their Stop function is called, which
// closes whatever they were blocked on. A runner that had to be stopped
// this way is reported, because a process that could not shut itself down
// cleanly is not a process that shut down cleanly.
//
// The whole shutdown shares one deadline, ShutdownTimeout. The phases do
// not add up to more than that, so a container that gives the process
// thirty seconds to stop has room for it. The grace period is at most half
// of it, so the hard stop always has room. A Stop function that ignores
// the context it is given holds the shutdown for as long as it likes.
//
// The context must be cancellable. Nothing happens until it is done: the
// runners are asked to stop when the process is interrupted or when one of
// them fails, and a context that is never cancelled never asks.
//
// The goroutine that waits for the runners stays for as long as they do,
// so a runner that never stops leaves it behind. That is harmless for a
// tool that exits, and a leak for a long-lived process that restarts a
// runner.
//
// A cancellation is not a failure: Run returns nil when the context was
// cancelled. A runner that fails with a cancellation of its own, while the
// process is still running, is a failure: it is reported and it stops the
// other runners. Its error does not carry the cancellation, because the
// exit code of a cancellation is the exit code of a clean stop. An error
// that carries the code of the tool keeps its chain, and the code wins
// over the cancellation: the tool said what kind of problem it is. Any
// other error is returned with the name of the runner that produced it.
//
// A runner that the hard stop released is a clean shutdown: the error it
// ends with is the shutdown, not a failure. It is written to the log at
// error level, so a failure that arrives during the hard stop does not
// disappear. A runner whose Stop function was not called keeps its
// failure.
//
// The error of a Stop function that fails with a cancellation is a
// failure too: the work in flight is not released. It keeps the reason in
// the text, not in the chain of causes, so it does not look like the
// shutdown.
//
// The conversion happens per Stop function, so the code of one of them is
// not thrown away with the cancellation of another: an error that carries
// the code of the tool keeps its chain, and the code wins over the
// cancellation.
//
// With no runners Run returns straight away.
func Run(ctx context.Context, app App) error {
	logger := app.Logger
	if logger == nil {
		logger = slog.Default()
	}

	// released tells each runner that its own Stop function has been
	// called. An error that arrives after that is the shutdown, not a
	// failure: the runner was released by the hard stop, and the hard
	// stop is the designed way to end a runner that ignored its context.
	// A runner whose Stop was not called keeps its failure.
	released := make([]atomic.Bool, len(app.Runners))

	// The group only gives up its error when every runner has returned.
	// A runner that failed next to one that never stops would lose its
	// error, so the failures are collected here as well. The channel has
	// room for every runner, so a failure never waits for a reader.
	failures := make(chan error, len(app.Runners))

	group, groupCtx := errgroup.WithContext(ctx)
	for i := range app.Runners {
		runner := app.Runners[i]
		if runner.Run == nil {
			continue
		}
		group.Go(func() error {
			logger.Debug("runner started", slog.String("runner", runner.Name))
			err := runner.Run(groupCtx)
			logger.Debug("runner stopped", slog.String("runner", runner.Name))
			// A cancellation is not a failure, but only when the process is
			// really stopping. A runner that fails with a cancellation of
			// its own is a failure: it is reported and it stops the other
			// runners.
			cancelled := errors.Is(err, context.Canceled) && ctx.Err() != nil
			if err != nil && !cancelled {
				if released[i].Load() {
					// The hard stop released this runner. Its error is
					// the shutdown, not a failure, so the process
					// exits with the code of a clean stop.
					//
					// The error is written at error level: a failure
					// that arrives during the hard stop must not
					// disappear. A runner that was closed on purpose
					// ends with nil and writes nothing.
					logger.Error("the hard stop released the runner, and it ended with an error",
						slog.String("runner", runner.Name),
						slog.String("error", err.Error()))
					return nil
				}
				failure := fmt.Errorf("runner %q: %w", runner.Name, asFailure(err))
				failures <- failure
				return failure
			}
			return nil
		})
	}

	done := make(chan error, 1)
	go func() { done <- group.Wait() }()

	// The grace period starts when the runners are asked to stop: the
	// process was interrupted, a runner failed, or they all finished. It
	// must not start when Run is called, or a service that runs for days
	// would be stopped the hard way ten seconds after it started.
	<-groupCtx.Done()

	return shutdownRunners(ctx, app, logger, done, failures, released)
}

// shutdownRunners stops the runners and releases what they hold.
//
// It is in two phases. The cancellation asks the runners to stop, and
// they get a grace period to do it on their own. The ones that did not are
// stopped the hard way: their Stop function is called, which closes
// whatever they were blocked on.
//
// The whole shutdown shares one deadline. The phases do not add up to more
// than that.
func shutdownRunners(ctx context.Context, app App, logger *slog.Logger, done <-chan error, failures <-chan error, released []atomic.Bool) error {
	stopTimeout := app.StopTimeout
	if stopTimeout <= 0 {
		stopTimeout = defaultStopTimeout
	}
	shutdownTimeout := app.ShutdownTimeout
	if shutdownTimeout <= 0 {
		shutdownTimeout = defaultShutdownTimeout
	}

	deadline := time.Now().Add(shutdownTimeout)

	// First phase: the cancellation asks the runners to stop, and they get
	// a grace period to do it on their own.
	//
	// The grace period is at most half of the deadline: the hard stop and
	// the last wait share the other half. A grace period that takes the
	// whole deadline leaves the Stop functions with an expired context and
	// the last wait with no time at all, and a clean shutdown is reported
	// as a failure.
	grace := until(deadline, min(stopTimeout, shutdownTimeout/2))
	runErr, stopped := wait(done, grace)

	if !stopped {
		logger.Error("the runners did not stop in time, stopping them the hard way",
			slog.Duration("timeout", grace))
	}

	// Second phase: the Stop functions close what the runners are blocked
	// on. For the runners that did stop, this releases what they hold.
	//
	// The deadline must not come from the context that was just cancelled:
	// it would have expired before the first call.
	shutdownCtx, stop := context.WithDeadline(context.WithoutCancel(ctx), deadline)
	defer stop()

	stops := make([]func(context.Context) error, 0, len(app.Runners))
	for i := range app.Runners {
		runner := app.Runners[i]
		if runner.Stop == nil {
			continue
		}
		flag := &released[i]
		stops = append(stops, func(ctx context.Context) error {
			// The Stop function of this runner is about to be called. A
			// runner that ends because of it is the shutdown, not a
			// failure.
			flag.Store(true)
			err := runner.Stop(ctx)
			if err == nil {
				return nil
			}
			return fmt.Errorf("the stop function of runner %q failed: %w", runner.Name, asFailure(err))
		})
	}
	stopErr := shutdown(shutdownCtx, stops...)

	// The runners that were stuck had their Stop called; give them the
	// chance to return now.
	//
	// The wait is bounded by the deadline of the whole shutdown, not by
	// the grace period that came before it: a runner that needs a moment
	// to close up after its Stop released it is not one that never
	// stopped.
	var forced error
	if !stopped {
		if err, ok := wait(done, until(deadline, shutdownTimeout)); ok {
			runErr = err
		} else {
			logger.Error("the runners did not stop even after they were stopped the hard way")
			forced = fmt.Errorf("the runners did not stop within %s", shutdownTimeout)
		}
	}

	// A runner that failed is reported even when another runner never
	// stops: the group only gives up its error when every runner has
	// returned, and that never happens when one of them is stuck.
	//
	// The failure comes first in the join, so its exit code is the one
	// the process uses.
	if runErr == nil {
		select {
		case runErr = <-failures:
		default:
		}
	}

	return errors.Join(runErr, stopErr, forced)
}

// until returns how much of the deadline is left, at most the limit.
func until(deadline time.Time, limit time.Duration) time.Duration {
	left := time.Until(deadline)
	if left <= 0 {
		return 0
	}
	if left < limit {
		return left
	}
	return limit
}

// wait waits for the runners to return, up to the timeout. It reports
// whether they returned.
func wait(done <-chan error, timeout time.Duration) (error, bool) {
	// The runners may already be done. That is the answer, and it does
	// not depend on the clock: with no time left the timer and the
	// runners would race for it.
	select {
	case err := <-done:
		return err, true
	default:
	}
	if timeout <= 0 {
		return nil, false
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case err := <-done:
		return err, true
	case <-timer.C:
		return nil, false
	}
}
