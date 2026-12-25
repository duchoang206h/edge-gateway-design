# ADR-003: SQLite with group commit as the local store

Status: proposed. The PoC measurements support it.

## Context

The outbox must do these things:

- Keep data after a crash or a power loss, once the data is committed.
- Accept many appends, and many deletes from the start of the data.
- Keep several lanes with different priorities.
- Let the gateway downsample data in place.

The estimated load is about 21,000 points per second (section 5.1 of the design).

## Options

| Option | Advantages | Disadvantages |
|---|---|---|
| SQLite in WAL mode with `synchronous=FULL` | Very well-tested durability. Transactions. Flexible queries for lanes and retention. One file | Only one writer. Writes must be in batches to share the cost of each sync. Space reuse after deletes needs attention |
| A custom log that only appends | The highest sequential throughput, and full control | Checksums, torn writes, fsync error behavior, recovery, and compaction are all our bugs. A long period of hardening |
| An embedded key-value store | High write throughput | Compaction in the background competes for CPU and I/O. We still write the logic for lanes and retention |
| An embedded message stream (for example NATS JetStream) | Store-and-forward, retention, and consumers are included | One more component. We must make sure that its durability configuration is correct. It is difficult to rewrite data in place |

## Decision

SQLite in WAL mode with `synchronous=FULL`. Each group commit stores one compressed batch for each lane, and the batch never changes.

## Evidence

The PoC benchmark ran on a laptop. Its sync rates are too high, but the method is the important part:

- 1 record in each commit: 2,682 records/s.
- 100 records in each commit: 248,066 records/s.
- 1,000 records in each commit: 874,648 records/s.

The cost comes from each commit, so group commit removes the bottleneck. In the PoC crash test with 30 kills, no acknowledged record was lost.

## Consequences

- One writer goroutine does all writes. Readers, such as the sync engine, use the same connection pool for short times.
- The unit for upload, deletion, and downsampling is a batch, not a record.
- Look at a custom log again only if measurements on the target hardware show that SQLite cannot carry 3 times the load model.
