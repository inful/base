// SPDX-License-Identifier: GPL-3.0-or-later

package server

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// safeBuffer is a buffer that the server goroutine and the test goroutine
// can both write to and read from.
type safeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *safeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *safeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// testLogger returns a logger that writes to the buffer, and the buffer.
func testLogger() (*slog.Logger, *safeBuffer) {
	buf := &safeBuffer{}
	return slog.New(slog.NewTextHandler(buf, nil)), buf
}

func TestLoggingLogsTheRequest(t *testing.T) {
	logger, buf := testLogger()

	handler := Logging(logger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))

	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/things", nil))

	line := buf.String()
	for _, want := range []string{"method=GET", "path=/things", "status=418", "duration="} {
		if !strings.Contains(line, want) {
			t.Errorf("the log line %q does not have %q", line, want)
		}
	}
}

// TestLoggingWritesNothingAboveTheInfoLevel covers the access log at a
// level that throws the line away: the arguments of the line are built
// only when the line is written.
func TestLoggingWritesNothingAboveTheInfoLevel(t *testing.T) {
	buf := &safeBuffer{}
	logger := slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelWarn}))

	handler := Logging(logger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))

	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/things", nil))

	if line := buf.String(); line != "" {
		t.Errorf("the log line %q was written at a level that throws it away", line)
	}
}

func TestLoggingLogsTheStatusOfTheAnswer(t *testing.T) {
	logger, buf := testLogger()

	handler := Logging(logger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
	}))

	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", nil))

	if !strings.Contains(buf.String(), "status=201") {
		t.Errorf("the log line %q does not have the status of the answer", buf.String())
	}
}

// TestTheAccessLogSaysTheStatusTheClientSaw holds the promise of the
// access log: the status it says is the status the client saw.
//
// An answer that is written without a status has the status 200, and a
// status that comes after the answer has started is not the status of
// the client: the client has the 200.
func TestTheAccessLogSaysTheStatusTheClientSaw(t *testing.T) {
	cases := []struct {
		name  string
		write func(http.ResponseWriter)
		want  string
	}{
		{
			name:  "the answer is written without a status",
			write: func(w http.ResponseWriter) { _, _ = io.WriteString(w, "the answer") },
			want:  "status=200",
		},
		{
			name: "the status comes after the answer",
			write: func(w http.ResponseWriter) {
				_, _ = io.WriteString(w, "the answer")
				w.WriteHeader(http.StatusInternalServerError)
			},
			want: "status=200",
		},
		{
			name:  "the status comes first",
			write: func(w http.ResponseWriter) { w.WriteHeader(http.StatusCreated) },
			want:  "status=201",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			logger, buf := testLogger()

			handler := Logging(logger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				c.write(w)
			}))

			handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))

			if !strings.Contains(buf.String(), c.want) {
				t.Errorf("the log line %q does not have %q", buf.String(), c.want)
			}
		})
	}
}

func TestRecoverTurnsAPanicIntoAFiveHundred(t *testing.T) {
	logger, buf := testLogger()

	handler := Recover(logger)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("the handler is broken")
	}))

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))

	if recorder.Code != http.StatusInternalServerError {
		t.Errorf("the status is %d, want %d", recorder.Code, http.StatusInternalServerError)
	}
	if !strings.Contains(buf.String(), "the handler is broken") {
		t.Errorf("the log line %q does not have the panic", buf.String())
	}
}

func TestRecoverLetsTheOtherRequestsThrough(t *testing.T) {
	logger, _ := testLogger()

	handler := Recover(logger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("fine"))
	}))

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))

	if recorder.Code != http.StatusOK {
		t.Errorf("the status is %d, want %d", recorder.Code, http.StatusOK)
	}
}

// TestTheChainAbortsTheRequestWhenThePanicComesAfterTheAnswer holds the
// promise of the panic recovery: an answer that has started cannot be
// changed, so the connection is aborted instead of writing a second
// answer into the first one.
func TestTheChainAbortsTheRequestWhenThePanicComesAfterTheAnswer(t *testing.T) {
	logger, buf := testLogger()

	handler := Chain(logger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "half an answer")
		panic("the handler is broken")
	}))

	recorder := httptest.NewRecorder()
	func() {
		defer func() {
			r := recover()
			err, ok := r.(error)
			if !ok || !errors.Is(err, http.ErrAbortHandler) {
				t.Errorf("the panic is %v, want %v", r, http.ErrAbortHandler)
			}
		}()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	}()

	if got := recorder.Body.String(); got != "half an answer" {
		t.Errorf("the answer is %q, want the body the handler wrote", got)
	}
	if !strings.Contains(buf.String(), "the handler is broken") {
		t.Errorf("the log line %q does not have the panic", buf.String())
	}
}

// TestTheClientDoesNotGetAWholeAnswerFromAPanickingHandler is the same
// promise seen from the client: the request fails, it does not end with a
// body that is half an answer.
func TestTheClientDoesNotGetAWholeAnswerFromAPanickingHandler(t *testing.T) {
	logger, _ := testLogger()
	srv := httptest.NewServer(Chain(logger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "half an answer")
		panic("the handler is broken")
	})))
	defer srv.Close()

	resp, err := http.Get(srv.URL)
	if err == nil {
		_, err = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
	}
	if err == nil {
		t.Fatal("the client got a whole answer")
	}
}

func TestRequestIDGivesTheRequestAnID(t *testing.T) {
	var seen string
	handler := RequestID()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = RequestIDFrom(r.Context())
	}))

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))

	if seen == "" {
		t.Fatal("the request has no ID")
	}
	if got := recorder.Header().Get("X-Request-ID"); got != seen {
		t.Errorf("the header holds %q, want %q", got, seen)
	}
}

func TestRequestIDKeepsAnIDThatComesIn(t *testing.T) {
	var seen string
	handler := RequestID()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = RequestIDFrom(r.Context())
	}))

	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.Header.Set("X-Request-ID", "from-the-proxy")
	handler.ServeHTTP(httptest.NewRecorder(), request)

	if seen != "from-the-proxy" {
		t.Errorf("the ID is %q, want %q", seen, "from-the-proxy")
	}
}

func TestRequestIDRejectsAnIDThatIsNotSane(t *testing.T) {
	for _, incoming := range []string{"", "   ", "with\nnewline", "with\ttab", string(make([]byte, 200))} {
		var seen string
		handler := RequestID()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seen = RequestIDFrom(r.Context())
		}))

		request := httptest.NewRequest(http.MethodGet, "/", nil)
		request.Header.Set("X-Request-ID", incoming)
		handler.ServeHTTP(httptest.NewRecorder(), request)

		if seen == incoming {
			t.Errorf("the ID %q was kept", incoming)
		}
		if seen == "" {
			t.Errorf("the request got no ID of its own")
		}
	}
}

func TestRequestIDFromIsEmptyWithoutAnID(t *testing.T) {
	if got := RequestIDFrom(httptest.NewRequest(http.MethodGet, "/", nil).Context()); got != "" {
		t.Errorf("the ID is %q, want an empty string", got)
	}
}

func TestTheChainLogsAPanickingRequestWithItsFiveHundred(t *testing.T) {
	logger, buf := testLogger()

	handler := Chain(logger)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("the handler is broken")
	}))

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))

	if recorder.Code != http.StatusInternalServerError {
		t.Errorf("the status is %d, want %d", recorder.Code, http.StatusInternalServerError)
	}
	if !strings.Contains(buf.String(), "status=500") {
		t.Errorf("the log line %q does not have the status of the answer", buf.String())
	}
	if !strings.Contains(buf.String(), "request_id=") {
		t.Errorf("the log line %q does not have the ID of the request", buf.String())
	}
}

func TestTheChainGivesTheHandlerTheID(t *testing.T) {
	logger, _ := testLogger()

	var seen string
	handler := Chain(logger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = RequestIDFrom(r.Context())
	}))

	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))

	if seen == "" {
		t.Fatal("the handler has no ID")
	}
}

func TestTheResponseWriterUnwraps(t *testing.T) {
	recorder := httptest.NewRecorder()
	writer := &responseWriter{ResponseWriter: recorder, status: http.StatusOK}

	if err := http.NewResponseController(writer).Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}
	if !recorder.Flushed {
		t.Error("the answer was not flushed")
	}
}

func TestTheResponseWriterRemembersTheFirstStatus(t *testing.T) {
	recorder := httptest.NewRecorder()
	writer := &responseWriter{ResponseWriter: recorder, status: http.StatusOK}

	writer.WriteHeader(http.StatusCreated)
	writer.WriteHeader(http.StatusTeapot)

	if writer.status != http.StatusCreated {
		t.Errorf("the status is %d, want %d", writer.status, http.StatusCreated)
	}
}

func TestTheResponseWriterHijacksTheConnection(t *testing.T) {
	recorder := httptest.NewRecorder()
	writer := &responseWriter{ResponseWriter: recorder, status: http.StatusOK}

	// The recorder does not hold a connection, so the hijack is not
	// supported. What matters is that the writer asks the server for it
	// instead of hiding the ability.
	conn, _, err := writer.Hijack()
	if err == nil {
		t.Fatal("the recorder hijacked a connection it does not have")
	}
	if conn != nil {
		t.Error("the hijack returned a connection")
	}
	if !errors.Is(err, http.ErrNotSupported) {
		t.Errorf("the error is %v, want %v", err, http.ErrNotSupported)
	}
}

// capableWriter is a writer with the two abilities the writer of the
// server has and the writer of an HTTP/2 answer does not: the connection
// can be taken over and a file can be read without a buffer in between.
type capableWriter struct {
	header   http.Header
	body     bytes.Buffer
	hijacked bool
	readFrom bool
}

func (w *capableWriter) Header() http.Header { return w.header }

func (w *capableWriter) Write(b []byte) (int, error) { return w.body.Write(b) }

func (w *capableWriter) WriteHeader(int) {}

func (w *capableWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	w.hijacked = true
	return nil, nil, nil
}

func (w *capableWriter) ReadFrom(r io.Reader) (int64, error) {
	w.readFrom = true
	return io.Copy(&w.body, r)
}

// TestTheResponseWriterUsesTheAbilitiesOfTheWriterOfTheServer holds the
// two abilities the wrapper hands over: the connection and the file.
//
// A writer that cannot do them gets the error of the server, and a file
// is copied through a buffer. Both answers are right, and the wrapper
// must not hide the abilities the writer has.
func TestTheResponseWriterUsesTheAbilitiesOfTheWriterOfTheServer(t *testing.T) {
	server := &capableWriter{header: http.Header{}}
	writer := &responseWriter{ResponseWriter: server, status: http.StatusOK}

	if _, _, err := writer.Hijack(); err != nil {
		t.Fatalf("hijack: %v", err)
	}
	if !server.hijacked {
		t.Error("the wrapper did not take the connection over")
	}

	written, err := writer.ReadFrom(strings.NewReader("the file"))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if written != int64(len("the file")) {
		t.Errorf("written = %d, want %d", written, len("the file"))
	}
	if !server.readFrom {
		t.Error("the wrapper did not read the file without a buffer")
	}
}

// TestTheResponseWriterCopiesTheFileWhenTheServerCannotReadFromIt covers
// the other half: a writer that cannot read from gets the file through a
// buffer.
func TestTheResponseWriterCopiesTheFileWhenTheServerCannotReadFromIt(t *testing.T) {
	recorder := httptest.NewRecorder()
	writer := &responseWriter{ResponseWriter: recorder, status: http.StatusOK}

	written, err := writer.ReadFrom(strings.NewReader("the file"))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if written != int64(len("the file")) {
		t.Errorf("written = %d, want %d", written, len("the file"))
	}
	if got := recorder.Body.String(); got != "the file" {
		t.Errorf("the answer is %q, want %q", got, "the file")
	}
}

func TestTheResponseWriterUnwrapsToTheWriterOfTheServer(t *testing.T) {
	recorder := httptest.NewRecorder()
	writer := &responseWriter{ResponseWriter: recorder, status: http.StatusOK}

	if writer.Unwrap() != http.ResponseWriter(recorder) {
		t.Error("the wrapper does not unwrap to the writer of the server")
	}
}

func TestTheMiddlewareTakeTheDefaultLoggerWhenThereIsNone(t *testing.T) {
	handler := Chain(nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("fine"))
	}))

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))

	if recorder.Code != http.StatusOK {
		t.Errorf("the status is %d, want %d", recorder.Code, http.StatusOK)
	}
}
