package lifecycle

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestSignalContextCancelsOnInterrupt(t *testing.T) {
	ctx, stop := SignalContext(context.Background())
	defer stop()

	if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
		t.Fatalf("could not send SIGINT: %v", err)
	}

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

	if err := Shutdown(context.Background(), fns...); err != nil {
		t.Fatalf("Shutdown: %v", err)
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
	err := Shutdown(context.Background(),
		func(context.Context) error { called++; return first },
		func(context.Context) error { called++; return second },
	)

	if called != 2 {
		t.Errorf("called %d functions, want 2: a failure must not stop the shutdown", called)
	}
	if !errors.Is(err, first) || !errors.Is(err, second) {
		t.Errorf("Shutdown error = %v, want it to carry both errors", err)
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

func TestRunClosesTheRunnersInReverseOrder(t *testing.T) {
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
		app.Runners[i].Close = func(context.Context) error {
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
		t.Fatalf("closed %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("closed %v, want %v", order, want)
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

func TestRunClosesARunnerThatHasNoRun(t *testing.T) {
	closed := false
	err := Run(context.Background(), App{
		Runners: []Runner{{
			Name:  "database",
			Close: func(context.Context) error { closed = true; return nil },
		}},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !closed {
		t.Error("the runner was not closed")
	}
}
