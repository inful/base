// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"context"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/inful/base/internal/testutil"
	"github.com/inful/base/lifecycle"
	"github.com/inful/base/logging"
)

type testRunCmd struct {
	Pages int `name:"pages" default:"10"`
}

func (r *testRunCmd) Run(ctx context.Context, c *testCLI, logger *slog.Logger) error {
	c.ran = true
	c.pages = r.Pages
	return nil
}

// testServeCmd is the long-running command of the test tool: it
// supervises a service itself.
type testServeCmd struct {
	started chan struct{}
	stopped chan struct{}
}

func (s *testServeCmd) Run(ctx context.Context, c *testCLI, logger *slog.Logger) error {
	close(s.started)
	return lifecycle.Run(ctx, lifecycle.App{
		Logger: logger,
		Runners: []lifecycle.Runner{{
			Name: "worker",
			Run: func(ctx context.Context) error {
				<-ctx.Done()
				close(s.stopped)
				return ctx.Err()
			},
		}},
	})
}

type testCLI struct {
	Globals
	Version VersionFlag `name:"version" help:"Show the version and exit."`

	Run   testRunCmd   `cmd:"" default:"1"`
	Serve testServeCmd `cmd:""`

	ran   bool
	pages int
}

// parse is the call shape every tool in the family uses.
func parse(t *testing.T, args []string, c *testCLI, stdout, stderr *strings.Builder) (*Command, error) {
	t.Helper()
	return Parse(args, c, App{
		Name:        "testtool",
		Description: "A tool that is only used by the tests.",
		EnvPrefix:   "TESTTOOL_",
		Stdout:      stdout,
		Stderr:      stderr,
	})
}

func TestParseReadsTheLoggingFlags(t *testing.T) {
	cases := []struct {
		name       string
		args       []string
		envName    string
		envValue   string
		wantLevel  string
		wantFormat string
	}{
		{name: "defaults", wantLevel: "info", wantFormat: "text"},
		{name: "flags", args: []string{"--log-level=debug", "--log-format=json"}, wantLevel: "debug", wantFormat: "json"},
		{name: "environment", envName: "TESTTOOL_LOG_LEVEL", envValue: "warn", wantLevel: "warn", wantFormat: "text"},
		{name: "the flag wins over the environment", args: []string{"--log-level=error"}, envName: "TESTTOOL_LOG_LEVEL", envValue: "warn", wantLevel: "error", wantFormat: "text"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.envName != "" {
				t.Setenv(c.envName, c.envValue)
			}

			var stdout, stderr strings.Builder
			cli := &testCLI{}
			cmd, err := parse(t, c.args, cli, &stdout, &stderr)
			if err != nil {
				t.Fatalf("Parse: %v (stderr: %s)", err, stderr.String())
			}
			defer cmd.Stop()

			if cli.LogLevel != c.wantLevel {
				t.Errorf("LogLevel = %q, want %q", cli.LogLevel, c.wantLevel)
			}
			if cli.LogFormat != c.wantFormat {
				t.Errorf("LogFormat = %q, want %q", cli.LogFormat, c.wantFormat)
			}
		})
	}
}

// TestParseAcceptsALoggingVariableInAnyCase covers the rule of the
// family: the logger reads a level in any case, so the environment does
// too.
func TestParseAcceptsALoggingVariableInAnyCase(t *testing.T) {
	t.Setenv("TESTTOOL_LOG_LEVEL", "INFO")
	t.Setenv("TESTTOOL_LOG_FORMAT", "JSON")

	var c testCLI
	var stdout, stderr strings.Builder
	cmd, err := parse(t, nil, &c, &stdout, &stderr)
	if err != nil {
		t.Fatalf("Parse: %v (stderr: %s)", err, stderr.String())
	}
	defer cmd.Stop()

	if c.LogLevel != "info" {
		t.Errorf("LogLevel = %q, want %q", c.LogLevel, "info")
	}
	if c.LogFormat != "json" {
		t.Errorf("LogFormat = %q, want %q", c.LogFormat, "json")
	}
}

// TestParseAcceptsALoggingVariableWithSpacesAroundIt covers the other
// half of the rule of the family: the logger trims the spaces around a
// value, so the environment does too.
func TestParseAcceptsALoggingVariableWithSpacesAroundIt(t *testing.T) {
	t.Setenv("TESTTOOL_LOG_LEVEL", " debug ")
	t.Setenv("TESTTOOL_LOG_FORMAT", "\tjson\n")

	var c testCLI
	var stdout, stderr strings.Builder
	cmd, err := parse(t, nil, &c, &stdout, &stderr)
	if err != nil {
		t.Fatalf("Parse: %v (stderr: %s)", err, stderr.String())
	}
	defer cmd.Stop()

	if c.LogLevel != "debug" {
		t.Errorf("LogLevel = %q, want %q", c.LogLevel, "debug")
	}
	if c.LogFormat != "json" {
		t.Errorf("LogFormat = %q, want %q", c.LogFormat, "json")
	}
}

// TestParseAcceptsALoggingVariableWithOnlySpaces covers the last half
// of the rule of the family: a value that holds only spaces is the same
// thing as an empty one, it means the default.
func TestParseAcceptsALoggingVariableWithOnlySpaces(t *testing.T) {
	t.Setenv("TESTTOOL_LOG_LEVEL", "   ")
	t.Setenv("TESTTOOL_LOG_FORMAT", "\t\n ")

	var c testCLI
	var stdout, stderr strings.Builder
	cmd, err := parse(t, nil, &c, &stdout, &stderr)
	if err != nil {
		t.Fatalf("Parse: %v (stderr: %s)", err, stderr.String())
	}
	defer cmd.Stop()

	if c.LogLevel != "info" {
		t.Errorf("LogLevel = %q, want %q", c.LogLevel, "info")
	}
	if c.LogFormat != "text" {
		t.Errorf("LogFormat = %q, want %q", c.LogFormat, "text")
	}
}

// TestParseAcceptsAnEmptyLoggingVariable covers the rule of the family:
// an empty value is not a wrong value, it means the default.
func TestParseAcceptsAnEmptyLoggingVariable(t *testing.T) {
	t.Setenv("TESTTOOL_LOG_LEVEL", "")
	t.Setenv("TESTTOOL_LOG_FORMAT", "")

	var c testCLI
	var stdout, stderr strings.Builder
	cmd, err := parse(t, nil, &c, &stdout, &stderr)
	if err != nil {
		t.Fatalf("Parse: %v (stderr: %s)", err, stderr.String())
	}
	defer cmd.Stop()

	if c.LogLevel != "info" {
		t.Errorf("LogLevel = %q, want %q", c.LogLevel, "info")
	}
	if c.LogFormat != "text" {
		t.Errorf("LogFormat = %q, want %q", c.LogFormat, "text")
	}
}

// TestParseAcceptsAnEmptyLoggingVariableInAFile covers the same rule
// when the empty value comes from a .env file.
func TestParseAcceptsAnEmptyLoggingVariableInAFile(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("TESTTOOL_LOG_LEVEL=\nTESTTOOL_LOG_FORMAT=\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The file puts the variables in the environment of the process, and
	// nothing removes them again. The cleanup does, so the next test does
	// not see what this one left behind.
	for _, name := range []string{"TESTTOOL_LOG_LEVEL", "TESTTOOL_LOG_FORMAT"} {
		t.Cleanup(func() { _ = os.Unsetenv(name) })
	}

	var c testCLI
	var stdout, stderr strings.Builder
	cmd, err := parse(t, nil, &c, &stdout, &stderr)
	if err != nil {
		t.Fatalf("Parse: %v (stderr: %s)", err, stderr.String())
	}
	defer cmd.Stop()

	if c.LogLevel != "info" {
		t.Errorf("LogLevel = %q, want %q", c.LogLevel, "info")
	}
	if c.LogFormat != "text" {
		t.Errorf("LogFormat = %q, want %q", c.LogFormat, "text")
	}
}

// TestParseDoesNotChangeTheEnvironmentOfTheProcess holds the promise of
// the environment: the library reads the variables of the logging
// options, it does not write them.
//
// The variables used to be put in the shape the logger reads, in the
// environment of the process: LOG_LEVEL=DEBUG became LOG_LEVEL=debug, and
// an empty one was taken out of the way. Every child process inherited
// the change.
func TestParseDoesNotChangeTheEnvironmentOfTheProcess(t *testing.T) {
	t.Setenv("TESTTOOL_LOG_LEVEL", "DEBUG")
	t.Setenv("TESTTOOL_LOG_FORMAT", "")

	var c testCLI
	var stdout, stderr strings.Builder
	cmd, err := parse(t, nil, &c, &stdout, &stderr)
	if err != nil {
		t.Fatalf("Parse: %v (stderr: %s)", err, stderr.String())
	}
	defer cmd.Stop()

	if got := os.Getenv("TESTTOOL_LOG_LEVEL"); got != "DEBUG" {
		t.Errorf("TESTTOOL_LOG_LEVEL = %q, want %q: the environment is the one the application gave", got, "DEBUG")
	}
	if _, ok := os.LookupEnv("TESTTOOL_LOG_FORMAT"); !ok {
		t.Error("the empty variable was taken out of the environment")
	}

	// The globals hold the value in the shape the logger reads.
	if c.LogLevel != "debug" {
		t.Errorf("LogLevel = %q, want %q", c.LogLevel, "debug")
	}
	if c.LogFormat != "text" {
		t.Errorf("LogFormat = %q, want %q", c.LogFormat, "text")
	}
}

// TestParseAcceptsALoggingFlagInAnyCase covers the rule of the family
// on the side of the command line: the logger reads a level in any case,
// so the flag does too.
//
// The flag and the environment are the same option in two places, and
// they used to have two rules: the environment took the value in any
// case, the flag did not.
func TestParseAcceptsALoggingFlagInAnyCase(t *testing.T) {
	cases := []struct {
		name       string
		args       []string
		wantLevel  string
		wantFormat string
	}{
		{name: "the level in capitals", args: []string{"--log-level=DEBUG"}, wantLevel: "debug", wantFormat: "text"},
		{name: "the level with spaces around it", args: []string{"--log-level= debug "}, wantLevel: "debug", wantFormat: "text"},
		{name: "the format in capitals", args: []string{"--log-format=JSON"}, wantLevel: "info", wantFormat: "json"},
		{name: "the format with spaces around it", args: []string{"--log-format= json "}, wantLevel: "info", wantFormat: "json"},
		{name: "an empty level is the default", args: []string{"--log-level="}, wantLevel: "info", wantFormat: "text"},
		{name: "an empty format is the default", args: []string{"--log-format="}, wantLevel: "info", wantFormat: "text"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var cli testCLI
			var stdout, stderr strings.Builder
			cmd, err := parse(t, c.args, &cli, &stdout, &stderr)
			if err != nil {
				t.Fatalf("Parse: %v (stderr: %s)", err, stderr.String())
			}
			defer cmd.Stop()

			if cli.LogLevel != c.wantLevel {
				t.Errorf("LogLevel = %q, want %q", cli.LogLevel, c.wantLevel)
			}
			if cli.LogFormat != c.wantFormat {
				t.Errorf("LogFormat = %q, want %q", cli.LogFormat, c.wantFormat)
			}
		})
	}
}

// TestParseKeepsADollarSignInAnEnvFile covers the rule of the .env
// files: the value in the file is the value the tool gets.
//
// The parser of godotenv expands $NAME against the variables of the same
// file, and a name it does not know becomes an empty string. A secret
// with a dollar sign in it was shortened on the way in, and a token
// written as $OTHER_TOKEN arrived empty.
func TestParseKeepsADollarSignInAnEnvFile(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	content := "TESTTOOL_PASSWORD=pa$WORD\n" +
		"TESTTOOL_TOKEN=abc$SECRET123\n" +
		"TESTTOOL_QUOTED='pa$WORD'\n" +
		"TESTTOOL_PLAIN=plain\n"
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	var c testCLI
	var stdout, stderr strings.Builder
	cmd, err := parse(t, nil, &c, &stdout, &stderr)
	if err != nil {
		t.Fatalf("Parse: %v (stderr: %s)", err, stderr.String())
	}
	defer cmd.Stop()

	for key, want := range map[string]string{
		"TESTTOOL_PASSWORD": "pa$WORD",
		"TESTTOOL_TOKEN":    "abc$SECRET123",
		"TESTTOOL_QUOTED":   "pa$WORD",
		"TESTTOOL_PLAIN":    "plain",
	} {
		if got := os.Getenv(key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
		// The files are loaded into the environment of the process, so
		// the variables stay for the other tests.
		t.Cleanup(func() { _ = os.Unsetenv(key) })
	}
}

func TestParseRejectsAnUnknownLogLevel(t *testing.T) {
	var stdout, stderr strings.Builder
	_, err := parse(t, []string{"--log-level=verbose"}, &testCLI{}, &stdout, &stderr)
	if err == nil {
		t.Fatal("Parse accepted an unknown log level")
	}
	if got := ExitCode(err); got != ExitUsage {
		t.Errorf("exit code = %d, want %d", got, ExitUsage)
	}
	if !strings.Contains(stderr.String(), "testtool:") {
		t.Errorf("stderr = %q, want it to name the tool", stderr.String())
	}
	if !strings.Contains(stderr.String(), "--help") {
		t.Errorf("stderr = %q, want it to point at the help", stderr.String())
	}
}

// TestParseInstallsTheLoggerAsTheDefault holds the promise of the doc of
// Parse: the logger it builds is the one the whole process writes to, and
// it goes to the stderr of the application.
//
// A tool that logs through another logger writes its lines in another
// shape, and nothing says so.
func TestParseInstallsTheLoggerAsTheDefault(t *testing.T) {
	previous := slog.Default()
	previousOutput := log.Writer()
	t.Cleanup(func() {
		slog.SetDefault(previous)
		log.SetOutput(previousOutput)
	})

	var c testCLI
	var stdout, stderr strings.Builder
	cmd, err := parse(t, nil, &c, &stdout, &stderr)
	if err != nil {
		t.Fatalf("Parse: %v (stderr: %s)", err, stderr.String())
	}
	defer cmd.Stop()

	if slog.Default() != cmd.Logger {
		t.Error("Parse did not install the logger as slog.Default")
	}

	slog.Info("hello")
	if !strings.Contains(stderr.String(), "msg=hello") {
		t.Errorf("stderr = %q, want the log of the process", stderr.String())
	}
}

func TestParsePrintsTheHelpAndExitsWithZero(t *testing.T) {
	var stdout, stderr strings.Builder
	_, err := parse(t, []string{"--help"}, &testCLI{}, &stdout, &stderr)
	if err == nil {
		t.Fatal("Parse returned no error after the help was printed")
	}
	if got := ExitCode(err); got != ExitOK {
		t.Errorf("exit code = %d, want %d", got, ExitOK)
	}
	if !strings.Contains(stdout.String(), "Usage: testtool") {
		t.Errorf("stdout = %q, want it to contain the usage", stdout.String())
	}
	if stderr.String() != "" {
		t.Errorf("stderr = %q, want it empty", stderr.String())
	}
}

func TestParsePrintsTheVersion(t *testing.T) {
	var stdout, stderr strings.Builder
	_, err := parse(t, []string{"--version"}, &testCLI{}, &stdout, &stderr)
	if err == nil {
		t.Fatal("Parse returned no error after the version was printed")
	}
	if got := ExitCode(err); got != ExitOK {
		t.Errorf("exit code = %d, want %d", got, ExitOK)
	}
	if !strings.Contains(stdout.String(), "testtool "+Version) {
		t.Errorf("stdout = %q, want it to contain %q", stdout.String(), "testtool "+Version)
	}
}

func TestParseRunsTheSelectedCommand(t *testing.T) {
	var stdout, stderr strings.Builder
	cli := &testCLI{}
	cmd, err := parse(t, []string{"run", "--pages=3"}, cli, &stdout, &stderr)
	if err != nil {
		t.Fatalf("Parse: %v (stderr: %s)", err, stderr.String())
	}
	defer cmd.Stop()

	if err := cmd.Run(cli); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !cli.ran {
		t.Error("the command did not run")
	}
	if cli.pages != 3 {
		t.Errorf("pages = %d, want 3", cli.pages)
	}
}

func TestParseCancelsTheContextOnInterrupt(t *testing.T) {
	var stdout, stderr strings.Builder
	cmd, err := parse(t, nil, &testCLI{}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	defer cmd.Stop()

	if cmd.Context == nil {
		t.Fatal("the command carries no context")
	}
	testutil.SendInterrupt(t)
	select {
	case <-cmd.Context.Done():
	case <-time.After(time.Second):
		t.Fatal("the context was not cancelled by SIGINT")
	}
}

func TestParseLoadsTheEnvFiles(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	// godotenv sets the variables in the process environment, and nothing
	// removes them again. The cleanup does, so the next test does not see
	// what this one left behind.
	for _, name := range []string{"LOCAL", "SHARED", "BOTH"} {
		t.Cleanup(func() { _ = os.Unsetenv(name) })
	}

	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("SHARED=from-env\nBOTH=from-env\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".env.local"), []byte("LOCAL=from-local\nBOTH=from-local\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr strings.Builder
	cmd, err := parse(t, nil, &testCLI{}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	defer cmd.Stop()

	if got := os.Getenv("LOCAL"); got != "from-local" {
		t.Errorf("LOCAL = %q, want %q", got, "from-local")
	}
	if got := os.Getenv("SHARED"); got != "from-env" {
		t.Errorf("SHARED = %q, want %q", got, "from-env")
	}
	// The later file wins over the earlier one.
	if got := os.Getenv("BOTH"); got != "from-local" {
		t.Errorf("BOTH = %q, want %q", got, "from-local")
	}
}

func TestParseKeepsTheEnvironmentOverTheFiles(t *testing.T) {
	t.Setenv("TESTTOOL_WINS", "from-the-environment")

	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("TESTTOOL_WINS=from-the-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr strings.Builder
	cmd, err := parse(t, nil, &testCLI{}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	defer cmd.Stop()

	if got := os.Getenv("TESTTOOL_WINS"); got != "from-the-environment" {
		t.Errorf("TESTTOOL_WINS = %q, want the value of the environment", got)
	}
}

func TestParseSaysNothingAboutAMissingEnvFile(t *testing.T) {
	t.Chdir(t.TempDir())

	var stdout, stderr strings.Builder
	cmd, err := parse(t, nil, &testCLI{}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	defer cmd.Stop()

	if stderr.String() != "" {
		t.Errorf("stderr = %q, want it empty: a missing .env is not an error", stderr.String())
	}
}

// TestAServeSubcommandCanSuperviseAServiceItself is the shape of a tool
// that has both a one-shot command and a long-running one.
//
// The context that the subcommand receives is the one that Parse handed
// over, so the subcommand can supervise its own service with it: the
// signal that stops the process reaches the runner.
func TestAServeSubcommandCanSuperviseAServiceItself(t *testing.T) {
	var c testCLI
	c.Serve.started = make(chan struct{})
	c.Serve.stopped = make(chan struct{})

	var stdout, stderr strings.Builder
	cmd, err := Parse([]string{"serve"}, &c, App{
		Name:   "testtool",
		Stdout: &stdout,
		Stderr: &stderr,
	})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	defer cmd.Stop()

	done := make(chan error, 1)
	go func() { done <- cmd.Run(&c) }()

	select {
	case <-c.Serve.started:
	case <-time.After(2 * time.Second):
		t.Fatal("the serve command did not start")
	}

	// The process is asked to stop, the way an operator does it.
	testutil.SendInterrupt(t)

	select {
	case err := <-done:
		if err != nil {
			t.Errorf("the serve command returned %v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the serve command did not return")
	}

	select {
	case <-c.Serve.stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("the runner was not stopped")
	}
}

// TestTheApplicationOwnsTheProcessContext checks that a context the
// application supplies is the one the command is bound to. Cancelling it
// stops the command, and no signal is involved: the application handles
// the signals it cares about.
func TestTheApplicationOwnsTheProcessContext(t *testing.T) {
	var c testCLI
	c.Serve.started = make(chan struct{})
	c.Serve.stopped = make(chan struct{})

	parent, cancel := context.WithCancel(context.Background())
	defer cancel()

	var stdout, stderr strings.Builder
	cmd, err := Parse([]string{"serve"}, &c, App{
		Name:   "testtool",
		Parent: parent,
		Stdout: &stdout,
		Stderr: &stderr,
	})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	defer cmd.Stop()

	done := make(chan error, 1)
	go func() { done <- cmd.Run(&c) }()

	select {
	case <-c.Serve.started:
	case <-time.After(2 * time.Second):
		t.Fatal("the serve command did not start")
	}

	// The application stops the process.
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Errorf("the serve command returned %v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the serve command did not return")
	}

	select {
	case <-c.Serve.stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("the runner was not stopped")
	}
}

// TestStopDoesNotTouchTheContextOfTheApplication is the other half of the
// ownership: Stop belongs to the command, not to the application.
func TestStopDoesNotTouchTheContextOfTheApplication(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()

	var c testCLI
	var stdout, stderr strings.Builder
	cmd, err := Parse(nil, &c, App{
		Name:   "testtool",
		Parent: parent,
		Stdout: &stdout,
		Stderr: &stderr,
	})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	cmd.Stop()
	if err := parent.Err(); err != nil {
		t.Errorf("the context of the application was cancelled: %v", err)
	}
	if cmd.Context.Err() == nil {
		t.Error("the context of the command is still alive")
	}
}

// TestParseReportsAGlobalsThatIsMissing checks the one thing Parse cannot
// do without: the place to put the parsed logging options.
//
// The globals are found in the target, so a target that does not embed
// them has nowhere to put them, and the parse says so.
func TestParseReportsAGlobalsThatIsMissing(t *testing.T) {
	var c struct {
		Config string `name:"config"`
	}
	var stdout, stderr strings.Builder
	_, err := Parse(nil, &c, App{
		Name:   "testtool",
		Stdout: &stdout,
		Stderr: &stderr,
	})
	if err == nil {
		t.Fatal("Parse accepted a command line without the globals")
	}
	if got := ExitCode(err); got != ExitInternal {
		t.Errorf("exit code = %d, want %d", got, ExitInternal)
	}
	if !strings.Contains(stderr.String(), "embed cli.Globals in the root command struct") {
		t.Errorf("stderr = %q, want it to say what is wrong", stderr.String())
	}
}

// TestParseReportsACommandLineItCannotBuild covers the other failure of
// the parse: the command line of the tool is not one kong can build.
//
// The failure is in the tool, not in what the user typed, so the help is
// no use. The reason still has to be on the stderr: a tool that exits
// with a code and prints nothing leaves the reader with nothing.
func TestParseReportsACommandLineItCannotBuild(t *testing.T) {
	// The globals are in the root command and in the subcommand, so the
	// flag --log-level is there twice.
	var c struct {
		Globals
		Run struct {
			Globals
		} `cmd:"" default:"1"`
	}

	var stdout, stderr strings.Builder
	_, err := Parse(nil, &c, App{
		Name:   "testtool",
		Stdout: &stdout,
		Stderr: &stderr,
	})
	if err == nil {
		t.Fatal("Parse accepted a command line with the globals twice")
	}
	if got := ExitCode(err); got != ExitInternal {
		t.Errorf("exit code = %d, want %d", got, ExitInternal)
	}
	if !strings.Contains(stderr.String(), "duplicate flag") {
		t.Errorf("stderr = %q, want it to say what is wrong", stderr.String())
	}
}

// TestParseReportsAnEnvFileThatCannotBeParsed covers the branch where a
// .env file is there but cannot be parsed.
// crashCmd is a command that panics.
type crashCmd struct{}

func (p *crashCmd) Run(ctx context.Context, c *crashCLI, logger *slog.Logger) error {
	panic("the command is broken")
}

// crashCLI is a tool with a command that panics.
type crashCLI struct {
	Globals
	Crash crashCmd `cmd:"" default:"1"`
}

// TestTheCommandThatPanicsIsAFailureOfTheTool holds the promise of the
// exit codes: a crash is a failure of the tool, and the code of the
// family for a failure is 7.
//
// Go ends a process that panics with 2, and the family reads 2 as "the
// configuration is missing or invalid", so an operator would go looking
// at the configuration of a tool that crashed in its code.
func TestTheCommandThatPanicsIsAFailureOfTheTool(t *testing.T) {
	var c crashCLI
	var stdout, stderr strings.Builder
	cmd, err := Parse(nil, &c, App{
		Name:   "testtool",
		Stdout: &stdout,
		Stderr: &stderr,
	})
	if err != nil {
		t.Fatalf("Parse: %v (stderr: %s)", err, stderr.String())
	}
	defer cmd.Stop()

	err = cmd.Run(&c)
	if err == nil {
		t.Fatal("the panic of the command was not caught")
	}
	if got := ExitCode(err); got != ExitInternal {
		t.Errorf("exit code = %d, want %d", got, ExitInternal)
	}
	if !strings.Contains(stderr.String(), "the command panicked") {
		t.Errorf("stderr = %q, want it to say the command panicked", stderr.String())
	}
	if !strings.Contains(stderr.String(), "the command is broken") {
		t.Errorf("stderr = %q, want it to have the panic", stderr.String())
	}
	if !strings.Contains(stderr.String(), "stack=") {
		t.Errorf("stderr = %q, want it to have the stack of the panic", stderr.String())
	}
}

// TestGlobalsInFindsTheCopyInTheRoot holds the promise of the globals
// lookup: the copy that kong fills is the one in the root command struct,
// and a target that has no globals is refused.
func TestGlobalsInFindsTheCopyInTheRoot(t *testing.T) {
	var c testCLI
	globals, err := globalsIn(&c)
	if err != nil {
		t.Fatalf("globalsIn: %v", err)
	}
	if globals != &c.Globals {
		t.Error("the copy that was found is not the one in the struct")
	}

	for name, target := range map[string]any{
		"no target":                       nil,
		"a nil pointer":                   (*testCLI)(nil),
		"not a pointer":                   testCLI{},
		"a pointer to no struct":          new(int),
		"a struct without the globals":    struct{ Config string }{},
		"a field that is not the globals": struct{ Globals string }{},
	} {
		if _, err := globalsIn(target); err == nil {
			t.Errorf("globalsIn accepted %s", name)
		}
	}
}

func TestParseReportsAnEnvFileThatCannotBeParsed(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("this is not a variable\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var c testCLI
	var stdout, stderr strings.Builder
	cmd, err := Parse(nil, &c, App{
		Name:   "testtool",
		Stdout: &stdout,
		Stderr: &stderr,
	})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	defer cmd.Stop()

	if !strings.Contains(stderr.String(), ".env") {
		t.Errorf("stderr = %q, want it to name the file", stderr.String())
	}
}

// TestParseReportsAnEnvFileThatCannotBeRead covers the branch where the
// file is there but cannot be read: the tool says so and goes on.
func TestParseReportsAnEnvFileThatCannotBeRead(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	// A directory where the file should be: it cannot be read.
	if err := os.Mkdir(filepath.Join(dir, ".env"), 0o750); err != nil {
		t.Fatal(err)
	}

	var c testCLI
	var stdout, stderr strings.Builder
	cmd, err := Parse(nil, &c, App{
		Name:   "testtool",
		Stdout: &stdout,
		Stderr: &stderr,
	})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	defer cmd.Stop()

	if !strings.Contains(stderr.String(), ".env") {
		t.Errorf("stderr = %q, want it to name the file", stderr.String())
	}
}

// TestParseDoesNotPrintTheContentOfABrokenEnvFile holds the promise of
// the loader: the content of a file is never written out. The file holds
// the secrets of the tool, and the error of the parser holds the content
// of the file.
func TestParseDoesNotPrintTheContentOfABrokenEnvFile(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	const secret = "s3cr3t-token"
	if err := os.WriteFile(filepath.Join(dir, ".env"),
		[]byte("TESTTOOL-DB=postgres://x\nTESTTOOL_API_TOKEN="+secret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var c testCLI
	var stdout, stderr strings.Builder
	cmd, err := Parse(nil, &c, App{
		Name:   "testtool",
		Stdout: &stdout,
		Stderr: &stderr,
	})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	defer cmd.Stop()

	if strings.Contains(stderr.String(), secret) {
		t.Errorf("stderr = %q, want it without the content of the file", stderr.String())
	}
	if !strings.Contains(stderr.String(), ".env") {
		t.Errorf("stderr = %q, want it to name the file", stderr.String())
	}
}

// TestParseReadsAnEnvFileWithAByteOrderMark covers the file an editor
// wrote with a byte order mark: the mark is taken off before the parser
// sees it, so the file is read.
func TestParseReadsAnEnvFileWithAByteOrderMark(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	content := append([]byte("\xef\xbb\xbf"), []byte("TESTTOOL_LOG_LEVEL=debug\n")...)
	if err := os.WriteFile(filepath.Join(dir, ".env"), content, 0o600); err != nil {
		t.Fatal(err)
	}
	// The file puts the variable in the environment of the process, and
	// nothing removes it again. The cleanup does, so the next test does
	// not see what this one left behind.
	t.Cleanup(func() { _ = os.Unsetenv("TESTTOOL_LOG_LEVEL") })

	var c testCLI
	var stdout, stderr strings.Builder
	cmd, err := Parse(nil, &c, App{
		Name:      "testtool",
		EnvPrefix: "TESTTOOL_",
		Stdout:    &stdout,
		Stderr:    &stderr,
	})
	if err != nil {
		t.Fatalf("Parse: %v (stderr: %s)", err, stderr.String())
	}
	defer cmd.Stop()

	if c.LogLevel != "debug" {
		t.Errorf("LogLevel = %q, want %q", c.LogLevel, "debug")
	}
}

// validateCLI is a command line whose hook says what kind of problem it
// is.
type validateCLI struct {
	Globals
}

func (c *validateCLI) Validate() error {
	return Errorf(ExitConfig, "the configuration file is broken")
}

// TestParseKeepsTheCodeOfTheTool holds the promise of the exit codes: a
// tool that says what kind of problem it is keeps its code, and the help
// is not offered for a problem the help cannot fix.
func TestParseKeepsTheCodeOfTheTool(t *testing.T) {
	var c validateCLI
	var stdout, stderr strings.Builder
	_, err := Parse(nil, &c, App{
		Name:   "testtool",
		Stdout: &stdout,
		Stderr: &stderr,
	})
	if err == nil {
		t.Fatal("Parse accepted a command line the tool refused")
	}
	if got := ExitCode(err); got != ExitConfig {
		t.Errorf("exit code = %d, want %d: the tool said what kind of problem it is", got, ExitConfig)
	}
	if strings.Contains(stderr.String(), "--help") {
		t.Errorf("stderr = %q, want it without the help: it cannot fix the problem", stderr.String())
	}
}

// TestParseFallsBackToTheNameOfTheBinary covers a tool that leaves the
// name out: the help and the errors still name the binary, so the person
// reading them knows which tool they are looking at.
func TestParseFallsBackToTheNameOfTheBinary(t *testing.T) {
	var c testCLI
	var stdout, stderr strings.Builder
	_, err := Parse([]string{"--nope"}, &c, App{
		Stdout: &stdout,
		Stderr: &stderr,
	})
	if err == nil {
		t.Fatal("Parse accepted an unknown flag")
	}
	want := filepath.Base(os.Args[0])
	if !strings.Contains(stderr.String(), want) {
		t.Errorf("stderr = %q, want it to name %q", stderr.String(), want)
	}
}

// TestParseWithoutArguments covers a process that has no arguments at
// all: there is no name of the binary to fall back to, and the tool
// still starts.
func TestParseWithoutArguments(t *testing.T) {
	old := os.Args
	os.Args = []string{}
	t.Cleanup(func() { os.Args = old })

	var c testCLI
	var stdout, stderr strings.Builder
	cmd, err := Parse(nil, &c, App{
		Stdout: &stdout,
		Stderr: &stderr,
	})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	defer cmd.Stop()
}

// TestParseWithAnEmptyEnvFileListLoadsNothing checks the switch that
// keeps a tool from reading the working directory: an empty list loads
// no file at all.
//
// The difference between an empty list and no list is small and the
// consequence of getting it wrong is large, so it is held down by a
// test.
func TestParseWithAnEmptyEnvFileListLoadsNothing(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("NOT_LOADED=from-the-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Unsetenv("NOT_LOADED") })

	var c testCLI
	var stdout, stderr strings.Builder
	cmd, err := Parse(nil, &c, App{
		Name:     "testtool",
		EnvFiles: []string{},
		Stdout:   &stdout,
		Stderr:   &stderr,
	})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	defer cmd.Stop()

	if got := os.Getenv("NOT_LOADED"); got != "" {
		t.Errorf("NOT_LOADED = %q, want it empty: an empty list loads nothing", got)
	}
}

// TestTheVersionLineHasNoStraySpaces covers the --version output when
// the application leaves out the version.
func TestTheVersionLineHasNoStraySpaces(t *testing.T) {
	cases := []struct {
		name    string
		app     string
		version string
		want    string
	}{
		{name: "both", app: "testtool", version: "v1.2.3", want: "testtool v1.2.3"},
		{name: "no version", app: "testtool", version: "", want: "testtool " + Version},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var cli testCLI
			var stdout, stderr strings.Builder
			_, err := Parse([]string{"--version"}, &cli, App{
				Name:    c.app,
				Version: c.version,
				Stdout:  &stdout,
				Stderr:  &stderr,
			})
			if err == nil {
				t.Fatal("Parse returned no error after the version was printed")
			}
			if got := strings.TrimSpace(stdout.String()); got != c.want {
				t.Errorf("version = %q, want %q", got, c.want)
			}
		})
	}
}

// TestParseReportsATargetThatIsNotACommandLine covers the branch where the
// target is not something kong can parse into.
func TestParseReportsATargetThatIsNotACommandLine(t *testing.T) {
	var stdout, stderr strings.Builder
	_, err := Parse(nil, "not a command line", App{
		Name:   "testtool",
		Stdout: &stdout,
		Stderr: &stderr,
	})
	if err == nil {
		t.Fatal("Parse accepted a target that is not a command line")
	}
	if got := ExitCode(err); got != ExitInternal {
		t.Errorf("exit code = %d, want %d", got, ExitInternal)
	}
}

// TestParseWritesToTheStandardStreamsWhenItIsGivenNone covers the
// defaults for the two streams.
func TestParseWritesToTheStandardStreamsWhenItIsGivenNone(t *testing.T) {
	var c testCLI
	cmd, err := Parse(nil, &c, App{
		Name: "testtool",
	})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	defer cmd.Stop()
}

// panicCLI is a command line whose hook explodes.
type panicCLI struct {
	Globals
}

func (c *panicCLI) AfterApply() error {
	panic("the application exploded")
}

// TestParseLetsAPanicOfTheApplicationThrough makes sure that the panic
// that catches kong's request to exit does not swallow a panic of the
// application.
func TestParseLetsAPanicOfTheApplicationThrough(t *testing.T) {
	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("the panic of the application was swallowed")
		}
	}()

	var c panicCLI
	var stdout, stderr strings.Builder
	_, _ = Parse(nil, &c, App{
		Name:   "testtool",
		Stdout: &stdout,
		Stderr: &stderr,
	})
}

// TestAnErrorWithoutACauseStillHasAMessage covers the error type when it
// is built without a cause.
func TestAnErrorWithoutACauseStillHasAMessage(t *testing.T) {
	err := &Error{Code: ExitConfig}
	if err.Error() == "" {
		t.Error("the error has no message")
	}
	if got := ExitCode(err); got != ExitConfig {
		t.Errorf("exit code = %d, want %d", got, ExitConfig)
	}
}

// TestTheTagAndTheLevelsAgree pins the list of levels and formats the
// help of the command line names to the list the logger understands.
//
// The two lists live in different places: the help of the field carries
// the one of the command line, and the logger has its own. If they
// drift, the help names a value the logger refuses, and the tool fails
// with a message about a value it just took.
func TestTheTagAndTheLevelsAgree(t *testing.T) {
	typ := reflect.TypeOf(Globals{})

	for name, list := range map[string]string{
		"LogLevel":  logging.Levels,
		"LogFormat": logging.Formats,
	} {
		tag := field(t, typ, name).Tag.Get("kong")
		if !strings.Contains(tag, list) {
			t.Errorf("the help of %s does not name %q: %q", name, list, tag)
		}
	}

	// Every value the command line takes has to be one the logger takes,
	// and the message the logger prints has to name them all: a message
	// that leaves one out tells the user it does not work.
	for _, value := range strings.Split(logging.Levels, ", ") {
		if _, err := logging.ParseLevel(value); err != nil {
			t.Errorf("the command line accepts %q but the logger does not: %v", value, err)
		}
	}
	_, err := logging.ParseLevel("nope")
	for _, value := range strings.Split(logging.Levels, ", ") {
		if !strings.Contains(err.Error(), value) {
			t.Errorf("the message %q does not name %q", err, value)
		}
	}
}

// field returns the struct field with the given name.
func field(t *testing.T, typ reflect.Type, name string) reflect.StructField {
	t.Helper()
	f, ok := typ.FieldByName(name)
	if !ok {
		t.Fatalf("the struct has no field %s", name)
	}
	return f
}

// TestParseReportsGlobalsThatAreNotInTheCommandLine covers the case
// where the globals are in a subcommand: kong fills that copy, the
// logger is built from the other one, and the logging options would be
// ignored without a word.
func TestParseReportsGlobalsThatAreNotInTheCommandLine(t *testing.T) {
	type subCmd struct {
		Globals
	}
	var c struct {
		Config string `name:"config"`
		Run    subCmd `cmd:"" default:"1"`
	}

	var stdout, stderr strings.Builder
	_, err := Parse([]string{"run", "--log-level=debug"}, &c, App{
		Name:   "testtool",
		Stdout: &stdout,
		Stderr: &stderr,
	})
	if err == nil {
		t.Fatal("Parse accepted globals that are not in the command line")
	}
	if got := ExitCode(err); got != ExitInternal {
		t.Errorf("exit code = %d, want %d", got, ExitInternal)
	}
	if !strings.Contains(stderr.String(), "embed cli.Globals in the root command struct") {
		t.Errorf("stderr = %q, want it to say what is wrong", stderr.String())
	}
}

// TestTheEnvNamesMatchTheTags holds the names of the environment
// variables of the logging options in the code and in the tags together.
//
// Parse takes an empty variable out of the way before the parse, so it
// has to be the same variable that kong reads.
func TestTheEnvNamesMatchTheTags(t *testing.T) {
	typ := reflect.TypeOf(Globals{})
	for name, env := range map[string]string{
		"LogLevel":  logLevelEnv,
		"LogFormat": logFormatEnv,
	} {
		tag := field(t, typ, name).Tag.Get("kong")
		if !strings.Contains(tag, "env='${prefix=}"+env+"'") {
			t.Errorf("the tag of %s does not name %s: %q", name, env, tag)
		}
	}
}

// readReadme reads the README of the repository. It is the document every
// tool of the family copies, so the tests hold it to the code.
func readReadme(t *testing.T) string {
	t.Helper()
	readme, err := os.ReadFile(filepath.Join("..", "README.md"))
	if err != nil {
		t.Fatalf("cannot read the README: %v", err)
	}
	return string(readme)
}

// TestTheReadmeHasTheSameList holds the standard in the README to the
// list the logger has. The README is the document every tool copies its
// own help text from, so a list that drifts there drifts into all of
// them.
func TestTheReadmeHasTheSameList(t *testing.T) {
	text := readReadme(t)

	for _, list := range []string{logging.Levels, logging.Formats} {
		// The README writes the values with a bar between them, the
		// logger with a comma. Either spelling is the same list.
		withBars := strings.ReplaceAll(list, ", ", "|")
		if !strings.Contains(text, withBars) && !strings.Contains(text, list) {
			t.Errorf("the README does not have the list %q", list)
		}
	}
}

// TestTheReadmeHasTheSameGoVersion holds the version in the README to the
// one the module asks for. The README is copied into every tool of the
// family, so a floor that drifts there drifts into all of them.
func TestTheReadmeHasTheSameGoVersion(t *testing.T) {
	mod, err := os.ReadFile(filepath.Join("..", "go.mod"))
	if err != nil {
		t.Fatalf("cannot read go.mod: %v", err)
	}

	version := ""
	for _, line := range strings.Split(string(mod), "\n") {
		if strings.HasPrefix(line, "go ") {
			version = strings.TrimSpace(strings.TrimPrefix(line, "go "))
			break
		}
	}
	if version == "" {
		t.Fatal("go.mod has no go line")
	}

	if !strings.Contains(readReadme(t), "Go "+version+" or newer") {
		t.Errorf("the README does not say Go %s or newer", version)
	}
}

// TestTheReadmeHasTheSameExitCodes holds the table of exit codes in the
// README to the codes the package has. Every tool of the family copies
// the table, so a code that drifts there drifts into all of them.
func TestTheReadmeHasTheSameExitCodes(t *testing.T) {
	codes := []int{ExitOK, ExitUsage, ExitConfig, ExitAuth, ExitNotFound, ExitConflict, ExitTransient, ExitInternal}
	lines := strings.Split(readReadme(t), "\n")

	for _, code := range codes {
		found := false
		for _, line := range lines {
			fields := strings.Fields(line)
			// The first line of the table carries the label, the rest
			// are indented under it.
			if len(fields) > 0 && fields[0] == "Exit" {
				fields = fields[1:]
			}
			if len(fields) > 0 && fields[0] == fmt.Sprintf("%d", code) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("the README has no line for the exit code %d", code)
		}
	}
}

func TestExitCode(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		{name: "no error", err: nil, want: ExitOK},
		{name: "a coded error", err: Errorf(ExitAuth, "no token"), want: ExitAuth},
		{name: "a wrapped coded error", err: fmt.Errorf("wrapped: %w", Errorf(ExitNotFound, "gone")), want: ExitNotFound},
		{name: "a cancellation", err: context.Canceled, want: ExitOK},
		{name: "any other error", err: errors.New("boom"), want: ExitInternal},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ExitCode(c.err); got != c.want {
				t.Errorf("ExitCode(%v) = %d, want %d", c.err, got, c.want)
			}
		})
	}
}

func TestErrorfCarriesTheCode(t *testing.T) {
	err := Errorf(ExitConfig, "the file %s is missing", "config.yaml")
	if got := ExitCode(err); got != ExitConfig {
		t.Errorf("exit code = %d, want %d", got, ExitConfig)
	}
	if !strings.Contains(err.Error(), "config.yaml") {
		t.Errorf("error = %q, want it to carry the message", err.Error())
	}

	// The code is in the error itself, so the lifecycle finds it in the
	// chain of causes.
	var coded *Error
	if !errors.As(err, &coded) {
		t.Fatalf("error = %q, want it to carry the code", err.Error())
	}
	if got := coded.ExitCode(); got != ExitConfig {
		t.Errorf("the code of the error is %d, want %d", got, ExitConfig)
	}
}

// TestTheExitCodeOfARunnerErrorSurvivesTheWrap checks that the layers
// compose: a runner that fails with a coded error still decides the exit
// code of the process, even though lifecycle wraps the error with the
// name of the runner.
// TestTheExitCodeOfARunnerThatFailsWithACancellation holds the exit code
// of a runner that fails with a cancellation of its own: the library calls
// it a failure, so the process must not exit with the code of a clean
// stop.
func TestTheExitCodeOfARunnerThatFailsWithACancellation(t *testing.T) {
	err := lifecycle.Run(context.Background(), lifecycle.App{
		Runners: []lifecycle.Runner{{
			Name: "canceler",
			Run:  func(context.Context) error { return context.Canceled },
		}},
	})
	if err == nil {
		t.Fatal("Run = nil, want the failure of the runner")
	}
	if got := ExitCode(err); got != ExitInternal {
		t.Errorf("exit code = %d, want %d: the failure must not look like a clean stop", got, ExitInternal)
	}
}

// TestTheExitCodeOfAStopFunctionThatFailsWithACancellation holds the exit
// code of a Stop function that fails with a cancellation: the release did
// not happen, so the work in flight is lost, and the process must not exit
// with the code of a clean stop.
func TestTheExitCodeOfAStopFunctionThatFailsWithACancellation(t *testing.T) {
	err := lifecycle.Run(context.Background(), lifecycle.App{
		StopTimeout:     50 * time.Millisecond,
		ShutdownTimeout: time.Second,
		Runners: []lifecycle.Runner{{
			Name: "stuck",
			Run:  func(context.Context) error { return nil },
			Stop: func(context.Context) error { return context.Canceled },
		}},
	})
	if err == nil {
		t.Fatal("Run = nil, want the failure of the stop function")
	}
	if got := ExitCode(err); got != ExitInternal {
		t.Errorf("exit code = %d, want %d: the failure must not look like a clean stop", got, ExitInternal)
	}
}

// TestTheExitCodeOfACodedStopFunctionSurvivesACancellationOfItsOwn holds
// the promise of the table of the exit codes: a Stop function that fails
// with a coded error keeps its code, even when a Stop function next to it
// fails with a cancellation of its own.
func TestTheExitCodeOfACodedStopFunctionSurvivesACancellationOfItsOwn(t *testing.T) {
	err := lifecycle.Run(context.Background(), lifecycle.App{
		StopTimeout:     50 * time.Millisecond,
		ShutdownTimeout: time.Second,
		Runners: []lifecycle.Runner{
			{
				Name: "auth",
				Run:  func(context.Context) error { return nil },
				Stop: func(context.Context) error { return Errorf(ExitAuth, "the token was refused") },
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
	if got := ExitCode(err); got != ExitAuth {
		t.Errorf("exit code = %d, want %d: the code of the tool must survive", got, ExitAuth)
	}
}

// TestTheExitCodeOfARunnerThatFailsWithACancellationSurvives holds the
// same promise for the runner path: the code of the tool wins over the
// cancellation it holds.
func TestTheExitCodeOfARunnerThatFailsWithACancellationSurvives(t *testing.T) {
	err := lifecycle.Run(context.Background(), lifecycle.App{
		Runners: []lifecycle.Runner{{
			Name: "auth",
			Run: func(context.Context) error {
				return Errorf(ExitAuth, "the token was refused: %w", context.Canceled)
			},
		}},
	})
	if err == nil {
		t.Fatal("Run = nil, want the failure of the runner")
	}
	if got := ExitCode(err); got != ExitAuth {
		t.Errorf("exit code = %d, want %d: the code of the tool must win over the cancellation", got, ExitAuth)
	}
}

// TestParseRejectsALogLevelInTheEnvironmentThatIsNotOne holds the promise
// of the table of the exit codes: a broken environment variable is a
// broken configuration, not a broken command line.
func TestParseRejectsALogLevelInTheEnvironmentThatIsNotOne(t *testing.T) {
	t.Setenv("TESTTOOL_LOG_LEVEL", "nonsense")

	var stdout, stderr strings.Builder
	_, err := parse(t, nil, &testCLI{}, &stdout, &stderr)
	if err == nil {
		t.Fatal("Parse accepted a log level that is not one")
	}
	if got := ExitCode(err); got != ExitConfig {
		t.Errorf("exit code = %d, want %d: the configuration is broken", got, ExitConfig)
	}
	if strings.Contains(stderr.String(), "--help") {
		t.Errorf("stderr = %q, want it not to point at the help: the command line was fine", stderr.String())
	}
	if !strings.Contains(stderr.String(), "TESTTOOL_LOG_LEVEL") {
		t.Errorf("stderr = %q, want it to name the variable", stderr.String())
	}
}

func TestTheExitCodeOfARunnerErrorSurvivesTheWrap(t *testing.T) {
	err := lifecycle.Run(context.Background(), lifecycle.App{
		Runners: []lifecycle.Runner{{
			Name: "config",
			Run:  func(context.Context) error { return Errorf(ExitConfig, "the config is broken") },
		}},
	})
	if err == nil {
		t.Fatal("Run = nil, want the failure of the runner")
	}
	if got := ExitCode(err); got != ExitConfig {
		t.Errorf("exit code = %d, want %d", got, ExitConfig)
	}
}

// TestTheExitCodeOfARunnerErrorSurvivesWhenAnotherRunnerNeverStops
// checks the whole chain: a runner that fails next to one that never
// stops keeps its error, and that error decides the exit code of the
// process.
func TestTheExitCodeOfARunnerErrorSurvivesWhenAnotherRunnerNeverStops(t *testing.T) {
	release := make(chan struct{})
	defer close(release)

	err := lifecycle.Run(context.Background(), lifecycle.App{
		StopTimeout:     50 * time.Millisecond,
		ShutdownTimeout: 200 * time.Millisecond,
		Runners: []lifecycle.Runner{
			{
				Name: "config",
				Run:  func(context.Context) error { return Errorf(ExitConfig, "the config is broken") },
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
	if got := ExitCode(err); got != ExitConfig {
		t.Errorf("exit code = %d, want %d", got, ExitConfig)
	}
}
