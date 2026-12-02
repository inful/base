// SPDX-License-Identifier: GPL-3.0-or-later

package server

import (
	"bytes"
	"log/slog"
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
