# base

The shared base for the Go tools in this family: the logger, the process
lifecycle, the command-line surface, and the HTTP server.

Every project in this family used to carry its own copy of these, and the
copies drifted — five different logger setups, ten copies of the signal
handling, three shutdown strategies, three HTTP stacks, and five different
kong parser constructions. `base` is the one place that decides.

## Packages

| Package | What it does | Dependencies |
|---|---|---|
| `base/logging` | builds the `slog` logger, fixes the field names | none |
| `base/lifecycle` | signal-aware context, concurrent supervision, ordered shutdown | `golang.org/x/sync` |
| `base/cli` | the kong command line: standard flags, env vars, exit codes, `.env` | `kong`, `godotenv` |
| `base/httpserver` | an `http.Server` with timeouts, request logging and a graceful drain | none |

`logging` and `httpserver` depend on nothing outside the standard library,
so a library project can take `logging` without pulling slog into its
dependency graph.

## The standard

Every tool in the family presents the same command line and the same exit
codes. This is the reference to copy into a tool's README.

```
Flags    --log-level    debug|info|warn|warning|error  (default info)
         --log-format   text|json                      (default text)
         --version      prints "<name> <version>"
         --help         context-sensitive help

Env      $<APP>_LOG_LEVEL      same values as --log-level
         $<APP>_LOG_FORMAT     text|json
         $<APP>_CONFIG         app-specific config path (convention)

Order    flag > environment > .env.local > .env > default

Exit     0  success
         1  the command line could not be parsed
         2  the configuration is missing or invalid
         3  authentication or authorisation failed
         4  the thing asked for does not exist
         5  the thing asked for conflicts with the current state
         6  a retryable failure that stayed retryable
         7  anything else
         Ctrl+C is a clean exit: 0

Errors   <name>: <error>
         Try '<name> --help' for usage.

Version  <name> <version>    # -X github.com/inful/base/cli.Version=v1.2.3
```

## logging

```go
logger, err := logging.Setup(os.Stderr, "json", "debug")
if err != nil {
    return err
}
logger.Info("starting", slog.String("addr", addr))
```

`Setup` installs the logger as `slog.Default`; it is the only function in the
package that changes global state. `New` returns the same logger without
touching the global one.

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
log line.

## Requirements

Go 1.26 or newer.
