// SPDX-License-Identifier: GPL-3.0-or-later

// Package server is the HTTP server of the family.
//
// The server takes an http.Handler: the router, the middleware and the
// handlers are the project's own. What the server adds is the part every
// service needs and no project should write again: the timeouts, the
// graceful shutdown, and the shape the lifecycle expects of a runner.
//
// A server is a lifecycle.Runner: Run serves the requests until the
// context is done, and Stop shuts the server down.
package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"reflect"
	"sync/atomic"
	"time"
)

// The defaults of the server. A timeout of zero means no timeout, so the
// one that is off by default is off on purpose.
const (
	// defaultReadTimeout is how long the whole request, headers and body,
	// may take to arrive.
	defaultReadTimeout = 15 * time.Second

	// defaultReadHeaderTimeout is how long the headers may take to
	// arrive. It is the defence against a connection that opens and
	// says nothing at all.
	defaultReadHeaderTimeout = 5 * time.Second

	// defaultIdleTimeout is how long a connection may stay open between
	// two requests.
	defaultIdleTimeout = 120 * time.Second
)

// Options are the settings of a Server. The zero value is a server with
// the default timeouts.
type Options struct {
	// ReadTimeout is how long the whole request, headers and body, may
	// take to arrive. The default is 15 seconds.
	ReadTimeout time.Duration

	// ReadHeaderTimeout is how long the headers may take to arrive. The
	// default is 5 seconds.
	ReadHeaderTimeout time.Duration

	// WriteTimeout is how long the answer may take to write. It is off
	// by default, because a handler that streams its answer would be cut
	// off in the middle of it. A service whose handlers always answer at
	// once should set it.
	WriteTimeout time.Duration

	// IdleTimeout is how long a connection may stay open between two
	// requests. The default is 120 seconds.
	IdleTimeout time.Duration
}

// Server is an HTTP server that fits the lifecycle contract.
//
// It is a lifecycle.Runner: Run serves the requests, Stop shuts the server
// down and releases the requests in flight.
//
// The address is bound when the server is created, so a port that is
// already taken is found out before the application starts, and the
// caller knows the port even when it asked for port zero.
type Server struct {
	logger   *slog.Logger
	server   *http.Server
	listener net.Listener
	done     chan struct{}
	used     atomic.Bool
}

// New returns a server that serves handler on addr.
//
// The handler is served as it is. A server that wants the middleware of
// the family wraps the handler with Chain first.
//
// The handler is required: a server without one serves the mux of the
// process, and the routes another package registered are answered here.
//
// A nil logger means slog.Default.
func New(logger *slog.Logger, addr string, handler http.Handler, opts Options) (*Server, error) {
	if logger == nil {
		logger = slog.Default()
	}
	if handler == nil || nilHandler(handler) {
		// A server without a handler serves the mux of the process: the
		// routes another package registered are answered here.
		return nil, errors.New("server: the handler is required")
	}

	listener, err := net.Listen("tcp", addr)
	if err != nil {
		// The address is taken. The server cannot start, and the caller
		// finds out now instead of after the rest of the application is
		// up.
		return nil, fmt.Errorf("the address %s: %w", addr, err)
	}

	return &Server{
		logger:   logger,
		listener: listener,
		done:     make(chan struct{}),
		server: &http.Server{
			Addr:              listener.Addr().String(),
			Handler:           handler,
			ReadTimeout:       firstPositive(opts.ReadTimeout, defaultReadTimeout),
			ReadHeaderTimeout: firstPositive(opts.ReadHeaderTimeout, defaultReadHeaderTimeout),
			WriteTimeout:      opts.WriteTimeout,
			IdleTimeout:       firstPositive(opts.IdleTimeout, defaultIdleTimeout),
		},
	}, nil
}

// Addr is the address the server listens on. It is the address that was
// asked for, with the port that was picked when the address asked for port
// zero.
func (s *Server) Addr() string {
	return s.listener.Addr().String()
}

// Run serves the requests until the server is closed.
//
// It is a lifecycle.Runner.Run: it returns when the server is closed, and
// a server that was closed on purpose is not a failure.
//
// The requests are children of the context, so a request in flight when
// the context is done sees the cancellation.
//
// When the context is done, the server stops taking new connections and
// drains the requests in flight. The drain has no deadline of its own:
// the one deadline is the one the Stop function is given, and the Stop
// function is the one that reports the failure.
//
// Run is called once, by the lifecycle. A server that has run cannot run
// again: the listener is closed when it stops.
func (s *Server) Run(ctx context.Context) error {
	if !s.used.CompareAndSwap(false, true) {
		return errors.New("server: the server has already been run")
	}
	s.server.BaseContext = func(net.Listener) context.Context { return ctx }
	defer close(s.done)

	go func() {
		select {
		case <-ctx.Done():
			// The context is done, so the shutdown needs a new one: it
			// has to be allowed to finish, and it must not inherit the
			// cancellation.
			//
			// The drain has no deadline of its own: the one deadline
			// is the one the Stop function is given, and the Stop
			// function is the one that reports the failure. The server
			// used to have a deadline of its own, and it was shorter
			// than the one the lifecycle gives: it said that the drain
			// had failed while the drain went on and the process
			// exited with zero.
			//
			// The error of the shutdown is the error of Run: the
			// listener can only fail to close when it was closed from
			// the outside, and Run reports that.
			s.logger.Debug("the server stopped taking requests")
			_ = s.server.Shutdown(context.WithoutCancel(ctx))
		case <-s.done:
		}
	}()

	if err := s.server.Serve(s.listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("the server on %s: %w", s.Addr(), err)
	}
	return nil
}

// Stop shuts the server down and waits for the requests in flight to
// finish.
//
// It is a lifecycle.Runner.Stop: it releases what the server holds and
// unblocks Run. The context is the deadline of the drain: when it is
// done, the drain did not finish and the error says so.
//
// The drain has this one deadline, the one the caller gives. The server
// has no deadline of its own, so the drain cannot fail before the
// deadline of the caller.
//
// Stop is safe to call more than once, and safe to call while Run is
// executing.
func (s *Server) Stop(ctx context.Context) error {
	if err := s.server.Shutdown(ctx); err != nil {
		return fmt.Errorf("the server on %s: %w", s.Addr(), err)
	}
	return nil
}

// nilHandler reports whether the handler is nothing at all.
//
// An interface that holds a nil pointer is not a nil interface: a
// server with a nil mux in it would answer every request with a panic,
// so the check has to look inside the interface.
func nilHandler(handler http.Handler) bool {
	v := reflect.ValueOf(handler)
	switch v.Kind() {
	case reflect.Pointer, reflect.Func, reflect.Interface, reflect.Map, reflect.Slice:
		return v.IsNil()
	default:
		return false
	}
}

// firstPositive returns the first value that is positive, or the second
// one.
//
// A value that is not positive is the default: net/http turns a
// negative timeout off, and a timeout that is off is a hole a slow
// client walks into.
func firstPositive(first, second time.Duration) time.Duration {
	if first > 0 {
		return first
	}
	return second
}
