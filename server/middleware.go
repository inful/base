// SPDX-License-Identifier: GPL-3.0-or-later

package server

import (
	"bufio"
	"context"
	"crypto/rand"
	"io"
	"log/slog"
	"net"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/inful/base/logging"
)

// Chain returns the middleware chain of the family.
//
// The order is the one every tool uses: the request gets an ID first, so
// every log line of the request can carry it; the request is logged next;
// and the panic recovery is closest to the handler, so a handler that
// panics before it answers is still logged with its 500.
//
// The chain is a plain func(http.Handler) http.Handler, so a router that
// takes its own middleware can use it as well.
func Chain(logger *slog.Logger) func(http.Handler) http.Handler {
	requestID := RequestID()
	accessLog := Logging(logger)
	recoverPanic := Recover(logger)
	return func(next http.Handler) http.Handler {
		return requestID(accessLog(recoverPanic(next)))
	}
}

// Logging returns a middleware that logs every request.
//
// The log line has the method, the path, the status and the duration, with
// the field names of the logging package, so a log query written for one
// tool works for all of them. A request that carries an ID logs it too.
func Logging(logger *slog.Logger) func(http.Handler) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			wrapped := &responseWriter{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(wrapped, r)

			// The arguments are built only when the line is written: the
			// logger checks the level inside the call, and the slice and
			// the boxes would be spent on a line nobody reads.
			if !logger.Enabled(r.Context(), slog.LevelInfo) {
				return
			}

			args := []any{
				slog.String(logging.KeyMethod, r.Method),
				slog.String(logging.KeyPath, r.URL.Path),
				slog.Int(logging.KeyStatus, wrapped.status),
				slog.Duration(logging.KeyDuration, time.Since(start)),
			}
			if id := RequestIDFrom(r.Context()); id != "" {
				args = append(args, slog.String(logging.KeyRequestID, id))
			}
			logger.Info("HTTP request", args...)
		})
	}
}

// Recover returns a middleware that turns a panic in a handler into a 500.
//
// The panic is logged at error level with the stack, because a panic is a
// bug in the handler and the stack says where.
//
// A handler that wrote its answer before it panicked cannot have the
// answer changed: the status is on the wire and the body is half there.
// The connection is aborted then, the way the standard library does it
// with a handler that panics with http.ErrAbortHandler, so the client
// sees a failed request and not a broken one.
func Recover(logger *slog.Logger) func(http.Handler) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if err := recover(); err != nil {
					logger.Error("the handler panicked",
						slog.Any(logging.KeyError, err),
						slog.String(logging.KeyPath, r.URL.Path),
						slog.String(logging.KeyMethod, r.Method),
						slog.String("stack", string(debug.Stack())))
					if s, ok := w.(answerStarted); ok && s.started() {
						// The answer has started: the status cannot be
						// changed and the body cannot be taken back.
						panic(http.ErrAbortHandler)
					}
					http.Error(w, "internal server error", http.StatusInternalServerError)
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

// answerStarted is a writer that knows whether the answer has started.
//
// The writer of the chain is one. A writer that is not one cannot say,
// and the answer of a panic is written the way it always was.
type answerStarted interface {
	started() bool
}

// requestIDHeader is the header the ID is in.
const requestIDHeader = "X-Request-ID"

// RequestID returns a middleware that gives every request an ID.
//
// The ID is in the header of the answer and in the context of the request,
// where RequestIDFrom finds it. An ID that comes in with the request is
// kept when it is a sane one, so a proxy in front of the server and the
// server itself speak about the same request.
func RequestID() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id := strings.TrimSpace(r.Header.Get(requestIDHeader))
			if !isValidRequestID(id) {
				id = rand.Text()
			}
			w.Header().Set(requestIDHeader, id)
			next.ServeHTTP(w, r.WithContext(withRequestID(r.Context(), id)))
		})
	}
}

// RequestIDFrom returns the ID of the request, or an empty string when the
// request has none.
func RequestIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}

// requestIDKey is the key of the ID in the context of a request. It is a
// type of its own, so nothing else can put an ID in there.
type requestIDKey struct{}

// withRequestID returns a context that carries the ID of the request.
func withRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey{}, id)
}

// maxRequestIDLen caps the value that comes in with a request. A UUID is
// 36 characters, a trace ID runs to 55, and 128 leaves room for a vendor
// prefix while keeping the log lines readable and stopping a hostile
// client from pinning megabytes of log output per request.
const maxRequestIDLen = 128

// isValidRequestID reports whether s is acceptable as a request ID that
// came in with the request.
//
// The value must not be empty, must not be longer than maxRequestIDLen,
// and must be printable ASCII: a newline or a tab in an ID would split a
// log line.
func isValidRequestID(s string) bool {
	if s == "" || len(s) > maxRequestIDLen {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r > 0x7e {
			return false
		}
	}
	return true
}

// responseWriter remembers the status of the answer, so the middleware can
// log it.
type responseWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
}

// WriteHeader remembers the status of the answer. Only the first one
// counts: the status the client saw is the one that is logged.
func (w *responseWriter) WriteHeader(status int) {
	if !w.wrote {
		w.status = status
		w.wrote = true
	}
	w.ResponseWriter.WriteHeader(status)
}

// Write writes the answer. An answer that is written without a status
// has the status 200, and that is the status the client saw.
func (w *responseWriter) Write(b []byte) (int, error) {
	w.markStarted()
	return w.ResponseWriter.Write(b)
}

// Flush sends the answer that is written so far to the reader: a handler
// that streams its answer does not wait for the end of it.
//
// The headers go out with it, so the status is on the wire.
func (w *responseWriter) Flush() {
	w.markStarted()
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// Unwrap returns the writer of the server: the handler reaches the
// abilities of the writer through the wrapper.
func (w *responseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// Hijack takes the connection over. A handler that speaks a protocol of
// its own, a websocket for instance, needs the raw connection.
func (w *responseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, http.ErrNotSupported
	}
	return hijacker.Hijack()
}

// ReadFrom copies the file into the answer without a buffer in between:
// the server sends the file itself.
func (w *responseWriter) ReadFrom(r io.Reader) (int64, error) {
	w.markStarted()
	if readerFrom, ok := w.ResponseWriter.(io.ReaderFrom); ok {
		return readerFrom.ReadFrom(r)
	}
	return io.Copy(w.ResponseWriter, r)
}

// markStarted records that the answer has started. An answer that is
// written without a status has the status 200.
func (w *responseWriter) markStarted() {
	if !w.wrote {
		w.status = http.StatusOK
		w.wrote = true
	}
}

// started reports whether the answer has started: a status, a body or a
// flush has been written.
func (w *responseWriter) started() bool { return w.wrote }
