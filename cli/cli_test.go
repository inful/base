package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/inful/base/lifecycle"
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
		Globals:     &c.Globals,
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

	if err := cmd.Context.Run(cli, cmd.Logger); err != nil {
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

	if cmd.Ctx == nil {
		t.Fatal("the command carries no context")
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
		t.Fatalf("could not send SIGINT: %v", err)
	}
	select {
	case <-cmd.Ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("the context was not cancelled by SIGINT")
	}
}

func TestParseLoadsTheEnvFiles(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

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
		Name:    "testtool",
		Globals: &c.Globals,
		Stdout:  &stdout,
		Stderr:  &stderr,
	})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	defer cmd.Stop()

	done := make(chan error, 1)
	go func() { done <- cmd.Context.Run(&c, cmd.Logger) }()

	select {
	case <-c.Serve.started:
	case <-time.After(2 * time.Second):
		t.Fatal("the serve command did not start")
	}

	// The process is asked to stop, the way an operator does it.
	if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
		t.Fatalf("could not send SIGINT: %v", err)
	}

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
		Name:    "testtool",
		Globals: &c.Globals,
		Parent:  parent,
		Stdout:  &stdout,
		Stderr:  &stderr,
	})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	defer cmd.Stop()

	done := make(chan error, 1)
	go func() { done <- cmd.Context.Run(&c, cmd.Logger) }()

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
		Name:    "testtool",
		Globals: &c.Globals,
		Parent:  parent,
		Stdout:  &stdout,
		Stderr:  &stderr,
	})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	cmd.Stop()
	if err := parent.Err(); err != nil {
		t.Errorf("the context of the application was cancelled: %v", err)
	}
	if cmd.Ctx.Err() == nil {
		t.Error("the context of the command is still alive")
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
}

// TestTheExitCodeOfARunnerErrorSurvivesTheWrap checks that the layers
// compose: a runner that fails with a coded error still decides the exit
// code of the process, even though lifecycle wraps the error with the
// name of the runner.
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
