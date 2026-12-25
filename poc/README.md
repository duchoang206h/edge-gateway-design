# Proof of concept: store-and-forward without loss of acknowledged data

This PoC tests the most important claim of the design (docs/design.md, sections 1.4 and 3.1). The claim is that a record reaches the cloud after the gateway acknowledges it, even if the gateway crashes and the cloud fails.

It also tests the rollback rule of ADR-008 (docs/design.md section 4.9): a failed update rolls back to the previous version, and that version reads the store that the new version already migrated. A load test measures the whole path, from the device to the cloud.

The PoC is small on purpose. It has about 1,200 lines of Go and 390 lines of tests, and one dependency (a SQLite driver written only in Go). HTTP takes the place of every device protocol.

## Layout

```text
poc/
├── cmd/poc/            one command: poc gateway | cloud | devices | verify
├── internal/
│   ├── outbox/         the local store, group commit, and their tests
│   ├── gateway/        device ingestion, sync to the cloud, health check
│   └── sim/            fake cloud, simulated devices, and the verify command
└── scripts/            crash test and update test
```

| File | What it shows |
|---|---|
| `internal/outbox/store.go` | The local outbox. SQLite in WAL mode with `synchronous=FULL`. Compressed batches that never change, with the key `(lane, seq)`. The PoC never uses a `seq` again. The schema has a version, and migrations only go forward. A build reads a store one schema version newer than its own, and it refuses a store two versions newer |
| `internal/outbox/committer.go` | Group commit. Submissions that arrive at the same time share one transaction. The bounded queue refuses work instead of growing. An alarm flushes the group immediately |
| `internal/outbox/upgrade_test.go` | Version 1 reads, writes, and drains a store that version 2 migrated. A store two versions newer is refused. A migration runs only once and keeps the batch numbers |
| `internal/outbox/lifecycle_test.go` | The boot ID is part of the record key. `Close` commits the queued work and refuses new work. `Submit` returns when its context ends. The high-water mark of each lane. Several batches deleted in one transaction |
| `internal/gateway/gateway.go` | The gateway acknowledges only after the commit. The sync loop uploads alarms first, deletes a batch only after the cloud acknowledges it, and backs off with jitter. `-version` selects the schema that the build writes. `-fault` injects a bad release. `GET /health` fails when data waits and no upload succeeded for 3 s |
| `internal/sim/cloud.go` | A fake cloud. It is idempotent by record key, finds missing batch numbers, also at the end of a lane with the high-water mark from the heartbeat, and injects rejected uploads and lost acknowledgments |
| `internal/sim/cloud_test.go` | The fake cloud finds missing batches at the end of a lane |
| `internal/sim/devices.go` | Simulated push devices that retry until they get an acknowledgment (at-least-once). They log every acknowledged key |
| `internal/sim/verify.go` | Makes sure that every acknowledged key is in the cloud and that no batch number is missing |
| `internal/sim/latency.go` | Percentiles (p50, p95, p99, max). The devices measure the acknowledgment latency, and the fake cloud measures the delivery latency of each lane |
| `scripts/run-crash-test.sh` | Kills the gateway with `SIGKILL` many times and takes the cloud offline while the devices continue to send |
| `scripts/run-update-test.sh` | Plays the update agent. Three updates from version 1 to version 2 under load: two bad releases that must roll back, and one good release that must be confirmed |
| `scripts/run-load-test.sh` | Runs the whole path at three load levels and reports the throughput, the latencies, and the CPU and memory of the gateway |

## How to run

Run these commands from the `poc/` folder. The scripts build the binary into `bin/` and write their logs and databases into `run/`.

```sh
go test ./...                                                # unit tests
go test -run x -bench . -benchtime 3s ./internal/outbox      # durable commit throughput by batch size
./scripts/run-crash-test.sh                                  # 15 kills, 60 s of traffic
KILLS=30 DURATION=90s ./scripts/run-crash-test.sh            # longer run
./scripts/run-update-test.sh                                 # 3 updates, 2 rollbacks, 45 s of traffic
./scripts/run-load-test.sh                                   # end-to-end load at 3 levels, 20 s each
```

## Results (developer laptop, 2026-12-25)

The machine was a MacBook and macOS. These numbers show only the method and the relative effects. On macOS, `fsync` does not force the cache of the drive to flush, so the absolute commit rates are too high. Measure them again on the target Linux hardware (docs/design.md section 5.4).

### Commit throughput (`go test -bench`)

| Records per commit | Commits/s | Records/s |
|---:|---:|---:|
| 1 | 2,682 | 2,682 |
| 100 | 2,481 | 248,066 |
| 1,000 | 875 | 874,648 |
| 5,000 | 215 | 1,075,576 |

The cost comes from each commit, not from each record. If the gateway commits one record at a time, the throughput stops at the disk-sync rate. With 100 records in each commit, a commit costs almost the same, and the throughput becomes about 90 times higher. This is why the design uses group commit and not a custom log format.

### Crash test (`scripts/run-crash-test.sh`)

The test used 20 devices and 10 records in each request. 15% of the uploads failed: the cloud rejected 10%, and for 5% it processed the upload but lost the acknowledgment. The cloud was also fully offline one time for 10 seconds.

| Run | Gateway kills | Acknowledged | In cloud | Missing | Duplicates removed | Missing batch numbers |
|---|---:|---:|---:|---:|---:|---:|
| 15 kills, 60 s | 15 | 169,560 | 169,560 | 0 | 9,604 records, 252 batches | 0 |
| 30 kills, 90 s | 30 | 255,290 | 255,290 | 0 | 14,386 records, 380 batches | 0 |
| 30 kills, 90 s, after the changes of 2026-12-26 | 30 | 261,080 | 261,080 | 0 | 19,136 records, 524 batches | 0 |

The changes of 2026-12-26 are uploads that carry several batches of one lane, a boot ID in the record key, a heartbeat with the high-water mark of each lane, and a graceful stop on `SIGTERM`. The last run makes sure that they did not break the main claim.

The duplicates are expected. A device retries when the gateway stops after the commit but before the answer. The gateway uploads again when an acknowledgment is lost. The cloud removes both kinds of duplicate. This is the model of at-least-once delivery with idempotency in docs/design.md section 4.6.

### Update test (`scripts/run-update-test.sh`, 2026-12-26)

Devices sent data for 45 seconds, and the cloud failed 15% of uploads as in the crash test. The script started version 1 and then tried three updates to version 2. Each time, it stopped the running version and started the new one on the same store. It watched `GET /health` for 6 seconds, which stands for the 10 minutes of the design.

| Attempt | Fault in version 2 | What the agent saw | Result |
|---|---|---|---|
| 1 | Accepts and commits data, but never uploads (`stall`) | Health failed after 3 s, with a backlog and no upload | Rolled back to version 1 |
| 2 | Crashes 2 s after the start (`crash`) | The process exited | Rolled back to version 1 |
| 3 | None | Healthy for the whole window | Confirmed |

Version 2 migrated the store to schema 2 in the first attempt. After each rollback, version 1 ran on that schema-2 store and uploaded the batches that version 2 had committed but not uploaded.

| Acknowledged | In cloud | Missing | Duplicates removed | Missing batch numbers |
|---:|---:|---:|---:|---:|
| 129,320 | 129,320 | 0 | 7,782 records, 231 batches | 0 |

A second run passed with the same result: 132,190 acknowledged and 0 missing.

The agent stops the running version with `SIGTERM`. Since 2026-12-26, the gateway stops gracefully (docs/design.md section 4.3), and the test fails if a stop is not clean. Each run has five such stops, and all of them were clean. The crash of attempt 2 is still a real crash.

### End-to-end load test (`scripts/run-load-test.sh`, 2026-12-26)

The commit benchmark above measures only the store. This test measures the whole path: devices send JSON over HTTP, the gateway commits groups and acknowledges, the sync loop uploads, and the fake cloud commits each record. The commit window is 200 ms, as in the design. The link is clean. Each level ran for 20 seconds. The devices wait for each acknowledgment, so the table gives the rate that they reached.

| Level | Acknowledged records/s | Acknowledgment latency p50 / p95 / p99 | Delivery to the cloud p99: alarm / telemetry | Gateway CPU | Gateway peak RSS |
|---|---:|---|---|---:|---:|
| Low (16 devices) | 5,069 | 185 / 206 / 208 ms | 56 ms / 272 ms | 29% of a core | 20 MB |
| Near the load model (70 devices) | 19,100 | 159 / 241 / 309 ms | 268 ms / 430 ms | 79% of a core | 24 MB |
| 3 × the load model (165 devices) | 63,285 | 76 / 139 / 188 ms | 202 ms / 18.8 s | 245% of a core | 35 MB |

At every level, no acknowledged record was lost.

What the numbers show:

- Near the load model, every target of docs/design.md section 5.5 holds on this laptop. The acknowledgment p99 is 309 ms (target: 500 ms). Alarms reach the cloud in 0.27 s (target: 5 s), and telemetry in 0.43 s (target: 60 s). The memory stays far below the target of 512 MB.
- At 3 times the load model, the gateway still accepts and acknowledges every record, with an acknowledgment p99 of 188 ms. The latency is lower than at the model load because groups fill up to 5,000 records and flush before the window ends.
- At 3 times the load model, the delivery of telemetry falls behind. The fake cloud uses one SQLite connection and inserts each record alone, so it is the bottleneck: four uploads in flight instead of one gave the same rate in a separate run. The backlog therefore grows, and telemetry arrives about 18 s late. Alarms still go first and arrive within 0.2 s.
- 1% of the records are alarms, so at 3 times the load model the test sends about 630 alarms per second. The load model has 1–10. The test therefore loads the alarm path much more than the model does.
- The first version of this test uploaded one batch in each request. At 3 times the load model, its alarm p99 was 1.8 s. Each alarm closes its commit group, so the alarm lane held about 13,500 batches of one record each, and each one needed its own round trip and two fsyncs. A version that read the queue again before each upload made it worse (alarm p99 9.9 s), because it gave even more uploads to alarms. Uploads that carry up to 64 batches (1 MiB) of one lane fixed it.
- The ingestion rate and the delivery rate are two different numbers, and both need a measurement. The design needs a sync rate higher than the ingestion rate (docs/design.md section 3.4), so the cloud side must take several times the load of each gateway. This test cannot show the rate of the real cloud.

### What the first run showed

The first run of the crash test failed. When the drain timeout expired, the cloud had only 3,380 of the 174,170 acknowledged records.

- No data was lost. All the other records were still in the store of the gateway. When the sync started again against that store, it delivered every record, and no batch number was missing.
- The bug was in the retry logic. 15% of the uploads failed, so almost every sync round had at least one failure. The backoff doubled after each failed round, up to 2 s, and the catch-up rate fell far below the ingest rate.
- The fix: the backoff increases only after consecutive failures, and it goes back to its start value after any successful upload.

The lesson for the design is in docs/design.md section 3.4. Tests must measure the catch-up rate with injected errors, not on a clean link. A sync path that looks correct when nothing fails can stay behind forever on an unreliable link.

## What this PoC does not show

- Power loss. `SIGKILL` does not clear the page cache of the operating system, so tests for power cuts need real hardware (docs/design.md section 7.2). Also, on macOS fsync does not flush the cache of the drive, and the PoC does not set `PRAGMA fullfsync`. The commit numbers are therefore higher than the numbers of a commit that survives a power loss.
- Real device protocols (Modbus, OPC UA, MQTT). HTTP takes the place of a push protocol with acknowledgments.
- Storage pressure and degradation (docs/design.md section 3.3), and the weighted share between telemetry and bulk data (docs/design.md section 3.4). The PoC has only an alarm lane and a telemetry lane.
- Performance on the target hardware. The load test runs devices, gateway, and fake cloud on one laptop, and they compete for CPU. JSON over HTTP takes the place of the device protocols, so the CPU cost of real protocol decoding is not in these numbers.
- A real update. One binary stands for both releases, and a flag selects the schema version. The PoC does not test signatures, the download, container images, or A/B partitions of the operating system.
- Health checks during a cloud outage. The health check also fails when the cloud is offline for more than 3 s. A real update agent must not blame a new version for a cloud outage. It must compare with the time before the update, or wait until the cloud is reachable.
