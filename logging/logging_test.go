// SPDX-License-Identifier: GPL-3.0-or-later

package logging

import (
	"bytes"
	"errors"
	"log"
	"log/slog"
	"strings"
	"testing"
)

func TestParseFormat(t *testing.T) {
	cases := []struct {
		in      string
		want    Format
		wantErr bool
	}{
		{in: "", want: FormatText},
		{in: "text", want: FormatText},
		{in: "TEXT", want: FormatText},
		{in: "  text  ", want: FormatText},
		{in: "json", want: FormatJSON},
		{in: "JSON", want: FormatJSON},
		{in: "yaml", wantErr: true},
		{in: "jsonl", wantErr: true},
	}

	for _, c := range cases {
		got, err := ParseFormat(c.in)
		if c.wantErr {
			if err == nil {
				t.Errorf("ParseFormat(%q) = %q, want an error", c.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseFormat(%q) returned error: %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("ParseFormat(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestParseLevel(t *testing.T) {
	cases := []struct {
		in      string
		want    Level
		wantErr bool
	}{
		{in: "", want: LevelInfo},
		{in: "debug", want: LevelDebug},
		{in: "DEBUG", want: LevelDebug},
		{in: "info", want: LevelInfo},
		{in: "warn", want: LevelWarn},
		{in: "warning", want: LevelWarn},
		{in: "  Warning ", want: LevelWarn},
		{in: "error", want: LevelError},
		{in: "verbose", wantErr: true},
		{in: "fatal", wantErr: true},
	}

	for _, c := range cases {
		got, err := ParseLevel(c.in)
		if c.wantErr {
			if err == nil {
				t.Errorf("ParseLevel(%q) = %q, want an error", c.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseLevel(%q) returned error: %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("ParseLevel(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestNewWritesTheChosenFormat(t *testing.T) {
	t.Run("text", func(t *testing.T) {
		var buf bytes.Buffer
		logger, err := New(&buf, "text", "info")
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		logger.Info("hello", slog.String("k", "v"))
		out := buf.String()
		if !strings.Contains(out, "msg=hello") {
			t.Errorf("text output = %q, want it to contain %q", out, "msg=hello")
		}
		if strings.HasPrefix(strings.TrimSpace(out), "{") {
			t.Errorf("text output = %q, want it not to look like JSON", out)
		}
	})

	t.Run("json", func(t *testing.T) {
		var buf bytes.Buffer
		logger, err := New(&buf, "json", "info")
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		logger.Info("hello", slog.String("k", "v"))
		out := strings.TrimSpace(buf.String())
		if !strings.HasPrefix(out, "{") || !strings.Contains(out, `"msg":"hello"`) {
			t.Errorf("json output = %q, want it to contain %q", out, `"msg":"hello"`)
		}
	})
}

func TestNewDropsEventsBelowTheLevel(t *testing.T) {
	var buf bytes.Buffer
	logger, err := New(&buf, "text", "warn")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	logger.Info("dropped")
	logger.Debug("dropped")
	logger.Warn("kept")

	out := buf.String()
	if strings.Contains(out, "dropped") {
		t.Errorf("output = %q, want the info and debug events dropped", out)
	}
	if !strings.Contains(out, "kept") {
		t.Errorf("output = %q, want it to contain the warn event", out)
	}
}

func TestNewRejectsANilWriter(t *testing.T) {
	logger, err := New(nil, "text", "info")
	if err == nil {
		t.Fatal("New accepted a writer that is not there")
	}
	if logger != nil {
		t.Errorf("New returned a logger: %v", logger)
	}
}

func TestNewRejectsUnknownFormatAndLevel(t *testing.T) {
	var buf bytes.Buffer
	if _, err := New(&buf, "yaml", "info"); err == nil {
		t.Error("New with an unknown format returned no error")
	}
	if _, err := New(&buf, "text", "verbose"); err == nil {
		t.Error("New with an unknown level returned no error")
	}
}

func TestSetupInstallsTheDefaultLogger(t *testing.T) {
	previous := slog.Default()
	t.Cleanup(func() { slog.SetDefault(previous) })

	var buf bytes.Buffer
	logger, err := Setup(&buf, "text", "info")
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if slog.Default() != logger {
		t.Error("Setup did not install the logger as slog.Default")
	}
}

// TestSetupSendsTheStandardLogThroughTheLogger holds the promise of the
// doc of Setup: a log.Printf in the tool writes in the same shape as a
// logger.Info.
//
// A tool that keeps a log.Printf somewhere writes its lines in another
// shape, and nothing says so.
func TestSetupSendsTheStandardLogThroughTheLogger(t *testing.T) {
	previous := slog.Default()
	previousOutput := log.Writer()
	previousFlags := log.Flags()
	t.Cleanup(func() {
		slog.SetDefault(previous)
		log.SetOutput(previousOutput)
		log.SetFlags(previousFlags)
	})

	var buf bytes.Buffer
	if _, err := Setup(&buf, "json", "info"); err != nil {
		t.Fatalf("Setup: %v", err)
	}

	log.Printf("hello")
	if !strings.Contains(buf.String(), `"msg":"hello"`) {
		t.Errorf("log = %q, want the standard log through the logger", buf.String())
	}
}

func TestTheLevelsListMatchesTheSwitch(t *testing.T) {
	// Everything the list names has to be accepted, and everything the
	// switch accepts has to be in the list: they are two ways of writing
	// the same thing down.
	for _, value := range strings.Split(Levels, ", ") {
		if _, err := ParseLevel(value); err != nil {
			t.Errorf("the list names %q but the switch does not accept it: %v", value, err)
		}
	}
	for _, level := range []Level{LevelDebug, LevelInfo, LevelWarn, LevelError} {
		if !strings.Contains(Levels, string(level)) {
			t.Errorf("the switch accepts %q but the list does not name it", level)
		}
	}
}

func TestTheFormatsListMatchesTheSwitch(t *testing.T) {
	for _, value := range strings.Split(Formats, ", ") {
		if _, err := ParseFormat(value); err != nil {
			t.Errorf("the list names %q but the switch does not accept it: %v", value, err)
		}
	}
	for _, format := range []Format{FormatText, FormatJSON} {
		if !strings.Contains(Formats, string(format)) {
			t.Errorf("the switch accepts %q but the list does not name it", format)
		}
	}
}

func TestErrorAttr(t *testing.T) {
	if got := Error(nil).Value.String(); got != "" {
		t.Errorf("Error(nil) = %q, want the empty string", got)
	}
	if got := Error(errors.New("boom")).Value.String(); got != "boom" {
		t.Errorf("Error(err) = %q, want %q", got, "boom")
	}
}

func TestRedactURL(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{in: "https://example.com/repo.git", want: "https://example.com/repo.git"},
		{in: "https://user:token@example.com/repo.git", want: "https://example.com/repo.git"},
		{in: "https://token@example.com/repo.git", want: "https://example.com/repo.git"},
		// A token is often in the query or in the fragment.
		{in: "https://example.com/api?access_token=SECRET", want: "https://example.com/api"},
		{in: "https://example.com/callback#token=SECRET", want: "https://example.com/callback"},
		{in: "not a url at all", want: "not a url at all"},
		// The path is kept: a token in the path is not removed.
		{in: "https://hooks.example.com/services/T00/B00/SECRET", want: "https://hooks.example.com/services/T00/B00/SECRET"},
		// A URL without an authority cannot be cleaned: the parser finds
		// no credentials in it, but the "@" may hold a token.
		{in: "token@git.example.com/org/repo.git", want: unparseableURL},
		{in: "user:token@example.com", want: unparseableURL},
		{in: "https:user:token@example.com", want: unparseableURL},
	}

	for _, c := range cases {
		if got := RedactURL(c.in); got != c.want {
			t.Errorf("RedactURL(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestSetupRejectsAnUnknownFormat(t *testing.T) {
	var buf bytes.Buffer
	logger, err := Setup(&buf, "yaml", "info")
	if err == nil {
		t.Fatal("Setup accepted an unknown format")
	}
	if logger != nil {
		t.Errorf("Setup returned a logger: %v", logger)
	}
}

func TestTheErrorLevelIsWritten(t *testing.T) {
	var buf bytes.Buffer
	logger, err := New(&buf, "text", "error")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	logger.Warn("this one is below the level")
	logger.Error("this one is not")
	if !strings.Contains(buf.String(), "this one is not") {
		t.Errorf("log = %q, want the error event", buf.String())
	}
	if strings.Contains(buf.String(), "below the level") {
		t.Errorf("log = %q, want the warn event dropped", buf.String())
	}
}

func TestRedactURLReplacesAURLItCannotParse(t *testing.T) {
	// A control character is not allowed in a URL, so it cannot be parsed
	// and the credentials in it cannot be taken out. The URL is replaced
	// instead of returned: a password in a broken URL must not reach a
	// log line.
	in := "http://user:secret@exa\x7fmple.com/repo.git"
	got := RedactURL(in)
	if strings.Contains(got, "secret") {
		t.Errorf("RedactURL(%q) = %q, want it without the password", in, got)
	}
	if got != unparseableURL {
		t.Errorf("RedactURL(%q) = %q, want %q", in, got, unparseableURL)
	}
}
