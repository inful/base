# Architecture

The decisions behind the shape of `base`, and why they were made. The
`README` says what the packages do; this says why they are like that.

## What this is for

Every Go project in this family used to carry its own copy of the logger,
the signal handling, the supervision of the background work, the command
line and the HTTP server. The copies drifted: five different logger
setups, ten copies of `signal.NotifyContext`, three shutdown strategies,
three HTTP stacks and five different kong parser constructions.

`base` is the one place that decides. The point is not to be clever, it is
to be the same everywhere: a log query written for one tool has to work
for all of them, and the exit code of a tool has to mean the same thing in
every tool.

## The decisions

| Decision | Choice | Why |
|---|---|---|
| Shape | A kit of small packages **plus** one `Run` helper | A one-shot CLI needs the logger and the command line; a server needs the supervision as well. Neither should have to drag in the other. |
| Packages | `logging`, `lifecycle`, `cli`, `server` | One concern each. `logging` depends on nothing outside the standard library, so a pure library project can take it without pulling kong or godotenv into its dependency graph. `server` depends on `logging` and the standard library, so it can be taken as well. |
| Logging library | The standard `log/slog` | It is already what every project uses. There is no logrus or zap anywhere in the family. |
| Router | None — an HTTP server takes an `http.Handler` | One project uses chi, two use `net/http`. A library that picks the router picks a fight with the project. |
| The HTTP server | `base/server`, a runner of the lifecycle | Three projects had three HTTP stacks: three copies of the timeouts, three copies of the graceful shutdown and three copies of the same middleware. The server takes the handler, leaves the router to the project, and is a `lifecycle.Runner`: `Run` serves the requests until the context is done, `Stop` shuts the server down. |
| An unknown log format or level | An **error**, not a silent fallback | A typo in `LOG_FORMAT` must not quietly change the shape of a running service's output. An empty value is not a wrong value: it means `text` and `info`, and neither the case of the value nor the spaces around it matter. The flag and the environment are the same option in two places, and they take the same values: a value that is not one of them is a broken configuration in the environment (exit 2) and a command line the user got wrong on the flag (exit 1). |
| The exit codes | The table `mreview` and `repo-mr-file` already agreed on | Two projects in the family had already converged on the same numbers. `base` keeps them and adds `1 = usage`. |
| The code of a failure | It wins over a cancellation | The exit code of a cancellation is the exit code of a clean stop, so a failure that holds a cancellation must not look like a clean stop. The code of the tool is kept: the tool said what kind of problem it is, and that is the code the process exits with. |
| The logging options | `cli.Globals` is embedded in the root command struct | kong fills the globals in the struct it parses. A copy in a subcommand is filled instead of the one the logger is built from, and the options are ignored without a word. `Parse` finds the copy itself, so the tool does not have to point at it, and it says so when the root has no globals at all. |
| A command that panics | The failure of the tool, exit code 7 | Go ends a process that panics with 2, and the family reads 2 as a broken configuration: an operator would go looking at the configuration of a tool that crashed in its code. The panic is written to the log with its stack. |
| The environment variables | The same flag names everywhere, `<APP>_`-prefixed variable names | The flag names are the same, so the help is the same. The variables carry the prefix, so two tools in the same environment do not fight over `LOG_LEVEL`. The library reads them and does not write them: the value it uses is put in the shape the logger reads on the globals, and the variable of the process is left as it is. |
| The `.env` files | Loaded by default, `.env.local` then `.env` | The process environment always wins, so an exported variable is never overwritten. A tool that must not read its working directory sets an empty list. The content of a file is never written out: the error of the parser holds it, and the file holds the secrets of the tool. |
| The signal handling | `lifecycle.SignalContext` and `cli` both offer it | One function that says "SIGINT and SIGTERM stop the process", so no tool can get it wrong. |
| The process context | The application owns it (`cli.App.Parent`) | A tool embedded in another program, or a tool that handles a signal itself, needs to hand the context over. The default is the standard of the family. |
| A goroutine that ignores its context | It is stopped by closing what it is blocked on | A goroutine cannot be killed. The `Stop` function of a runner closes the listener, the channel or the select that the runner is blocked on, and that is what ends it. |
| A runner that fails with a cancellation | It is a failure, unless the process is stopping | A cancellation that arrives while the process is running is the runner's own failure: it is reported and it stops the other runners. |
| The drain of a server | One deadline: the one the `Stop` function is given | The server had a deadline of its own, and it was shorter than the one the lifecycle gives: the server said that the requests in flight did not finish in time while the drain went on and the process exited with zero. The log and the exit code have to say the same thing. |

## The two-phase shutdown

`lifecycle.Run` stops a service in two phases, because a goroutine cannot
be killed and a context is advisory.

1. **Ask.** The cancellation asks the runners to stop. They get at most
   `StopTimeout` to do it on their own. The grace period starts when the
   runners are asked to stop — when the process is interrupted, when a
   runner fails, or when they all finish — and not when `Run` is called,
   or a service that runs for days would be stopped the hard way ten
   seconds after it started.
2. **Force.** Every `Stop` function is called, in the reverse of the order
   the runners are listed in. For a runner that ignored its context this
   is what unblocks it; for a runner that stopped on its own this is what
   releases what it holds. `Stop` is therefore always called, and it must
   be safe to call while `Run` is still executing.

The whole shutdown shares **one** deadline, `ShutdownTimeout`. The phases
do not add up to more than that, so a container that gives the process
thirty seconds to stop has room for it. The grace period is at most half
of the deadline: the hard stop and the last wait share the other half, so
a short deadline cannot leave the `Stop` functions with an expired
context.

A runner that the hard stop released is a clean shutdown: the hard stop is
the designed way to end a runner that ignored its context, so using it is
not a failure. The error the runner ends with is written to the log at
error level, so a failure that arrives during the hard stop does not
disappear. The hard stop releases one runner at a time, so a runner
whose `Stop` function was not called yet keeps its failure. A runner that
did not stop even after it is reported, and the process exits non-zero.
The failure of a runner is reported even when another runner never stops,
so the operator is told what went wrong and not only that the shutdown
failed.

## What is deliberately not here

- **A retry helper.** Five projects have near-identical backoff code
  (~790 lines between them). It is the biggest duplication outside the
  logger and it belongs here, but no tool has asked for it yet and the
  shape is not agreed on.
- **Metrics and NATS.** One project uses each. A wrapper around one
  implementation is not a shared library.
- **A `version` variable per project.** `cli.Version` is set at build time
  with the same `-X` path for every tool, so the release pipeline needs no
  per-tool override.
- **A `Logger` interface for library authors.** The projects that are
  libraries rather than binaries have their own, and `*slog.Logger`
  satisfies it already.

## The known limits

Every one of these is a decision, not an oversight.

- `shortcut:` the `.env` files are read from the working directory and
  they can set any variable that is not already set. A tool that must not
  read its working directory sets `App.EnvFiles` to an empty list. A
  value in a file is the value the tool gets: a dollar sign in it is a
  dollar sign and not a reference to another variable, so a secret with a
  dollar sign in it is not changed on the way in.
- The version flag prints the version of the tool, not the version of
  `base`: `cli.Version` is one variable that every binary sets for itself
  with the same `-X` path, so a release pipeline needs no per-tool
  override. A tool that computes its version at run time puts it in
  `cli.App.Version`.
- The ID of a request that comes in with the request is kept, when it is
  short and printable. A client can choose the ID that ties the log lines
  of two requests together, so the ID is a fact about what the client
  said, not only about the request.
- The address of a server is bound when the server is created, so a port
  that is taken is found out before the application starts. A server that
  is never run must be stopped, or the address stays taken.
- The timeout for the answer of a server is off. A handler that streams
  its answer would be cut off in the middle of it, and a service whose
  handlers always answer at once should set `Options.WriteTimeout`.
- The request that is in flight when the context of a server is done is
  cancelled with it. A handler that has to finish its work anyway has to
  ignore the cancellation of its own context.
- The drain of a server has no deadline of its own: the goroutine that
  drains waits for the requests in flight as long as they last. The
  caller decides when to give up, and it is the one that reports the
  failure.
- `lifecycle.Run` needs a context that can be cancelled. Nothing happens
  until it is done: a context that is never cancelled never asks the
  runners to stop.
- A `Stop` function that panics ends the shutdown: the ones after it are
  not called.
- A runner that panics takes the process down. The other runners are not
  stopped: the work in flight is lost, and there is no clean shutdown.
- A `Stop` function that ignores the context it is given holds the
  shutdown for as long as it likes. The deadline only helps the ones that
  honour it, and `http.Server.Shutdown` does.
- The goroutine that waits for the runners stays for as long as they do,
  so a runner that never stops leaves it behind. That is harmless for a
  tool that exits, and a leak for a long-lived process that restarts a
  runner.
- A runner that ignores its context waits for the grace period before it
  is stopped the hard way. The grace period is at most `StopTimeout`, and
  at most half of the deadline. A runner that watches the context and
  ends when it is done stops right away.
