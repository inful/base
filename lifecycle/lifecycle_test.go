// SPDX-License-Identifier: GPL-3.0-or-later

package lifecycle

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/inful/base/internal/testutil"
)

func TestSignalContextCancelsOnInterrupt(t *testing.T) {
	ctx, stop := SignalContext(context.Background())
	defer stop()

	testutil.SendInterrupt(t)

	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("the context was not cancelled by SIGINT")
	}
}

func TestShutdownRunsTheFunctionsInReverseOrder(t *testing.T) {
	var mu sync.Mutex
	var order []int

	fns := []func(context.Context) error{}
	for i := 1; i <= 3; i++ {
		i := i
		fns = append(fns, func(context.Context) error {
			mu.Lock()
			defer mu.Unlock()
			order = append(order, i)
			return nil
		})
	}

	if err := shutdown(context.Background(), fns...); err != nil {
		t.Fatalf("shutdown: %v", err)
	}

	want := []int{3, 2, 1}
	if len(order) != len(want) {
		t.Fatalf("called %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("called %v, want %v", order, want)
		}
	}
}

func TestShutdownRunsEveryFunctionAndJoinsTheErrors(t *testing.T) {
	first := errors.New("first failed")
	second := errors.New("second failed")

	called := 0
	err := shutdown(context.Background(),
		func(context.Context) error { called++; return first },
		func(context.Context) error { called++; return second },
	)

	if called != 2 {
		t.Errorf("called %d functions, want 2: a failure must not stop the shutdown", called)
	}
	if !errors.Is(err, first) || !errors.Is(err, second) {
		t.Errorf("shutdown error = %v, want it to carry both errors", err)
	}
}

// TestRunStopsWhenTheDeadlineIsSpent covers the shutdown when there is no
// time left for the grace period or for the last wait.
func TestRunStopsWhenTheDeadlineIsSpent(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	release := make(chan struct{})
	defer close(release)
	started := make(chan struct{})
	go func() {
		<-started
		cancel()
	}()

	err := Run(ctx, App{
		StopTimeout:     time.Millisecond,
		ShutdownTimeout: time.Millisecond,
		Runners: []Runner{{
			Name: "stuck",
			Run: func(context.Context) error {
				close(started)
				<-release
				return nil
			},
		}},
	})
	if err == nil {
		t.Error("Run = nil, want it to report the runner that did not stop")
	}
}

// TestShutdownStopsAtAPanickingFunction holds the promise of the doc of
// the shutdown helper: a function that panics stops the shutdown, and the
// ones after it are not called.
//
// A recover in the shutdown would make it go on past a broken Stop
// function, and no test would notice.
func TestShutdownStopsAtAPanickingFunction(t *testing.T) {
	var order []string

	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Error("the panic did not come out of the shutdown")
			}
		}()
		_ = shutdown(context.Background(),
			func(context.Context) error { order = append(order, "first"); return nil },
			func(context.Context) error { order = append(order, "second"); panic("the stop exploded") },
			func(context.Context) error { order = append(order, "third"); return nil },
		)
	}()

	// The functions run in the reverse order: the third one runs first,
	// the panic stops the shutdown, and the first one never runs.
	want := []string{"third", "second"}
	if len(order) != len(want) {
		t.Fatalf("called %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("called %v, want %v", order, want)
		}
	}
}

// TestRunLeavesRoomForTheHardStopWhenTheDeadlineIsShort covers the case
// where the grace period would take the whole deadline: the Stop
// functions would get an expired context and the last wait no time at
// all, and a clean shutdown would be reported as a failure.
//
// The grace period is at most half of the deadline, so the other half is
// there for the hard stop.
func TestRunLeavesRoomForTheHardStopWhenTheDeadlineIsShort(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		<-started
		cancel()
	}()

	err := Run(ctx, App{
		StopTimeout:     300 * time.Millisecond,
		ShutdownTimeout: 300 * time.Millisecond,
		Runners: []Runner{{
			Name: "stuck",
			Run: func(context.Context) error {
				close(started)
				<-release // the context is ignored on purpose
				// The runner needs a moment to close up after its Stop
				// released it.
				time.Sleep(20 * time.Millisecond)
				return nil
			},
			Stop: func(context.Context) error {
				close(release)
				return nil
			},
		}},
	})
	if err != nil {
		t.Errorf("Run = %v, want nil: the hard stop released the runner", err)
	}
}

// TestRunReportsARunnerThatNeverStopsWhenTheStopFunctionsTakeTheWhole
// Deadline covers the last wait when there is no time left: the Stop
// function took the whole deadline, and the runner that never stopped is
// reported right away.
func TestRunReportsARunnerThatNeverStopsWhenTheStopFunctionsTakeTheWholeDeadline(t *testing.T) {
	release := make(chan struct{})
	defer close(release)

	started := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		<-started
		cancel()
	}()

	err := Run(ctx, App{
		StopTimeout:     50 * time.Millisecond,
		ShutdownTimeout: 200 * time.Millisecond,
		Runners: []Runner{{
			Name: "stuck",
			Run: func(context.Context) error {
				close(started)
				<-release // the context is ignored on purpose
				return nil
			},
			// The Stop function takes the whole deadline.
			Stop: func(ctx context.Context) error {
				<-ctx.Done()
				return ctx.Err()
			},
		}},
	})
	if err == nil {
		t.Error("Run = nil, want it to report the runner that did not stop")
	}
}

func TestRunReturnsWhenTheContextIsCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, App{
			Runners: []Runner{{
				Name: "waiter",
				Run: func(ctx context.Context) error {
					close(started)
					<-ctx.Done()
					return ctx.Err()
				},
			}},
		})
	}()

	<-started
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run = %v, want nil: a cancellation is not a failure", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after the context was cancelled")
	}
}

func TestRunStopsTheRunnersInReverseOrder(t *testing.T) {
	var mu sync.Mutex
	var order []string

	var started sync.WaitGroup
	started.Add(3)

	app := App{
		Runners: []Runner{
			{Name: "first"},
			{Name: "second"},
			{Name: "third"},
		},
	}
	for i := range app.Runners {
		name := app.Runners[i].Name
		app.Runners[i].Run = func(ctx context.Context) error {
			started.Done()
			<-ctx.Done()
			return ctx.Err()
		}
		app.Runners[i].Stop = func(context.Context) error {
			mu.Lock()
			defer mu.Unlock()
			order = append(order, name)
			return nil
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// The runners are cancelled only once all of them are running, so the
	// test does not depend on a sleep.
	go func() {
		started.Wait()
		cancel()
	}()

	if err := Run(ctx, app); err != nil {
		t.Fatalf("Run: %v", err)
	}

	want := []string{"third", "second", "first"}
	if len(order) != len(want) {
		t.Fatalf("stopped %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("stopped %v, want %v", order, want)
		}
	}
}

func TestRunCancelsTheOtherRunnersWhenOneFails(t *testing.T) {
	failure := errors.New("the runner failed")

	stopped := make(chan struct{})
	err := Run(context.Background(), App{
		Runners: []Runner{
			{
				Name: "failing",
				Run:  func(context.Context) error { return failure },
			},
			{
				Name: "waiting",
				Run: func(ctx context.Context) error {
					<-ctx.Done()
					close(stopped)
					return ctx.Err()
				},
			},
		},
	})

	if !errors.Is(err, failure) {
		t.Errorf("Run = %v, want it to carry the failure", err)
	}
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("the other runner was not cancelled after a failure")
	}
}

// TestRunReportsAFailureWhenAnotherRunnerNeverStops covers the case
// where the reason for the failure would be lost. The group only gives
// up its error when every runner has returned, and a runner that never
// stops means that never happens.
func TestRunReportsAFailureWhenAnotherRunnerNeverStops(t *testing.T) {
	release := make(chan struct{})
	defer close(release)

	failure := errors.New("the database is down")
	err := Run(context.Background(), App{
		StopTimeout:     50 * time.Millisecond,
		ShutdownTimeout: 200 * time.Millisecond,
		Runners: []Runner{
			{
				Name: "bad",
				Run:  func(context.Context) error { return failure },
			},
			{
				Name: "stuck",
				Run: func(context.Context) error {
					<-release
					return nil
				},
				// The Stop function does not unblock the runner.
				Stop: func(context.Context) error { return nil },
			},
		},
	})
	if err == nil {
		t.Fatal("Run = nil, want the failure of the runner")
	}
	if !errors.Is(err, failure) {
		t.Errorf("Run = %v, want it to carry the failure", err)
	}
}

// TestRunReturnsStraightAwayWithoutRunners holds the last line of the
// doc of Run: with no runners Run returns straight away.
//
// A tool that waits for a context that never ends hangs, and no test
// would notice.
func TestRunReturnsStraightAwayWithoutRunners(t *testing.T) {
	done := make(chan error, 1)
	go func() { done <- Run(context.Background(), App{}) }()

	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run = %v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return: it waits for a context that never ends")
	}
}

func TestRunNamesTheFailingRunner(t *testing.T) {
	err := Run(context.Background(), App{
		Runners: []Runner{{
			Name: "poller",
			Run:  func(context.Context) error { return errors.New("boom") },
		}},
	})
	if err == nil {
		t.Fatal("Run = nil, want the failure")
	}
	if got := err.Error(); !strings.Contains(got, "poller") {
		t.Errorf("Run error = %q, want it to name the runner", got)
	}
}

func TestRunStopsARunnerThatHasNoRun(t *testing.T) {
	stopped := false
	err := Run(context.Background(), App{
		Runners: []Runner{{
			Name: "database",
			Stop: func(context.Context) error { stopped = true; return nil },
		}},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !stopped {
		t.Error("the runner was not stopped")
	}
}

// TestRunStopsARunnerThatIgnoresItsContext is the case a context cannot
// fix: the runner never looks at it. Its Stop closes the thing it is
// blocked on, and that is what ends it.
//
// The shutdown is clean: the hard stop is the designed way to end a runner
// that ignored its context, so using it is not a failure.
func TestRunStopsARunnerThatIgnoresItsContext(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{})
	stopped := make(chan struct{})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		<-started
		cancel()
	}()

	err := Run(ctx, App{
		StopTimeout:     50 * time.Millisecond,
		ShutdownTimeout: time.Second,
		Runners: []Runner{{
			Name: "stuck",
			Run: func(context.Context) error {
				close(started)
				<-release // the context is ignored on purpose
				close(stopped)
				return nil
			},
			Stop: func(context.Context) error {
				close(release)
				return nil
			},
		}},
	})

	if err != nil {
		t.Errorf("Run = %v, want nil: the hard stop released the runner", err)
	}
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("the runner was not stopped")
	}
}

// TestRunNeedsACancellableContext pins the rule in the doc of Run: the
// runners are asked to stop when the context is done, so a context that
// is never done never asks them, and the phase that stops the hard way
// is never reached.
//
// The test waits for the runner to be running and then checks that Run has
// not returned. It does not wait for a fixed time and hope.
func TestRunNeedsACancellableContext(t *testing.T) {
	release := make(chan struct{})
	defer close(release)

	running := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- Run(context.Background(), App{
			StopTimeout: 10 * time.Millisecond,
			Runners: []Runner{{
				Name: "stuck",
				Run: func(context.Context) error {
					close(running)
					<-release
					return nil
				},
			}},
		})
	}()

	<-running
	// The runner is running and the context is never done, so the grace
	// period has not started and Run is still waiting.
	select {
	case err := <-done:
		t.Fatalf("Run returned (%v) even though the context was never cancelled", err)
	case <-time.After(100 * time.Millisecond):
	}
}

// TestRunKeepsTheFailureOfAStopFunctionThatFailsWithACancellation holds
// the promise of the doc of Run: the error of a Stop function that fails
// with a cancellation is a failure, and it does not look like the
// shutdown.
func TestRunKeepsTheFailureOfAStopFunctionThatFailsWithACancellation(t *testing.T) {
	err := Run(context.Background(), App{
		StopTimeout:     50 * time.Millisecond,
		ShutdownTimeout: time.Second,
		Runners: []Runner{{
			Name: "stuck",
			Run:  func(context.Context) error { return nil },
			Stop: func(context.Context) error { return context.Canceled },
		}},
	})
	if err == nil {
		t.Fatal("Run = nil, want the failure of the stop function")
	}
	if errors.Is(err, context.Canceled) {
		t.Errorf("Run error = %q, want it not to look like the shutdown", err)
	}
}

// codedError is an error that carries the exit code of the process. It is
// the shape the lifecycle looks for: the code of the tool is kept, even
// when the error holds a cancellation.
type codedError struct {
	code int
	err  error
}

func (e *codedError) Error() string { return e.err.Error() }

func (e *codedError) Unwrap() error { return e.err }

func (e *codedError) ExitCode() int { return e.code }

// TestTheCodeOfACodedStopFunctionSurvivesACancellationOfItsOwn holds the
// promise of the doc of Run: the error of a Stop function that carries a
// code keeps it, even when a Stop function next to it fails with a
// cancellation of its own.
func TestTheCodeOfACodedStopFunctionSurvivesACancellationOfItsOwn(t *testing.T) {
	err := Run(context.Background(), App{
		StopTimeout:     50 * time.Millisecond,
		ShutdownTimeout: time.Second,
		Runners: []Runner{
			{
				Name: "auth",
				Run:  func(context.Context) error { return nil },
				Stop: func(context.Context) error {
					return &codedError{code: 3, err: errors.New("the token was refused")}
				},
			},
			{
				Name: "worker",
				Run:  func(context.Context) error { return nil },
				Stop: func(context.Context) error { return context.Canceled },
			},
		},
	})
	if err == nil {
		t.Fatal("Run = nil, want the failure of the stop functions")
	}

	var coded *codedError
	if !errors.As(err, &coded) {
		t.Fatalf("the error %q does not carry the code of the tool", err)
	}
	if coded.code != 3 {
		t.Errorf("the code is %d, want %d", coded.code, 3)
	}
}

// TestTheCodeOfARunnerThatFailsWithACancellationSurvives holds the same
// promise for the runner path: the code of the tool wins over the
// cancellation it holds.
func TestTheCodeOfARunnerThatFailsWithACancellationSurvives(t *testing.T) {
	err := Run(context.Background(), App{
		Runners: []Runner{{
			Name: "auth",
			Run: func(context.Context) error {
				return &codedError{
					code: 3,
					err:  fmt.Errorf("the token was refused: %w", context.Canceled),
				}
			},
		}},
	})
	if err == nil {
		t.Fatal("Run = nil, want the failure of the runner")
	}

	var coded *codedError
	if !errors.As(err, &coded) {
		t.Fatalf("the error %q does not carry the code of the tool", err)
	}
	if coded.code != 3 {
		t.Errorf("the code is %d, want %d", coded.code, 3)
	}
}

// TestTheSecondInterruptEndsTheProcess holds the promise of the doc of
// SignalContext: the first signal asks the process to stop, and the second
// one ends it. A shutdown can hang, and the operator has to be able to end
// it.
//
// The test runs itself in a child process: the second interrupt would end
// the test process otherwise.
func TestTheSecondInterruptEndsTheProcess(t *testing.T) {
	const (
		childEnv     = "BASE_TEST_SECOND_INTERRUPT"
		survivedCode = 3
		noSignalCode = 4
	)

	if os.Getenv(childEnv) == "1" {
		runTheSecondInterrupt(survivedCode, noSignalCode)
		return
	}

	cmd := exec.Command(os.Args[0], "-test.run=TestTheSecondInterruptEndsTheProcess")
	cmd.Env = append(os.Environ(), childEnv+"=1")

	err := cmd.Run()

	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("the child ended with %v, want it killed by the second interrupt", err)
	}
	switch exitErr.ExitCode() {
	case survivedCode:
		t.Fatal("the child survived the second interrupt")
	case noSignalCode:
		t.Skip("this platform cannot send an interrupt to itself")
	}
}

// runTheSecondInterrupt sends two interrupts to the process and ends with a
// code that says what happened.
func runTheSecondInterrupt(survivedCode, noSignalCode int) {
	ctx, stop := SignalContext(context.Background())

	// The process ends here, so the handler is released on the way out.
	exit := func(code int) {
		stop()
		os.Exit(code)
	}

	p, err := os.FindProcess(os.Getpid())
	if err != nil {
		exit(noSignalCode)
	}
	if err := p.Signal(os.Interrupt); err != nil {
		exit(noSignalCode)
	}

	// The first signal asks the process to stop.
	<-ctx.Done()

	// The second one must end the process.
	time.Sleep(200 * time.Millisecond)
	if err := p.Signal(os.Interrupt); err != nil {
		exit(noSignalCode)
	}

	// The process is still alive after the second interrupt.
	time.Sleep(2 * time.Second)
	exit(survivedCode)
}

// TestRunLogsTheErrorOfARunnerTheHardStopReleased covers the promise that
// a failure that arrives during the hard stop does not disappear: the
// runner was released, so the shutdown is clean, but the error it ended
// with is written at error level.
func TestRunLogsTheErrorOfARunnerTheHardStopReleased(t *testing.T) {
	var log bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&log, nil))

	release := make(chan struct{})
	started := make(chan struct{})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		<-started
		cancel()
	}()

	err := Run(ctx, App{
		Logger:          logger,
		StopTimeout:     50 * time.Millisecond,
		ShutdownTimeout: time.Second,
		Runners: []Runner{{
			Name: "stuck",
			Run: func(context.Context) error {
				close(started)
				<-release
				return errors.New("the server was closed")
			},
			Stop: func(context.Context) error {
				close(release)
				return nil
			},
		}},
	})
	if err != nil {
		t.Errorf("Run = %v, want nil: the hard stop released the runner", err)
	}
	if !strings.Contains(log.String(), "the server was closed") {
		t.Errorf("the log = %q, want the error of the runner", log.String())
	}
}

// TestRunReportsAFailureThatArrivesDuringTheHardStop covers a runner
// that fails for real while another runner is being stopped the hard
// way. The hard stop released the other runner, not this one, so the
// failure is a failure and it is reported.
func TestRunReportsAFailureThatArrivesDuringTheHardStop(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		<-started
		cancel()
	}()

	err := Run(ctx, App{
		StopTimeout:     50 * time.Millisecond,
		ShutdownTimeout: 300 * time.Millisecond,
		Runners: []Runner{
			{
				// This one is listed first, so its Stop is called last.
				// It fails while the other one is being stopped.
				Name: "failing",
				Run: func(context.Context) error {
					close(started)
					<-release
					return errors.New("the database is down")
				},
				Stop: func(ctx context.Context) error {
					<-ctx.Done()
					return ctx.Err()
				},
			},
			{
				Name: "stuck",
				Run: func(context.Context) error {
					<-release
					return nil
				},
				Stop: func(ctx context.Context) error {
					close(release)
					<-ctx.Done()
					return ctx.Err()
				},
			},
		},
	})
	if err == nil {
		t.Fatal("Run = nil, want the failure of the runner")
	}
	if got := err.Error(); !strings.Contains(got, "failing") {
		t.Errorf("Run error = %q, want it to name the runner that failed", got)
	}
}

// TestRunWaitsForARunnerThatNeedsAMomentAfterTheHardStop covers the
// wait after the hard stop: it is bounded by the deadline of the whole
// shutdown, not by the grace period that came before it.
//
// A runner that needs a moment to close up after its Stop released it
// must not be reported as one that never stopped.
func TestRunWaitsForARunnerThatNeedsAMomentAfterTheHardStop(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		<-started
		cancel()
	}()

	err := Run(ctx, App{
		StopTimeout:     50 * time.Millisecond,
		ShutdownTimeout: 5 * time.Second,
		Runners: []Runner{{
			Name: "slow",
			Run: func(context.Context) error {
				close(started)
				<-release
				// The runner needs a moment to close up.
				time.Sleep(300 * time.Millisecond)
				return nil
			},
			Stop: func(context.Context) error {
				close(release)
				return nil
			},
		}},
	})
	if err != nil {
		t.Errorf("Run = %v, want nil: the runner stopped in time", err)
	}
}

// TestRunDoesNotReportTheErrorOfARunnerTheHardStopReleased covers the
// branch where the hard stop released the runner and the runner ended
// with an error. The hard stop is the designed way to end a runner that
// ignored its context, so the error is the shutdown, not a failure.
//
// A server that is shut down this way says so: http.ErrServerClosed.
func TestRunDoesNotReportTheErrorOfARunnerTheHardStopReleased(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		<-started
		cancel()
	}()

	err := Run(ctx, App{
		StopTimeout:     50 * time.Millisecond,
		ShutdownTimeout: time.Second,
		Runners: []Runner{{
			Name: "stuck",
			Run: func(context.Context) error {
				close(started)
				<-release
				return errors.New("the server was closed")
			},
			Stop: func(context.Context) error {
				close(release)
				return nil
			},
		}},
	})
	if err != nil {
		t.Errorf("Run = %v, want nil: the hard stop released the runner", err)
	}
}

// TestRunReportsARunnerThatFailsWithACancellationOfItsOwn covers a
// runner that fails with a cancellation while the process is still
// running. The cancellation is the runner's own, not the shutdown, so it
// is a failure: it is reported and it stops the other runners.
func TestRunReportsARunnerThatFailsWithACancellationOfItsOwn(t *testing.T) {
	stopped := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- Run(context.Background(), App{
			StopTimeout:     50 * time.Millisecond,
			ShutdownTimeout: time.Second,
			Runners: []Runner{
				{
					Name: "canceler",
					Run:  func(context.Context) error { return context.Canceled },
				},
				{
					Name: "waiting",
					Run: func(ctx context.Context) error {
						<-ctx.Done()
						close(stopped)
						return ctx.Err()
					},
				},
			},
		})
	}()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Run = nil, want the failure of the runner")
		}
		if got := err.Error(); !strings.Contains(got, "canceler") {
			t.Errorf("Run error = %q, want it to name the runner", got)
		}
		if errors.Is(err, context.Canceled) {
			// The exit code of a cancellation is the exit code of a
			// clean stop, so a failure must not carry one.
			t.Errorf("Run error = %q, want it not to look like the shutdown", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return: the cancellation was taken for a shutdown")
	}

	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("the other runner was not stopped")
	}
}

// TestRunReportsARunnerThatDoesNotStopEvenAfterTheHardStop covers the
// last branch of the shutdown: the Stop function was called and the
// runner still did not return.
func TestRunReportsARunnerThatDoesNotStopEvenAfterTheHardStop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	started := make(chan struct{})
	go func() {
		<-started
		cancel()
	}()

	release := make(chan struct{})
	defer close(release)

	err := Run(ctx, App{
		StopTimeout:     20 * time.Millisecond,
		ShutdownTimeout: 50 * time.Millisecond,
		Runners: []Runner{{
			Name: "stuck",
			Run: func(context.Context) error {
				close(started)
				<-release
				return nil
			},
			// The Stop function does not unblock the runner.
			Stop: func(context.Context) error { return nil },
		}},
	})
	if err == nil {
		t.Error("Run = nil, want it to report the runner that did not stop")
	}
}

// TestRunKeepsTheGracePeriodForTheRunnersThatStopOnTheirOwn makes sure
// that a well behaved runner is not stopped the hard way: the grace
// period has to be long enough for it to return on its own.
func TestRunKeepsTheGracePeriodForTheRunnersThatStopOnTheirOwn(t *testing.T) {
	forced := make(chan struct{}, 1)
	started := make(chan struct{})
	returned := make(chan struct{})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		<-started
		cancel()
	}()

	err := Run(ctx, App{
		StopTimeout:     5 * time.Second,
		ShutdownTimeout: time.Second,
		Runners: []Runner{{
			Name: "polite",
			Run: func(ctx context.Context) error {
				close(started)
				<-ctx.Done()
				close(returned)
				return ctx.Err()
			},
			Stop: func(context.Context) error {
				// The Stop function is always called: it releases what the
				// runner holds. It was the hard stop only if the runner
				// was still blocked when it was called.
				select {
				case <-returned:
				default:
					forced <- struct{}{}
				}
				return nil
			},
		}},
	})

	if err != nil {
		t.Errorf("Run = %v, want nil: the runner stopped on its own", err)
	}
	select {
	case <-forced:
		t.Error("the runner was stopped the hard way even though it stopped on its own")
	default:
	}
}
