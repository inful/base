// SPDX-License-Identifier: GPL-3.0-or-later

// Package logging builds the logger that every tool in this family writes
// to, and fixes the names of the fields that go into it.
//
// The tools all log with log/slog. What differed was the setup: each
// project wrote its own few lines, and they disagreed about the format,
// the level, and the name of the level. This package is the one place that
// decides, so a log query written for one tool works for all of them.
package logging

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"strings"
)

// Format is the shape of one log line.
type Format string

const (
	// FormatText writes one key=value pair per line. It is the default
	// because a human reads it at a terminal.
	FormatText Format = "text"
	// FormatJSON writes one JSON object per line. It is the shape a log
	// shipper wants.
	FormatJSON Format = "json"
)

// Level is the lowest severity that is written.
type Level string

const (
	LevelDebug Level = "debug"
	LevelInfo  Level = "info"
	LevelWarn  Level = "warn"
	LevelError Level = "error"
)

// Levels are the levels the logger understands, separated by a comma.
//
// It is the one list of levels: the message below names them, and the
// command line takes its own list from here. A level that is not in it
// is refused.
const Levels = "debug, info, warn, warning, error"

// Formats are the formats the logger understands, separated by a comma.
//
// It is the one list of formats, the way Levels is the one list of
// levels.
const Formats = "text, json"

// ParseFormat maps s to a Format. The empty string is FormatText.
//
// An unknown value is an error: a typo in a log format must not silently
// change the shape of the output of a running service.
//
// It is for the caller that reads a format from somewhere the command line
// does not reach: a configuration file, for instance.
func ParseFormat(s string) (Format, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", string(FormatText):
		return FormatText, nil
	case string(FormatJSON):
		return FormatJSON, nil
	default:
		return "", fmt.Errorf("logging: format must be one of %s, got %q", Formats, s)
	}
}

// ParseLevel maps s to a Level. The empty string is LevelInfo.
//
// "warning" is accepted as a spelling of "warn". The case of the value
// does not matter, and neither do the spaces around it.
//
// It is for the caller that reads a level from somewhere: a configuration
// file, for instance. The command line puts the value in this shape
// before it reads it, so the two agree on what a level is.
func ParseLevel(s string) (Level, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", string(LevelInfo):
		return LevelInfo, nil
	case string(LevelDebug):
		return LevelDebug, nil
	case string(LevelWarn), "warning":
		return LevelWarn, nil
	case string(LevelError):
		return LevelError, nil
	default:
		return "", fmt.Errorf("logging: level must be one of %s, got %q", Levels, s)
	}
}

// slogLevel maps a Level to the slog level that writes it.
func slogLevel(l Level) slog.Level {
	switch l {
	case LevelDebug:
		return slog.LevelDebug
	case LevelWarn:
		return slog.LevelWarn
	case LevelError:
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// New returns a logger that writes to w.
//
// level is "debug", "info", "warn" or "error"; the empty string means
// info. format is "text" or "json"; the empty string means text. An
// unknown value is an error.
//
// The level comes first, the way the flags and the globals of the family
// put it: --log-level before --log-format.
func New(w io.Writer, level, format string) (*slog.Logger, error) {
	if w == nil {
		return nil, errors.New("logging: the writer is nil")
	}
	f, err := ParseFormat(format)
	if err != nil {
		return nil, err
	}
	l, err := ParseLevel(level)
	if err != nil {
		return nil, err
	}

	opts := &slog.HandlerOptions{Level: slogLevel(l)}
	if f == FormatJSON {
		return slog.New(slog.NewJSONHandler(w, opts)), nil
	}
	return slog.New(slog.NewTextHandler(w, opts)), nil
}

// Setup is New plus installing the logger as slog.Default.
//
// It is the only function in this package that changes global state. It
// also sends the standard log package through the same logger, so a
// log.Printf in the tool writes in the same shape as a logger.Info.
//
// A tool that reads the level from a file reads it after the command
// line is parsed, so it has to install the logger again: the one of the
// parse holds the level of the command line.
func Setup(w io.Writer, level, format string) (*slog.Logger, error) {
	logger, err := New(w, level, format)
	if err != nil {
		return nil, err
	}
	slog.SetDefault(logger)
	return logger, nil
}

// The names of the fields that the tools in this family write. They are
// fixed here so that a log query written for one tool works for all of
// them.
const (
	KeyMethod    = "method"
	KeyPath      = "path"
	KeyStatus    = "status"
	KeyDuration  = "duration"
	KeyError     = "error"
	KeyRequestID = "request_id"
)

// Error returns the attribute that carries an error. A nil error is the
// empty string, so the field is never missing from a log line.
func Error(err error) slog.Attr {
	if err == nil {
		return slog.String(KeyError, "")
	}
	return slog.String(KeyError, err.Error())
}

// unparseableURL is what RedactURL gives back for a URL it cannot
// parse. The URL itself is not returned: it cannot be cleaned, so it
// may still hold a credential.
const unparseableURL = "<unparseable url>"

// RedactURL removes the credentials from a URL.
//
// The credentials are the userinfo, and the query string and the fragment
// are dropped: a token is often in one of them, and a log line does not
// need them.
//
// The path is kept: a token in the path is not removed.
//
// A URL that cannot be parsed is replaced by "<unparseable url>". It
// cannot be cleaned, and it may hold a credential.
//
// A URL without a host that holds an "@" is replaced as well: the parser
// finds no credentials in it, because it has no authority to take them
// from, but the "@" may hold a token.
//
// A repository URL is the one field where an operator puts a token, and a
// log line ends up in a log collector and in the answer of an MCP server.
func RedactURL(u string) string {
	parsed, err := url.Parse(u)
	if err != nil {
		return unparseableURL
	}
	if parsed.Host == "" && strings.Contains(u, "@") {
		// The URL has no authority, so the parser looked for the
		// credentials in the wrong place and found none. The "@" may
		// still hold a token, and there is no way to take it out.
		return unparseableURL
	}
	if parsed.User == nil && parsed.RawQuery == "" && parsed.Fragment == "" {
		// Nothing to take out, and rebuilding the URL would escape the
		// parts of it that are not a valid URL.
		return u
	}
	parsed.User = nil
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String()
}
