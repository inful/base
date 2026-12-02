# base

The shared base for the Go tools in this family: the logger, the process
lifecycle and the command-line surface.

Every project in this family used to carry its own copy of these, and the
copies drifted — five different logger setups, ten copies of the signal
handling, three shutdown strategies, and five different kong parser
constructions. `base` is the one place that decides.

Why it is shaped this way is in [ARCHITECTURE.md](ARCHITECTURE.md).

## Packages

| Package | What it does | Dependencies |
|---|---|---|
| `base/logging` | builds the `slog` logger, fixes the field names | none |
| `base/lifecycle` | signal-aware context, concurrent supervision, ordered shutdown | `golang.org/x/sync` |
| `base/cli` | the kong command line: standard flags, env vars, exit codes, `.env` | `kong`, `godotenv`, `base/lifecycle` |
| `base/server` | the HTTP server: the timeouts, the shutdown, the middleware | `base/logging` |

`logging` depends on nothing outside the standard library, so a library
project can take it without pulling kong or godotenv into its dependency
graph. `server` depends on `logging` and the standard library, so it can
be taken as well.

## The standard

Every tool in the family presents the same command line and the same exit
codes. This is the reference to copy into a tool's README.

```
Flags    --log-level    debug|info|warn|warning|error  (default info)
         --log-format   text|json                      (default text)
         --version      prints "<name> <version>"
         --help         context-sensitive help

Env      $<APP>_LOG_LEVEL      same values as --log-level, in any case
         $<APP>_LOG_FORMAT     text|json
         $<APP>_CONFIG         app-specific config path (convention)

         The flag and the environment are the same option in two
         places, and they take the same values: the case of the value
         and the spaces around it do not matter, in both of them.
         An empty value in one of the two logging ones is not a wrong
         value: it means the default, the way the logger reads it.
         A value that is not one of them is a broken configuration when
         it comes from the environment: the process exits with 2 and the
         help is not offered. On the command line it is a command line
         the user got wrong: the process exits with 1.

         The library reads the environment, it does not write it: the
         value it uses is put in the shape the logger reads on the
         globals, and the variable of the process is left as it is.

Order    flag > environment > .env.local > .env > default

         The .env files are read from the working directory, and they
         can set any variable that is not already set. A tool that must
         not read its working directory sets App.EnvFiles to an empty
         list.

         A value in a file is the value the tool gets: a dollar sign in
         it is a dollar sign and not a reference to another variable, so
         a secret with a dollar sign in it arrives as it is written.

Exit     0  success
         1  the command line could not be parsed
         2  the configuration is missing or invalid
         3  authentication or authorisation failed
         4  the thing asked for does not exist
         5  the thing asked for conflicts with the current state
         6  a retryable failure that stayed retryable
         7  anything else
         Ctrl+C is a clean exit: 0
         A tool returns one with cli.Errorf(cli.ExitAuth, "…"), and the
         process exits with that code.

Errors   <name>: <error>
         Try '<name> --help' for usage.
         The second line is for a command line the user got wrong. A
         fault in the tool itself is one line and exits 7: the help
         would not help. A tool that checks its configuration while the
         command line is parsed says what kind of problem it is, and
         keeps that code.
         A command that panics exits with 7 as well, and the panic is
         written to the log with its stack.

Version  <name> <version>    # -X github.com/inful/base/cli.Version=v1.2.3
```

## logging

```go
logger, err := logging.Setup(os.Stderr, "debug", "json")
if err != nil {
    return err
}
logger.Info("starting", slog.String("addr", addr))
```

`Setup` installs the logger as `slog.Default`; it is the only function in the
package that changes global state. It also sends the standard `log` package
through the same logger, so a `log.Printf` writes in the same shape as a
`logger.Info`. `New` returns the same logger without touching the global one.

The level comes first, the way the flags and the globals of the family put
it: `--log-level` before `--log-format`.

An unknown format or level is an **error**, not a silent fallback: a typo in
`LOG_FORMAT` must not quietly change the shape of a running service's output.
An empty value is not a wrong value — it means `text` and `info`.

The field names are fixed so that a log query written for one tool works for
all of them:

```go
logger.Info("request",
    slog.String(logging.KeyMethod, r.Method),
    slog.String(logging.KeyPath, r.URL.Path),
    slog.Int(logging.KeyStatus, code),
    slog.Duration(logging.KeyDuration, elapsed),
    logging.Error(err))
```

`logging.RedactURL` strips the credentials from a URL before it reaches a
log line: the userinfo is removed, and the query string and the fragment
are dropped, because a token is often in one of them. The path is kept, so
a token in the path is not removed. A URL that cannot be parsed is replaced
by `<unparseable url>`, because it cannot be cleaned. A URL without a host
that holds an `@` is replaced as well: there is no authority to take the
credentials from, and the `@` may hold a token.

The command line is not the only place a level comes from. A tool that
reads one from a configuration file checks it with `logging.ParseLevel` and
`logging.ParseFormat`, which refuse a value they do not know:

```go
func newLogger(cfg Config) (*slog.Logger, error) {
    level, err := logging.ParseLevel(cfg.Log.Level)
    if err != nil {
        return nil, fmt.Errorf("the log level in the configuration: %w", err)
    }
    format, err := logging.ParseFormat(cfg.Log.Format)
    if err != nil {
        return nil, fmt.Errorf("the log format in the configuration: %w", err)
    }
    // Setup, not New: the tool reads the file after the command line is
    // parsed, so the logger of the parse has to be replaced. A logger
    // that is not installed is a logger the process does not use.
    return logging.Setup(os.Stderr, string(level), string(format))
}
```

## lifecycle

This is the standalone shape, for a program that does not use `cli`. A
tool that does use `cli` gets the same context from `cli.Parse` — see
[Composing them](#composing-them) below — and must not create a second
one.

```go
ctx, stop := lifecycle.SignalContext(context.Background())
defer stop()

err := lifecycle.Run(ctx, lifecycle.App{
    Logger: logger,
    Runners: []lifecycle.Runner{
        {Name: "http", Run: srv.Run, Stop: srv.Shutdown},
        {Name: "poller", Run: poller.Run, Stop: poller.Close},
    },
})
```

The runner of a server has to end when the context is done. A runner that
waits for its `Stop` function instead waits for the grace period to run
out first — ten seconds by default — and the error it ends with is not a
failure:

```go
func (s *Server) Run(ctx context.Context) error {
    go func() {
        <-ctx.Done()
        // The context is done, so the shutdown needs a new one: it has
        // to be allowed to finish.
        _ = s.Shutdown(context.WithoutCancel(ctx))
    }()
    // A server that was closed on purpose is not a failure.
    if err := s.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
        return err
    }
    return nil
}
```

The runners start at the same time. The first one that fails cancels the
others, and the error is returned with the name of the runner that produced
it — so the app decides what to exit with. The runners that were cancelled
get to close up shop properly.

A cancellation is not a failure: when the process is stopping, the runners
that stop because of it are not reported. A runner that fails with a
cancellation of its own, while the process is still running, is a failure:
it is reported and it stops the others.

**A goroutine cannot be killed.** There is no way to force a runner to stop
by cancelling its context, so the shutdown is in two phases. The
cancellation asks the runners to stop; they get at most `StopTimeout` to do
it on their own; the ones that did not are stopped the hard way, by calling
their `Stop` function.

**The whole shutdown shares one deadline**, `ShutdownTimeout` — twenty
seconds by default. The grace period, the `Stop` functions and the last
wait all fit inside it, so the phases do not add up. A container that gives
the process thirty seconds to stop has room for it. The grace period is at
most half of the deadline, so a short deadline still leaves room for the
hard stop. A runner that the hard stop released is a clean shutdown; the
error it ends with is written to the log at error level, so a failure that
arrives during the hard stop does not disappear. A runner that did not stop
even then is reported, and the process exits non-zero.

`Stop` is what makes that work. It must close the thing the runner is
blocked on — the listener, the channel, the select — and it must be safe to
call while `Run` is still executing. `http.Server.Shutdown` is exactly that
shape. `Stop` is therefore always called, even for a runner that stopped on
its own, where it releases what the runner holds.

The runners are stopped in the reverse of the order they are listed in, so
put what has to die first at the end of the list.

## server

The server takes an `http.Handler`: the router, the middleware and the
handlers are the project's own. What the server adds is the part every
service needs and no project should write again — the timeouts, the
graceful shutdown, and the shape the lifecycle expects of a runner.

```go
mux := http.NewServeMux()
mux.HandleFunc("GET /health", health)

srv, err := server.New(logger, ":8080", server.Chain(logger)(mux), server.Options{})
if err != nil {
	return err
}

err = lifecycle.Run(cmd.Context, lifecycle.App{
	Logger:  cmd.Logger,
	Runners: []lifecycle.Runner{{Name: "http", Run: srv.Run, Stop: srv.Stop}},
})
```

The server is a runner of the lifecycle: `Run` serves the requests until
the context is done, and `Stop` shuts the server down and releases the
requests in flight.

The drain has **one** deadline, the one the `Stop` function is given. The
server has no deadline of its own, so the drain cannot fail before the
deadline of the caller, and the failure is the one the caller reports:
the log and the exit code say the same thing.

The address is bound when the server is created, so a port that is already
taken is found out before the application starts, and the caller knows the
port even when it asked for port zero.

The handler is required: a server without one would serve the mux of the
process, and the routes another package registered would be answered
here. The server runs once: the listener is closed when it stops.

The timeouts are the defaults of the server: 15 seconds for the request,
5 seconds for the headers, 120 seconds for a connection that stays idle.
For those three, a value that is not positive is the default: a negative
one would turn the timeout off, and a timeout that is off is a hole a slow
client walks into. The timeout for the answer is the other way round: it
is off by default, because a handler that streams its answer would be cut
off in the middle of it.

The middleware is a plain `func(http.Handler) http.Handler`, so a router
that takes its own middleware, chi for instance, can use it as well:

```go
router.Use(server.Chain(logger))
```

`Chain` gives the request an ID, logs it with the field names of
`logging`, and turns a panic in a handler into a 500. The middlewares are
also there on their own: `server.Logging`, `server.Recover` and
`server.RequestID`.

The server serves the handler as it is, so a tool of the family always
wraps it with `Chain`: a handler that is not wrapped has no access log, no
request ID and no panic recovery, and nothing says so.

The whole program — the command line, the logger, the server and the
lifecycle — is in the examples of the package, so it cannot drift away
from this page. The examples load no `.env` file, because a test must not
read the directory it runs in; a tool of the family usually wants them.

## Composing them

Every tool parses its command line the same way:

```go
cmd, err := cli.Parse(args, &c, cli.App{
    Name:        "mytool",
    Description: "Do the thing.",
    EnvPrefix:   "MYTOOL_",
    Stdout:      stdout,
    Stderr:      stderr,
})
if err != nil {
    return cli.ExitCode(err) // Parse printed the reason
}
defer cmd.Stop()
```

`cli.Globals` has to be embedded in the **root** command struct. `Parse`
finds that copy itself — kong fills the globals in the struct it parses, so
a copy in a subcommand is filled instead of the one the logger is built
from — and it says so when the root has no globals at all.

`Name` is the name of the tool in the help and in the error messages. A
tool that leaves it out gets the name of the binary.

`cmd.Stop` cancels the context of the command and releases the signal
handler. Until it is called the process ignores SIGINT and SIGTERM: they
cancel the context instead of killing the process. A tool that never calls
it cannot be stopped with Ctrl+C.

A one-shot tool runs the command and exits with a code from the table
above:

```go
if err := cmd.Run(&c); err != nil {
    cmd.Logger.Error("failed", logging.Error(err))
    return cli.ExitCode(err)
}
return cli.ExitOK
```

`cmd.Run` runs the command the command line selected, with the logger of
the command line. A command that panics is caught: the panic is written to
the log with its stack, and the process exits with **7** — the code of the
family for a failure. Go ends a process that panics with 2, and the
family reads 2 as a broken configuration.

The application owns the life of the process. With no `Parent`, `cli.Parse`
gives the standard of the family: a context that is cancelled when the
process receives SIGINT or SIGTERM. An application that wants to own that
lifetime — to handle a signal itself, to run inside another program, or to
stop for a reason of its own — passes its own context, and `cmd.Context` is a
child of it:

```go
ctx, stop := lifecycle.SignalContext(context.Background())
defer stop()

cmd, err := cli.Parse(args, &c, cli.App{
    Parent: ctx,
    // …
})
```

A long-running service adds `lifecycle`, and its runners get the context
that `cli.Parse` handed over:

```go
err = lifecycle.Run(cmd.Context, lifecycle.App{
    Logger: cmd.Logger,
    Runners: []lifecycle.Runner{
        {Name: "worker", Run: worker.Run, Stop: worker.Close},
        // The server of the application plugs in the same way. Its
        // runner has to end when the context is done: see the server
        // runner above.
        {Name: "http", Run: srv.Run, Stop: srv.Shutdown},
    },
})
if err != nil {
    cmd.Logger.Error("stopped", logging.Error(err))
    return cli.ExitCode(err)
}
return cli.ExitOK
```

The signal that stops the process reaches every runner through the context
that `cli.Parse` hands over, and the error of a runner that failed decides
the exit code.

A tool that has both a one-shot command and a long-running one does not
need a different shape. The context that the subcommand receives is the
same one, so the long-running command can supervise its own service:

```go
func (s *serveCmd) Run(ctx context.Context, c *CLI, logger *slog.Logger) error {
	return lifecycle.Run(ctx, lifecycle.App{
		Logger:  logger,
		Runners: []lifecycle.Runner{{Name: "worker", Run: worker.Run, Stop: worker.Close}},
	})
}
```

The programs above are in the packages as runnable examples, so they
cannot drift away from the code.

## Requirements

Go 1.26.11 or newer.

The standard library in the releases before that has two known ways to
crash an HTTP server — a header race in `net/http` and a race in the
HPACK encoder — and the tools in this family are HTTP servers. The
module asks for the same version, so the tools that build on it get it
too.

## Releasing

`base` is a library, so a release is a tag: there is no binary to build.
The tag becomes a GitHub release with a changelog and a source archive.

The commits follow [Conventional Commits][cc], so the changelog groups
them by type. The version follows the commit types since the last tag: a
`feat` is a minor bump, a `fix` is a patch bump, and a `feat!` or a
`BREAKING CHANGE:` footer is a major bump.

```bash
# Tag the version the commits ask for, then:
git tag v0.1.0
git push origin v0.1.0
```

Pushing the tag triggers `.github/workflows/release.yml`, which runs
[GoReleaser][gr] and produces a **draft** release. Read the notes, then
publish it from the GitHub UI.

To check the setup without publishing anything:

```bash
goreleaser release --snapshot --clean
```

[cc]: https://www.conventionalcommits.org/
[gr]: https://goreleaser.com/
