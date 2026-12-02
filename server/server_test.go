// SPDX-License-Identifier: GPL-3.0-or-later

package server

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"
)

// newTestServer returns a server that serves handler on a free port.
func newTestServer(t *testing.T, handler http.Handler) *Server {
	t.Helper()
	srv, err := New(slog.New(slog.NewTextHandler(io.Discard, nil)), "127.0.0.1:0", handler, Options{})
	if err != nil {
		t.Fatalf("could not create the server: %v", err)
	}
	t.Cleanup(func() {
		if err := srv.Stop(context.Background()); err != nil {
			t.Errorf("stop: %v", err)
		}
	})
	return srv
}

func TestNewFailsWhenTheAddressIsTaken(t *testing.T) {
	first := newTestServer(t, http.NotFoundHandler())

	_, err := New(nil, first.Addr(), http.NotFoundHandler(), Options{})
	if err == nil {
		t.Fatal("the second server took the address of the first one")
	}
}

func TestRunServesTheRequests(t *testing.T) {
	srv := newTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "hello")
	}))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()

	resp, err := http.Get("http://" + srv.Addr() + "/")
	if err != nil {
		t.Fatalf("the request: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("the answer: %v", err)
	}
	if string(body) != "hello" {
		t.Fatalf("the answer is %q, want %q", body, "hello")
	}
}

func TestRunReturnsNothingWhenTheContextIsDone(t *testing.T) {
	srv := newTestServer(t, http.NotFoundHandler())

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()

	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the server did not stop when the context was done")
	}
}

func TestRunReturnsNothingWhenTheServerIsStopped(t *testing.T) {
	srv := newTestServer(t, http.NotFoundHandler())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()

	if err := srv.Stop(context.Background()); err != nil {
		t.Fatalf("stop: %v", err)
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the server did not stop when it was stopped")
	}
}

func TestStopIsSafeToCallTwice(t *testing.T) {
	srv := newTestServer(t, http.NotFoundHandler())

	if err := srv.Stop(context.Background()); err != nil {
		t.Fatalf("the first stop: %v", err)
	}
	if err := srv.Stop(context.Background()); err != nil {
		t.Fatalf("the second stop: %v", err)
	}
}

func TestTheRequestsAreChildrenOfTheContext(t *testing.T) {
	started := make(chan struct{})
	seen := make(chan context.Context, 1)

	srv := newTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Context()
		close(started)
		// The handler waits for the request to be cancelled.
		<-r.Context().Done()
	}))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() { _ = srv.Run(ctx) }()
	go func() {
		resp, err := http.Get("http://" + srv.Addr() + "/")
		if err == nil {
			_ = resp.Body.Close()
		}
	}()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the handler did not run")
	}

	cancel()

	var request context.Context
	select {
	case request = <-seen:
	case <-time.After(5 * time.Second):
		t.Fatal("the handler did not report its context")
	}

	select {
	case <-request.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the request was not cancelled with the context of the server")
	}
}

func TestTheTimeoutsAreTheDefaults(t *testing.T) {
	srv := newTestServer(t, http.NotFoundHandler())

	if srv.server.ReadTimeout != defaultReadTimeout {
		t.Errorf("the read timeout is %v, want %v", srv.server.ReadTimeout, defaultReadTimeout)
	}
	if srv.server.ReadHeaderTimeout != defaultReadHeaderTimeout {
		t.Errorf("the header timeout is %v, want %v", srv.server.ReadHeaderTimeout, defaultReadHeaderTimeout)
	}
	if srv.server.IdleTimeout != defaultIdleTimeout {
		t.Errorf("the idle timeout is %v, want %v", srv.server.IdleTimeout, defaultIdleTimeout)
	}
	if srv.server.WriteTimeout != 0 {
		t.Errorf("the write timeout is %v, want no timeout", srv.server.WriteTimeout)
	}
}

func TestTheOptionsSetTheTimeouts(t *testing.T) {
	srv, err := New(nil, "127.0.0.1:0", http.NotFoundHandler(), Options{
		ReadTimeout:       time.Second,
		ReadHeaderTimeout: 2 * time.Second,
		WriteTimeout:      3 * time.Second,
		IdleTimeout:       4 * time.Second,
		ShutdownTimeout:   5 * time.Second,
	})
	if err != nil {
		t.Fatalf("could not create the server: %v", err)
	}
	t.Cleanup(func() { _ = srv.Stop(context.Background()) })

	if srv.server.ReadTimeout != time.Second {
		t.Errorf("the read timeout is %v, want %v", srv.server.ReadTimeout, time.Second)
	}
	if srv.server.ReadHeaderTimeout != 2*time.Second {
		t.Errorf("the header timeout is %v, want %v", srv.server.ReadHeaderTimeout, 2*time.Second)
	}
	if srv.server.WriteTimeout != 3*time.Second {
		t.Errorf("the write timeout is %v, want %v", srv.server.WriteTimeout, 3*time.Second)
	}
	if srv.server.IdleTimeout != 4*time.Second {
		t.Errorf("the idle timeout is %v, want %v", srv.server.IdleTimeout, 4*time.Second)
	}
	if srv.shutdown != 5*time.Second {
		t.Errorf("the shutdown timeout is %v, want %v", srv.shutdown, 5*time.Second)
	}
}

func TestAddrIsTheAddressThatIsListenedOn(t *testing.T) {
	srv := newTestServer(t, http.NotFoundHandler())

	if srv.Addr() == "" {
		t.Fatal("the server has no address")
	}
}

func TestRunReportsTheErrorOfTheServer(t *testing.T) {
	srv := newTestServer(t, http.NotFoundHandler())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()

	// The listener is closed under the server's feet.
	if err := srv.listener.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("the server reported no error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the server did not stop")
	}
}

func TestStopReportsTheErrorOfACutOffShutdown(t *testing.T) {
	inFlight := make(chan struct{})
	release := make(chan struct{})
	srv := newTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(inFlight)
		<-release
	}))
	t.Cleanup(func() { close(release) })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() { _ = srv.Run(ctx) }()
	go func() {
		resp, err := http.Get("http://" + srv.Addr() + "/")
		if err == nil {
			_ = resp.Body.Close()
		}
	}()

	select {
	case <-inFlight:
	case <-time.After(5 * time.Second):
		t.Fatal("the request never reached the handler")
	}

	// The deadline is over before the shutdown starts, so the request in
	// flight cannot drain.
	stopCtx, stop := context.WithCancel(context.Background())
	stop()

	if err := srv.Stop(stopCtx); err == nil {
		t.Fatal("the stop reported no error")
	}
}

func TestTheServerSaysWhenItDoesNotShutDownCleanly(t *testing.T) {
	inFlight := make(chan struct{})
	release := make(chan struct{})
	logger, buf := testLogger()

	srv, err := New(logger, "127.0.0.1:0", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(inFlight)
		<-release
	}), Options{ShutdownTimeout: 10 * time.Millisecond})
	if err != nil {
		t.Fatalf("could not create the server: %v", err)
	}
	t.Cleanup(func() { close(release) })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() { _ = srv.Run(ctx) }()
	go func() {
		resp, err := http.Get("http://" + srv.Addr() + "/")
		if err == nil {
			_ = resp.Body.Close()
		}
	}()

	select {
	case <-inFlight:
	case <-time.After(5 * time.Second):
		t.Fatal("the request never reached the handler")
	}

	cancel()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(buf.String(), "did not finish in time") {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Errorf("the server did not say that the requests did not finish in time: %q", buf.String())
}

// TestTheServerSaysTheDrainIsNotAFailureOfTheProcess holds the promise of
// the warning of the drain: the requests in flight did not finish, but the
// shutdown itself is not a failure of the process.
func TestTheServerSaysTheDrainIsNotAFailureOfTheProcess(t *testing.T) {
	inFlight := make(chan struct{})
	release := make(chan struct{})
	logger, buf := testLogger()

	srv, err := New(logger, "127.0.0.1:0", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(inFlight)
		<-release
	}), Options{ShutdownTimeout: 10 * time.Millisecond})
	if err != nil {
		t.Fatalf("could not create the server: %v", err)
	}
	t.Cleanup(func() { close(release) })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() { _ = srv.Run(ctx) }()
	go func() {
		resp, err := http.Get("http://" + srv.Addr() + "/")
		if err == nil {
			_ = resp.Body.Close()
		}
	}()

	select {
	case <-inFlight:
	case <-time.After(5 * time.Second):
		t.Fatal("the request never reached the handler")
	}

	cancel()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(buf.String(), "did not finish in time") {
			if strings.Contains(buf.String(), "level=ERROR") {
				t.Errorf("the drain is written as an error of the process: %q", buf.String())
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Errorf("the server did not say that the requests did not finish in time: %q", buf.String())
}

// TestANegativeTimeoutIsTheDefault covers the rule of the timeouts: a
// value that is not positive is the default.
//
// net/http only sets a deadline when the timeout is positive, so a
// negative one turns the timeout off: the defence against a connection
// that opens and says nothing at all would be gone, without a word.
func TestANegativeTimeoutIsTheDefault(t *testing.T) {
	srv, err := New(nil, "127.0.0.1:0", http.NotFoundHandler(), Options{
		ReadTimeout:       -time.Second,
		ReadHeaderTimeout: -time.Second,
		IdleTimeout:       -time.Second,
		ShutdownTimeout:   -time.Second,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = srv.Stop(context.Background()) })

	if srv.server.ReadTimeout != defaultReadTimeout {
		t.Errorf("the read timeout is %v, want %v", srv.server.ReadTimeout, defaultReadTimeout)
	}
	if srv.server.ReadHeaderTimeout != defaultReadHeaderTimeout {
		t.Errorf("the header timeout is %v, want %v", srv.server.ReadHeaderTimeout, defaultReadHeaderTimeout)
	}
	if srv.server.IdleTimeout != defaultIdleTimeout {
		t.Errorf("the idle timeout is %v, want %v", srv.server.IdleTimeout, defaultIdleTimeout)
	}
	if srv.shutdown != defaultShutdownTimeout {
		t.Errorf("the shutdown timeout is %v, want %v", srv.shutdown, defaultShutdownTimeout)
	}
}

func TestNewRefusesAHandlerThatIsNotThere(t *testing.T) {
	_, err := New(nil, "127.0.0.1:0", nil, Options{})
	if err == nil {
		t.Fatal("the server took a handler that is not there")
	}
}

// TestNewRefusesAHandlerThatIsATypedNil covers the same mistake with a
// nil pointer in the handler: an interface that holds a nil pointer is
// not a nil interface, and the check has to look inside it.
func TestNewRefusesAHandlerThatIsATypedNil(t *testing.T) {
	var mux *http.ServeMux
	_, err := New(nil, "127.0.0.1:0", mux, Options{})
	if err == nil {
		t.Fatal("the server took a handler that is a nil pointer")
	}
	if !strings.Contains(err.Error(), "the handler is required") {
		t.Errorf("the error %q does not say what is wrong", err)
	}
}

func TestRunRefusesToRunTwice(t *testing.T) {
	srv := newTestServer(t, http.NotFoundHandler())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()

	// The first run is the one that serves.
	resp, err := http.Get("http://" + srv.Addr() + "/")
	if err != nil {
		t.Fatalf("the request: %v", err)
	}
	_ = resp.Body.Close()

	// The server is run again: it must not take the process down.
	second := make(chan error, 1)
	go func() { second <- srv.Run(ctx) }()

	select {
	case err := <-second:
		if err == nil {
			t.Fatal("the server ran a second time")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the second run did not end")
	}

	cancel()
	<-done
}
