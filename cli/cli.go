// SPDX-License-Identifier: GPL-3.0-or-later

// Package cli gives every tool in this family the same command-line
// surface: the same flags, the same environment variables, the same
// version output, the same exit codes, and the same wiring from a parsed
// command line to a logger and a signal-aware context.
//
// The tools all used kong, but five different parser constructions and
// three unrelated environment-variable conventions had grown up around
// it. This package is the one place that decides.
package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"runtime/debug"
	"strings"

	"github.com/alecthomas/kong"
	"github.com/joho/godotenv"

	"github.com/inful/base/lifecycle"
	"github.com/inful/base/logging"
)

// The names of the environment variables of the logging options.
//
// The tags of the fields hold them too, and a test holds the two
// together.
const (
	logLevelEnv  = "LOG_LEVEL"
	logFormatEnv = "LOG_FORMAT"
)

// Globals are the flags every tool shares. Embed them in the root command
// struct:
//
//	type CLI struct {
//	    cli.Globals
//	    Config string `name:"config" default:"mytool.yaml"`
//	}
//
// Parse finds that copy itself, so the tool does not have to point at it.
// It has to be the root: kong fills the globals in the struct it parses,
// so a copy in a subcommand is filled instead of the one the logger is
// built from, and the logging options would be ignored without a word.
//
// The flag names are the same in every tool. The environment variables
// carry the tool's prefix, which Parse takes from App.EnvPrefix: with the
// prefix "MYTOOL_" they are $MYTOOL_LOG_LEVEL and $MYTOOL_LOG_FORMAT.
//
// The prefix is interpolated into the environment variable names by kong,
// so it does not have to be written into the struct of every tool.
//
// The value of a flag is read the way the logger reads it: the case of
// the value and the spaces around it do not matter, and a value the
// logger does not know is refused. The environment behaves the same
// way, so one value works in both places.
type Globals struct {
	LogLevel  string `kong:"name='log-level',env='${prefix=}LOG_LEVEL',default='info',help='Minimum severity written to the log: debug, info, warn, warning, error.'"`
	LogFormat string `kong:"name='log-format',env='${prefix=}LOG_FORMAT',default='text',help='Format of the log output: text, json.'"`
}

// Version is the version of the binary. Set it at build time:
//
//	go build -ldflags "-X github.com/inful/base/cli.Version=v1.2.3"
//
// The path is the same for every tool, so one release pipeline setting
// works for all of them.
var Version = "dev"

// VersionFlag is the standard --version flag. Add it to the root command
// struct:
//
//	Version cli.VersionFlag `name:"version" help:"Show the version and exit."`
type VersionFlag = kong.VersionFlag

// App describes the command-line application.
type App struct {
	// Name is the binary name. It appears in the help and in the error
	// messages.
	Name string
	// Description is the one-line summary at the top of the help.
	Description string
	// EnvPrefix is prepended to the names of the standard environment
	// variables. "MYTOOL_" gives $MYTOOL_LOG_LEVEL. An empty prefix gives
	// the bare $LOG_LEVEL.
	EnvPrefix string
	// Parent is the context the command line is bound to.
	//
	// A nil value means the standard of the family: the process stops
	// when it receives SIGINT or SIGTERM.
	//
	// A value means the application owns the life of the process. The
	// context is a child of it, so cancelling the parent stops the
	// command, and the application is the one that handles the signals it
	// cares about.
	Parent context.Context
	// EnvFiles are the .env files loaded before the command line is
	// parsed. A nil list loads .env.local and then .env; an empty list
	// loads nothing.
	//
	// shortcut: the files are read from the working directory and they
	// can set any variable that is not already set, so a tool started in
	// a directory it does not trust takes that directory's configuration.
	// A variable that is already in the environment is never touched, and
	// a tool that must not read the working directory sets an empty list.
	// A value in a file is the value the tool gets: a dollar sign in it
	// is a dollar sign and not a reference to another variable.
	EnvFiles []string
	// Version overrides the package-level Version. An empty value uses it.
	Version string
	// Stdout and Stderr default to os.Stdout and os.Stderr.
	Stdout io.Writer
	Stderr io.Writer
}

// Command is a parsed command line, ready to run.
type Command struct {
	// Context is the context the commands receive. It is cancelled when
	// the process receives SIGINT or SIGTERM, and when the application
	// cancels the context it gave to Parse.
	Context context.Context
	// Logger is built from the parsed logging options.
	Logger *slog.Logger
	// Kong is the context of kong: what the parse found. A tool that
	// needs the command that was selected reads it here.
	Kong *kong.Context
	// Stop cancels Context. When Parse created the context, it also releases
	// the signal handler. It never cancels the context the application
	// supplied: that one belongs to the application.
	//
	// Until it is called, the process ignores SIGINT and SIGTERM: they
	// cancel Context instead of killing the process. A tool that forgets
	// to call it cannot be stopped with Ctrl+C.
	//
	// Call it with defer.
	Stop context.CancelFunc
}

// Run runs the command the command line selected.
//
// It is the run of kong with the logger of the command line, and a panic
// of the command is caught: a crash is a failure of the tool, and the
// code of the family for a failure is 7. Go ends a process that panics
// with 2, and the family reads 2 as a broken configuration.
//
// The panic is written to the log with its stack, and the error carries
// the reason.
func (c *Command) Run(target any) (err error) {
	defer func() {
		r := recover()
		if r == nil {
			return
		}
		c.Logger.Error("the command panicked",
			slog.Any(logging.KeyError, r),
			slog.String("stack", string(debug.Stack())))
		err = Errorf(ExitInternal, "the command panicked: %v", r)
	}()
	return c.Kong.Run(target, c.Logger)
}

// The exit codes every tool in the family uses.
const (
	ExitOK        = 0 // success
	ExitUsage     = 1 // the command line could not be parsed
	ExitConfig    = 2 // the configuration is missing or invalid
	ExitAuth      = 3 // authentication or authorisation failed
	ExitNotFound  = 4 // the thing asked for does not exist
	ExitConflict  = 5 // the thing asked for conflicts with the current state
	ExitTransient = 6 // a retryable failure that stayed retryable
	ExitInternal  = 7 // anything else
)

// Error is an error that carries the exit code the process should use.
type Error struct {
	Code int
	Err  error
}

func (e *Error) Error() string {
	if e.Err == nil {
		return fmt.Sprintf("exit code %d", e.Code)
	}
	return e.Err.Error()
}

// Unwrap returns the cause of the error.
func (e *Error) Unwrap() error { return e.Err }

// ExitCode is the exit code of the error.
//
// It is the shape the lifecycle looks for: an error that carries a code
// keeps it, even when it holds a cancellation. The code of the tool wins
// over the cancellation, because the tool said what kind of problem it is.
func (e *Error) ExitCode() int { return e.Code }

// Errorf returns an error that makes the process exit with code.
//
// The error carries the code in the chain of causes, so the code is found
// in the error the process ends with, even when that error holds a
// cancellation: the code of the tool wins over the cancellation.
func Errorf(code int, format string, args ...any) error {
	return &Error{Code: code, Err: fmt.Errorf(format, args...)}
}

// ExitCode maps err to the exit code of the family.
//
// A nil error is a success. An error that carries a code uses that code.
// A cancelled context is a success: Ctrl+C is how the operator asked the
// process to stop. Anything else is ExitInternal.
func ExitCode(err error) int {
	if err == nil {
		return ExitOK
	}
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	if errors.Is(err, context.Canceled) {
		return ExitOK
	}
	return ExitInternal
}

// errExited is returned by Parse when the help or the version was printed
// and the process was asked to exit. The exit code is ExitOK.
var errExited = errors.New("cli: the command line asked to exit")

// errGlobalsNotFound is the error Parse returns when the globals it was
// given are not the ones in the command line.
var errGlobalsNotFound = errors.New("cli: the globals are not in the command line: embed cli.Globals in the root command struct")

// Parse parses args into target and returns the ready-to-run command.
//
// Parse loads the .env files, installs the standard flags, the app name
// and description, the version and the environment variable prefix, and
// binds the context the commands receive.
//
// The environment variables of the logging options are checked before the
// command line is read: an empty value means the default, and neither
// the case of the value nor the spaces around it matter. The environment
// of the process is not changed: the value is put in the shape the logger
// reads on the globals, after the parse.
//
// The flag of a logging option is read the same way: an empty value
// means the default, the case of the value and the spaces around it do
// not matter, and a value the logger does not know is a command line
// the user got wrong.
//
// It also builds the logger and installs it as slog.Default, so the log
// of the whole process goes to the stderr of the application. An
// application that wants another logger has to set it after Parse.
//
// The context is the one the application gives it through App.Parent. A
// nil App.Parent gives the standard of the family: a context that is
// cancelled when the process receives SIGINT or SIGTERM.
//
// A command line that cannot be parsed is reported on stderr in the format
// every tool in the family uses, and returned with the ExitUsage code. A
// tool that says what kind of problem it is — a Validate hook that returns
// a coded error — keeps that code, and the help is not offered for a
// problem the help cannot fix.
//
// A value in the environment of the logging options that is not a level or
// a format the logger knows is a fault in the configuration of the tool,
// not in the command line of the user: it is reported on stderr with the
// ExitConfig code, and the help is not offered for it either.
//
// A command line that the tool itself got wrong — no globals, or a struct
// kong cannot build — is reported on stderr as well, and returned with the
// ExitInternal code.
//
// The target must be a pointer to the root command struct, which embeds
// Globals.
//
// The Command is nil when the error is not nil: check the error before
// you use it, and call Command.Stop only when there is a Command.
func Parse(args []string, target any, app App) (*Command, error) {
	_, stderr := app.streams()

	// kong reads the name of the binary out of os.Args when it builds the
	// parser. A program that emptied os.Args would take the library down
	// with it, so it gets a name for the call.
	//
	// os.Args is process-wide, so this touches it for the length of the
	// call. It only happens when the process has no arguments at all.
	if len(os.Args) == 0 {
		saved := os.Args
		os.Args = []string{app.Name}
		defer func() { os.Args = saved }()
	}

	// A tool that leaves the name out still gets the name of the binary:
	// the help and the error messages are read by a person.
	if app.Name == "" && len(os.Args) > 0 && os.Args[0] != "" {
		app.Name = filepath.Base(os.Args[0])
	}

	// The .env files are loaded before the command line is parsed, so a
	// value in a file is a default that a flag can still override.
	files := app.EnvFiles
	if files == nil {
		files = defaultEnvFiles
	}
	loadEnv(app.Name, files, stderr)

	// The environment is checked the way the logger reads it: an empty
	// value is not a wrong value, it means the default, and neither the
	// case of the value nor the spaces around it matter. The environment
	// of the process is not touched: the value is put in the shape the
	// logger reads on the globals, after the parse.
	if err := checkEnv(app.EnvPrefix); err != nil {
		// The fault is in the configuration of the tool, not in the
		// command line of the user: the exit code is the one of a broken
		// configuration, and the help is not offered for a problem the
		// help cannot fix.
		_, _ = fmt.Fprintf(stderr, "%s: %v\n", app.Name, err)
		return nil, &Error{Code: ExitConfig, Err: err}
	}

	ctx, stop := processContext(app.Parent)

	parser, err := newParser(target, app, ctx)
	if err != nil {
		stop()
		_, _ = fmt.Fprintf(stderr, "%s: %v\n", app.Name, err)
		return nil, &Error{Code: ExitInternal, Err: err}
	}

	// The globals have to be the ones in the command line: kong fills
	// the copy that is in the struct it parses, so a copy in a
	// subcommand is filled instead of the one the logger is built from,
	// and the logging options would be ignored without a word.
	//
	// The copy is found in the target, so the tool does not have to point
	// at it.
	globals, err := globalsIn(target)
	if err != nil {
		stop()
		_, _ = fmt.Fprintf(stderr, "%s: %s\n", app.Name, err)
		return nil, &Error{Code: ExitInternal, Err: err}
	}

	kctx, err := parseArgs(parser, args)
	if err != nil {
		stop()
		if errors.Is(err, errExited) {
			return nil, err
		}
		_, _ = fmt.Fprintf(stderr, "%s: %v\n", app.Name, err)

		// The tool can say what kind of problem it is: a Validate hook
		// that returns a coded error keeps its code, and the help is
		// only useful for a command line the user got wrong.
		code := ExitUsage
		var coded *Error
		if errors.As(err, &coded) {
			code = coded.Code
		}
		if code == ExitUsage {
			_, _ = fmt.Fprintf(stderr, "Try '%s --help' for usage.\n", app.Name)
		}
		return nil, &Error{Code: code, Err: err}
	}

	// The value of the flag is put in the shape the logger reads it, so
	// the flag and the environment have the same rule: the case of the
	// value and the spaces around it do not matter. The value is put
	// back into the globals, so the tool reads the value the logger
	// uses.
	//
	// A value the logger does not know is left as it is: the logger
	// refuses it below, and the refusal is the answer.
	if l, err := logging.ParseLevel(globals.LogLevel); err == nil {
		globals.LogLevel = string(l)
	}
	if f, err := logging.ParseFormat(globals.LogFormat); err == nil {
		globals.LogFormat = string(f)
	}

	logger, err := logging.Setup(stderr, globals.LogLevel, globals.LogFormat)
	if err != nil {
		// The command line of the user got it wrong: the help is the
		// answer for a value that is not one of them.
		//
		// The value of the flag is put in the shape the logger reads it
		// before it gets here, so the case of the value and the spaces
		// around it do not matter, and the flag and the environment have
		// the same rule.
		stop()
		_, _ = fmt.Fprintf(stderr, "%s: %v\n", app.Name, err)
		_, _ = fmt.Fprintf(stderr, "Try '%s --help' for usage.\n", app.Name)
		return nil, &Error{Code: ExitUsage, Err: err}
	}

	return &Command{Context: ctx, Logger: logger, Kong: kctx, Stop: stop}, nil
}

// streams returns the two streams of the application, with the defaults
// filled in.
func (a App) streams() (stdout, stderr io.Writer) {
	stdout = a.Stdout
	if stdout == nil {
		stdout = os.Stdout
	}
	stderr = a.Stderr
	if stderr == nil {
		stderr = os.Stderr
	}
	return stdout, stderr
}

// newParser builds the kong parser for the command line.
//
// The list of levels and formats it accepts is in the tag of the field,
// and a test holds it to the list the logger has, so the two cannot
// drift apart.
//
// The version line is the name and the version. The name is never empty:
// Parse falls back to the name of the binary. The version is never empty
// either: Parse falls back to the package variable, which defaults to
// "dev".
func newParser(target any, app App, ctx context.Context) (*kong.Kong, error) {
	stdout, stderr := app.streams()
	v := app.Version
	if v == "" {
		v = Version
	}

	return kong.New(target,
		kong.Name(app.Name),
		kong.Description(app.Description),
		kong.Vars{"prefix": app.EnvPrefix, "version": app.Name + " " + v},
		kong.Writers(stdout, stderr),
		// kong asks the process to exit when it printed the help or the
		// version. The request is turned into an error so that the caller
		// decides what the process does.
		//
		// The panic is caught by parseArgs, so it has to happen on the
		// goroutine that parses. kong calls Exit from a hook, and it does
		// so on that goroutine today; a kong that exits from another one
		// would take the process down with it.
		kong.Exit(func(code int) { panic(exitRequest{code: code}) }),
		kong.BindTo(ctx, (*context.Context)(nil)),
	)
}

// processContext returns the context the command line is bound to, and the
// function that stops it.
//
// A nil parent means the standard of the family: the context is cancelled
// when the process receives SIGINT or SIGTERM.
//
// A parent means the application owns the life of the process. The context
// is a child of it, so cancelling the parent stops the command, and the
// application is the one that decides what the signals do.
func processContext(parent context.Context) (context.Context, context.CancelFunc) {
	if parent == nil {
		return lifecycle.SignalContext(context.Background())
	}
	return context.WithCancel(parent)
}

// globalsIn returns the copy of the globals that the command line fills.
//
// The globals are embedded in the root command struct, so the copy is
// found there: kong fills the copy of the globals that is in the struct
// it parses, so a copy in a subcommand is filled instead of the one the
// logger is built from, and the logging options would be ignored without
// a word.
//
// The copy is found by its address, so the check does not depend on the
// value of the options: an empty value is a value the logger knows (it
// means the default), and it cannot be mistaken for a copy that was
// never filled.
func globalsIn(target any) (*Globals, error) {
	v := reflect.ValueOf(target)
	if v.Kind() != reflect.Pointer || v.IsNil() {
		return nil, errGlobalsNotFound
	}
	v = v.Elem()
	if v.Kind() != reflect.Struct {
		return nil, errGlobalsNotFound
	}
	field := v.FieldByName("Globals")
	if !field.IsValid() || !field.CanAddr() {
		return nil, errGlobalsNotFound
	}
	globals, ok := field.Addr().Interface().(*Globals)
	if !ok {
		return nil, errGlobalsNotFound
	}
	return globals, nil
}

// exitRequest is the value kong's exit function panics with.
type exitRequest struct{ code int }

// parseArgs parses the arguments and turns kong's request to exit into an
// error instead of a process exit.
//
// The panic stops the parse where it is, so the help is printed and
// nothing else happens.
func parseArgs(parser *kong.Kong, args []string) (ctx *kong.Context, err error) {
	defer func() {
		r := recover()
		if r == nil {
			return
		}
		req, ok := r.(exitRequest)
		if !ok {
			panic(r) // not ours: let it through
		}
		ctx = nil
		err = &Error{Code: req.code, Err: errExited}
	}()
	ctx, err = parser.Parse(args)
	return ctx, err
}

// defaultEnvFiles are the files loaded when App.EnvFiles is nil.
var defaultEnvFiles = []string{".env.local", ".env"}

// byteOrderMark is the mark an editor puts at the front of a file when it
// writes UTF-8. The parser of godotenv does not know it.
const byteOrderMark = "\xef\xbb\xbf"

// loadEnv loads the files into the process environment.
//
// The rules are the same in every tool:
//
//   - The environment of the process wins over every file.
//   - An earlier file wins over a later one, so .env.local beats .env.
//   - A file that does not exist is not an error.
//   - A file that cannot be parsed is reported and skipped; the tool still runs.
//
// The files are loaded one at a time on purpose: the parser stops at the
// first broken file, and one broken .env.local must not keep the .env from
// being read.
//
// The content of a file is never written out. The file holds the secrets of
// the tool, and the error of the parser holds the content of the file: only
// the name of the file is safe to print.
func loadEnv(name string, files []string, stderr io.Writer) {
	for _, f := range files {
		// The file is named by the application, not by the user.
		content, err := os.ReadFile(f) // #nosec G304 -- the application names the file
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				_, _ = fmt.Fprintf(stderr, "%s: %s: %v\n", name, f, err)
			}
			continue
		}

		// A file that an editor wrote with a byte order mark starts with
		// three bytes the parser does not know.
		//
		// A dollar sign in a value is a dollar sign, not a reference to
		// another variable. The parser of godotenv expands $NAME against
		// the variables of the same file, and a name it does not know
		// becomes an empty string. The file holds the secrets of the
		// tool, so a secret must not be changed on the way in: a token
		// written as $OTHER_TOKEN would arrive empty, and a password
		// with a dollar sign in it would arrive shortened.
		//
		// Escaping the dollar sign keeps the value as the file writes
		// it.
		safe := bytes.ReplaceAll(content, []byte("$"), []byte(`\$`))
		vars, err := godotenv.UnmarshalBytes(bytes.TrimPrefix(safe, []byte(byteOrderMark)))
		if err != nil {
			// The error of the parser holds the content of the file.
			_, _ = fmt.Fprintf(stderr, "%s: %s: the file could not be read\n", name, f)
			continue
		}

		for key, value := range vars {
			// The escape is taken back out: the parser keeps it in a
			// value that is quoted with single quotes, and a dollar
			// sign in a value is a dollar sign.
			value = strings.ReplaceAll(value, `\$`, "$")

			// The environment of the process wins over every file.
			if _, ok := os.LookupEnv(key); ok {
				continue
			}
			_ = os.Setenv(key, value)
		}
	}
}

// checkEnv checks the environment variables of the logging options.
//
// The value is read the way the logger reads it: an empty value is not a
// wrong value, it means the default, and neither the case of the value
// nor the spaces around it matter.
//
// A value that is not a level or a format the logger knows is a fault in
// the configuration of the tool, not in the command line of the user.
//
// The environment of the process is not touched: the value is put in the
// shape the logger reads on the globals, after the parse.
func checkEnv(prefix string) error {
	for _, v := range []struct {
		name  string
		check func(string) error
	}{
		{prefix + logLevelEnv, func(s string) error {
			_, err := logging.ParseLevel(s)
			return err
		}},
		{prefix + logFormatEnv, func(s string) error {
			_, err := logging.ParseFormat(s)
			return err
		}},
	} {
		value, ok := os.LookupEnv(v.name)
		if !ok {
			continue
		}
		if err := v.check(value); err != nil {
			return fmt.Errorf("%s: %w", v.name, err)
		}
	}
	return nil
}
