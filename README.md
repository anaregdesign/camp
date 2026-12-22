# Camp

Camp is a Go library for bounded, event-driven background work. It depends only on the Go standard library. The host provides the work, owns the pool and decides when to shut down. Camp opens no network or storage connections.

## Run a task

```go
import (
    "context"
    "github.com/anaregdesign/camp/workerpool"
)

func run(ctx context.Context, flush func(context.Context) error) error {
    p, err := workerpool.New(workerpool.DefaultLimits())
    if err != nil {
        return err
    }
    err = p.Register(workerpool.Task{
        ID: "flush",
        Step: func(ctx context.Context) workerpool.Result {
            return workerpool.Result{Err: flush(ctx)}
        },
    })
    if err != nil {
        return err
    }
    return p.Run(ctx)
}
```

Register all tasks before calling `Run`. Each gets an initial turn. Event handlers can call `p.Wake("flush")` any time after registration. Repeated notifications coalesce. Each callback should finish one bounded operation and use `More` for immediate remaining work, `Next` for a timed check or `More` with `RetryAt` for a delayed retry. A non-nil `Err` stops the pool. Cancellation or `Drain` prevents new work. Wait for `Run` to return before closing clients.

## Planned shutdown

Call `p.Quiesce()` to refuse new work while admitted steps finish. The channel returned by `p.Quiescing()` closes as soon as admission stops. A stream waiting for a worker slot gives up its request. Let the host own a separate shutdown deadline. To cancel active steps, call `p.Drain()` or cancel the parent context. Check the result of `Run` and wait for every step before handing off external resources. A stuck callback can still delay shutdown.

## Scheduling and budgets

- `Path` groups tasks into round-robin levels. Empty paths are valid. Identity and paths are opaque.
- `DefaultLimits` sets 8 workers, 4 streams, 4 controls, 256 MiB of charged payloads, 1,024 wake notifications and 65,536 task registrations. Size the limits for the largest valid operation. Registration metadata and the active index have a separate bound from notifications.
- Declare a complete `Cost` before starting. A stream step can use `Cost{Streams: 1, Bytes: window}` and call `workerpool.WithWorker(ctx, process)` after receipt. The step retains its stream and byte credits while waiting for one worker. Keep processing synchronous and obey cancellation. Account for any child work in the original cost.
- When one resource is full, the scheduler protects the largest earlier blocked request in each dimension. Later tasks can use the surplus. For example, a stream waiting for a slot and 1 MiB leaves another 3 MiB usable by workers when 4 MiB are free.
- `Stats` reports reservations, registrations and the lengths of the pending set and notification queue. It cannot measure memory outside the declared budget.

## Multiplexed event sources

Set `Limits.Receivers` to the number of aggregate readers needed by the host. `DefaultLimits()` provides two. A zero value, including an omitted field in a struct literal, disables receivers. Register one task per enabled workload using `Cost{Receivers: 1, Bytes: window}`. A receiver has its own slot independent of ordinary streams and controls. Reserve the sum of all receiver windows plus enough bytes for the largest ordinary task. With ten bytes and two slots, windows of three bytes each fit alongside a four-byte worker. A five-byte worker would fail in some registration step regardless of order. Use `WithWorker` during synchronous processing, then release that worker before reading again. The receiver must stop its read on `p.Quiescing()` or cancellation, and join any owned operations before returning. Camp never interprets a destination or opens a connection.

## Verification

Run `bash scripts/verify.sh` with Go 1.26 and Elan. CI verifies dependency isolation, race tests, Lean declarations and kernel replay. The [model](formal/Scheduler.lean) covers single-task eligibility, wake coalescing, cancellation barriers and resource accounting. [TestOracle](workerpool/pool_test.go) compares 324 combinations at four observation times. `TestSurplusOracle` compares 294 pairs of blocked requests against Lean across all five resource dimensions. The receiver oracles check 125 pairs and every prefix of all six orders of 540 three-task cases. The shutdown oracle compares 27 three-event sequences, including cancellation and completion in either order. The tests also exercise rotation, saturation, stream upgrades and shutdown. Fairness depends on terminating callbacks. Real transport, recovery and end-to-end progress belong to consumers.

[Contract](docs/specification.md) · [Issue #1](https://github.com/anaregdesign/camp/issues/1)
