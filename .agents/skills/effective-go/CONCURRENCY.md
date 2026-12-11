# Go Concurrency

Reference for writing and reviewing goroutines, channels, `sync` primitives, and `context` propagation.

## Goroutine ownership and bounded lifetimes

- **Bounded lifetime**: Give every goroutine an explicit owner, a cancellation signal (`context.Context` or done channel), and a completion mechanism (`sync.WaitGroup` or `errgroup.Group`) so the owner can wait for clean exit.
- **Synchronous APIs by default**: Expose synchronous functions and methods; let callers or top-level coordinators decide when to spawn goroutines.

## Channels vs mutexes

- **Choose the right primitive**: Use channels to transfer data ownership, coordinate pipelines, or signal events; use `sync.Mutex`, `sync.RWMutex`, or `sync/atomic` to protect shared in-memory state inside a struct.
- **Channel ownership**: The producer owns closing the channel (only when signaling that no more values will arrive); consumers detect closure via `range` or `v, ok := <-ch`.
- **Intentional buffering**: Use unbuffered channels for synchronization handoffs; size buffered channels to a concrete bound (such as worker capacity or a single-slot result buffer so a canceled sender still completes cleanly).
- **Non-copyable locks**: Keep structs containing `sync.Mutex`, `sync.RWMutex`, or `sync.WaitGroup` behind pointers (`*T`) so locks are always operated on in place.

## Context and cancellation

- **First parameter**: Pass `ctx context.Context` as the first parameter of blocking, I/O, or cancellable functions rather than storing it on a struct.
- **Responsive cancellation**: Pair channel sends and receives with `<-ctx.Done()` in `select` so blocked goroutines exit promptly when canceled.
