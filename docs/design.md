# Edge Gateway: System Design

Status: draft for review.

Companion files: [adr/](adr/) (decision records), [references.md](references.md), and [poc/](../poc/) (a proof of concept with results).

---

## Summary

The edge gateway is a store-and-forward service that also normalizes protocols. Each facility has one.
It reads data from many kinds of industrial devices and writes each record to local disk before it acknowledges the record. Then it forwards the data to the cloud when the uplink allows, and it sends the most important data first.

Three decisions shape the design:

1. The local disk is the durability boundary.
   The gateway acknowledges nothing before it commits it locally. After that point, at-least-once delivery and idempotent ingestion in the cloud give an exactly-once effect in the ingestion store of the cloud.
   The promise holds after a process crash. It holds after a power loss only on storage that obeys fsync, and section 4.1 gives the exact conditions.
   The PoC kills the gateway 30 times under load while the cloud fails at random, and it loses no acknowledged record (section 3.1, [poc/](../poc/)). That test proves the process-crash case only. Section 7.2 gives the tests for power loss.
2. The gateway puts data into classes, and every type of degradation follows the classes:
   - Alarms are never dropped, and they go first.
   - Telemetry is downsampled before the gateway deletes any of it.
   - Bulk data waits.

   Disk pressure, overload, and reconnect all follow this one order (section 1.2).
3. The design uses well-known technology and measures it.
   It uses a single Go binary, SQLite with group commit instead of a custom log format, and plain HTTPS batches to the cloud.
   A custom log is necessary only if a measurement shows that SQLite is the bottleneck. The estimated load is much smaller than the rate that the PoC measured (section 5).

The design has one limit that it does not hide. While the gateway is down, it cannot protect data from a device that it polls, because that device keeps no buffer and does not send again. The design makes that period short, but it cannot remove it (section 3.1).

---

## 1. Understanding the problem

### 1.1 What the gateway is

Each facility has machines, PLCs, meters, and sensors that use different protocols.
The gateway sits between them and the cloud, and it does four things:

1. Collect: it uses the protocol of each device. It polls the devices that do not send data, and it accepts data from the devices that push it.
2. Normalize: it changes the data of each protocol into one record format with an identity, a timestamp, a quality flag, and a data class.
3. Persist: it keeps data on local disk while the uplink is down, within a fixed disk budget.
4. Forward: it sends data to the cloud in priority order and makes sure that the cloud received it. It also brings commands and configuration back from the cloud.

The gateway is not an analytics platform and not a control platform.
Local rules, dashboards, and closed-loop control are out of scope for version 1, because they change the safety profile of the gateway (section 1.6, question 6).

### 1.2 Data classes

Not all data has the same importance, and the gateway must know which data is which. This is the most useful idea in the design.

| Class | Examples | Volume | Loss tolerance | Sync priority | Under pressure |
|---|---|---|---|---|---|
| Alarm or event | Machine fault, threshold crossed, state change | Low | None | 1 (first) | Never dropped. Has reserved disk space |
| Telemetry | Temperature, pressure, and counters at 0.1–10 Hz | High | The resolution can go down | 2 | Downsampled first, then the oldest is deleted |
| Bulk | Log files, waveform captures, images | Large, in bursts | Can be late or dropped | 3 (last) | Dropped first |
| Control (downlink) | Setpoints, configuration, commands | Low | None, but each has an expiry time | Separate channel | Not affected |

Each hard question has an answer of the same shape:

- If the disk is full, the gateway drops bulk data, downsamples telemetry, and keeps alarms.
- If the gateway is overloaded, it sheds bulk data first and then slows telemetry. It never sheds alarms.
- When the uplink comes back, the gateway sends alarms first, then recent telemetry, then the backlog.

### 1.3 Requirements

#### Functional

| ID | Requirement |
|---|---|
| F1 | Collect data from devices that use Modbus TCP/RTU (polled), OPC UA (subscriptions), and MQTT (push) |
| F2 | Normalize data into one record format with a stable identity, an event timestamp, a quality flag, and a data class |
| F3 | Write every accepted record to local storage before the gateway acknowledges it |
| F4 | Forward records to the cloud with alarms first, and keep the order of the records from each source |
| F5 | Continue to collect and store data while the cloud or the uplink is not available |
| F6 | Make duplicate delivery harmless (idempotent from end to end) |
| F7 | Degrade in a known order by data class under disk pressure or overload, and report each reduction |
| F8 | Receive configuration and commands from the cloud and apply them safely |
| F9 | Report health, backlog, delay, and loss to the cloud and to a local endpoint |
| F10 | Update itself remotely, and roll back automatically when an update fails |

#### Non-functional

| ID | Requirement | Why it is necessary |
|---|---|---|
| N1 | No loss of acknowledged data after a process crash, or after a power loss on storage that obeys fsync (section 4.1) | Nobody sees a loss, and nobody can recover the data later |
| N2 | Independent operation for at least 72 hours offline at full resolution | Long outages are the main reason for an edge gateway (assumption A6) |
| N3 | Bounded memory, CPU, and disk, with no unbounded queues | The edge hardware is fixed. When a resource runs out, the gateway must degrade, not crash |
| N4 | Recovery after a crash within 30 seconds | While the gateway is down, the data of polled devices is lost (section 3.1) |
| N5 | Alarm delivery within 5 seconds when the uplink is up | Alarms are the class that is sensitive to time |
| N6 | Telemetry delivery within 60 seconds when the uplink is up | Dashboards and analytics can wait minutes, but not hours |
| N7 | Updates are atomic and roll back automatically | A failed update on a remote site must not need a visit |
| N8 | Secure by default: mutual TLS to the cloud, and no inbound ports from the internet | Facilities are valuable targets |

### 1.4 Priorities, and why

1. No loss of accepted data (N1, F3).
   A late record is still useful, but a lost record is not. A loss is also silent unless the design includes a way to detect it.
2. Independent operation while the gateway is disconnected (N2, F5).
   This is the reason that the gateway exists. Without it, the devices could send data to the cloud directly.
3. Bounded resources and degradation in a known order (N3, F7).
   The hardware does not grow when the load grows. The gateway will run out of something at some time, so the real question is whether it degrades in an order that the business agreed to.
4. Safe remote operation (N7, F10).
   Each visit to a facility is expensive. If nobody can update or roll back a gateway remotely, the fleet becomes many boxes that nobody maintains.
5. Latency and throughput (N5, N6).
   These are important, but batching and better hardware can usually improve them. They are last on purpose. A design that improves latency and makes the first four priorities worse is the wrong trade.

### 1.5 Assumptions

Each assumption also says what changes if it is wrong.

| # | Assumption | If it is wrong |
|---|---|---|
| A1 | Each facility has one gateway. A very large facility has several, and each owns a separate set of devices | High availability for each facility becomes a requirement (section 8) |
| A2 | The hardware is an industrial PC with 4 cores, 8 GB of RAM, a 256 GB industrial SSD, and Linux | Smaller hardware (ARM, 1–2 GB, eMMC) makes the memory budget tighter, and flash endurance becomes the top risk (section 5.2) |
| A3 | Each facility has about 1,500 data sources and 20,000 tags (section 5.1) | The load grows linearly. Section 5.3 shows what fails first |
| A4 | The devices use Modbus (polled), OPC UA (subscriptions), and MQTT (push) | Each new protocol is a new adapter, and the core does not change |
| A5 | The uplink is 5–20 Mbit/s (DSL or LTE), and it can be metered | With less bandwidth, catch-up takes longer (section 3.4). A metered link needs a budget for backfill |
| A6 | Outages usually last minutes to hours, and sometimes days | Longer outages depend on degradation (section 3.3) |
| A7 | The cloud ingestion API can be idempotent on keys that the gateway supplies | Without it, at-least-once delivery causes duplicates that users see. This is a hard dependency |
| A8 | The cloud orders data by event time and accepts data that arrives late | Backfill would corrupt aggregates over time windows |
| A9 | Gateways have NTP when they are online, but many devices have bad clocks or no clocks | The timestamps of polled data come from the gateway (section 3.5) |

### 1.6 Questions for the product and engineering teams

1. Which protocols do the devices use, and in what proportions? Is there old serial (RS-485) wiring?
2. What latency do alarms and telemetry really need?
3. What is the longest outage that happened in practice? Which loss, if any, is acceptable for each data class?
4. Can the gateway downsample telemetry when the disk becomes full, and who owns that policy?
5. Is the uplink bandwidth metered? Is there a monthly data budget?
6. Do users expect local control or local dashboards? (That changes the safety profile and the scope.)
7. Do the devices supply sequence numbers or reliable clocks?
8. Is high availability for each facility necessary in version 1, when it costs a second gateway?
9. What does the cloud ingestion API look like today, and can it remove duplicates by key?
10. Who operates the gateways: our team, remotely, or the staff of each facility, on site?

---

## 2. System design

### 2.1 Architecture

![Architecture of the edge gateway: devices, protocol adapters, group committer, local outbox, sync engine, and the cloud](diagrams/architecture.svg)

The figure shows the main data path. Section 2.2 lists every component, also the ones that the figure leaves out. The HTML source of each figure is in [diagrams/](diagrams/).

The gateway opens every connection to the cloud. The facility firewall therefore needs no inbound rule.

### 2.2 Components

| Component | What it does | Main design point |
|---|---|---|
| Protocol adapters | Each adapter uses one protocol. It polls or subscribes and changes the data into records | The adapters are isolated, so a Modbus bus that stops cannot stop MQTT |
| Normalize and classify | Maps raw values to `(source, tag, event_time, value, quality, class)`, adds the identity, and drops exact duplicates in a short window | A configuration file maps the tags |
| Group committer | Collects records for up to one commit window, writes them in one transaction, and then releases the acknowledgments | One disk sync for each group instead of one for each record (section 3.2) |
| Local store | A durable outbox of compressed batches that never change, with one ordered lane for each data class | SQLite with the WAL journal and `synchronous=FULL` |
| Retention and degradation manager | Monitors disk use, applies the degradation ladder, and records each reduction | It does not touch alarms while reserved space remains (section 3.3) |
| Sync engine | Uploads batches by priority, deletes a batch only after the cloud acknowledges it, and retries with backoff | A batch number for each lane lets the cloud find gaps (section 3.4) |
| Control agent | Receives configuration and commands, makes sure that they are valid, applies them, and reports the result | Configuration is signed and has versions, so the gateway can roll it back |
| Health and metrics | Shows metrics locally and sends heartbeats with counters to the cloud | The heartbeat lets the cloud detect loss (section 7.3) |

### 2.3 Data flow

For a push device (MQTT, QoS 1), the acknowledgment waits for the commit.

![Push device: the gateway sends PUBACK only after the local commit, and deletes a batch only after the cloud acknowledges it](diagrams/write-path-push.svg)

For a polled device (Modbus), the gateway has the only copy from the moment that it reads the data.

![Polled device: the gateway reads, timestamps, and commits each sample](diagrams/write-path-poll.svg)

### 2.4 Communication with devices

| Protocol | Model | How the gateway uses it | Acknowledgment |
|---|---|---|---|
| Modbus TCP / RTU | Request and response. The gateway is the client | It polls blocks of registers on a schedule for each device | None. The gateway owns the data after it reads it |
| OPC UA | Client and server, with subscriptions | It subscribes to monitored items, and the server queues the changes | The queue on the server covers short reconnects |
| MQTT 3.1.1 / 5.0 | Publish and subscribe. The gateway hosts the broker endpoint | Devices publish to `site/{site}/device/{id}/{class}` with QoS 1 | PUBACK only after a durable commit |

Each adapter has its own goroutines and its own bounded queue. Because of this, one slow or failed protocol cannot block the others.
A new protocol is a new adapter, and the core pipeline does not change.

### 2.5 Communication with the cloud

| Channel | Protocol | Direction | Why |
|---|---|---|---|
| Data upload | HTTPS (HTTP/2) batch POST with mutual TLS | Gateway to cloud | It is simple and stateless, it works through proxies, it carries large batches, and it is idempotent by key ([ADR-005](adr/005-cloud-communication.md)) |
| Control | MQTT 5 over TLS to the cloud broker | Both directions | A persistent outbound connection delivers commands to a gateway behind NAT, with no inbound ports |
| Heartbeat and metrics | The control channel, every 60 s | Gateway to cloud | Counters for loss detection (section 7.3) |

---

## 3. Technical deep dives

These are the parts that are the most difficult to do correctly. They decide most of whether people can trust the gateway.

### 3.1 The durability boundary with different types of devices

The question is: at which point does the gateway become responsible for a record, and what can it promise honestly?

The answer is different for each type of device. Many edge designs make the mistake of giving one answer for all of them.

| Device type | Who holds the data before the gateway commits it? | What the gateway can promise |
|---|---|---|
| Push with acknowledgment (MQTT QoS 1, HTTP) | The device, until it receives the acknowledgment | No loss, if the gateway acknowledges only after the commit and the device keeps the data that has no acknowledgment |
| Subscription with a queue on the server (OPC UA) | The queue of the server, for a limited time | No loss for gateway outages that the queue on the server covers. The gateway finds longer gaps and reports them |
| Polled (Modbus) | Nobody. A register value that nobody reads is never recorded | No loss after the read. While the gateway is down, nobody takes samples. The gateway records the gap as a quality flag and does not hide it |

#### How the acknowledgment boundary works for push devices

The MQTT listener does not send PUBACK when a message arrives.
It gives the record to the group committer, and it sends PUBACK only when the committer reports that the transaction is durable.
If the gateway stops between the commit and the PUBACK, the device sends the message again, and the cloud removes the duplicate.
If the gateway stops before the commit, the device sends the message again, and nothing is lost.

#### Options for the MQTT endpoint

([ADR-004](adr/004-device-mqtt-endpoint.md))

| Option | Advantages | Disadvantages |
|---|---|---|
| A broker inside the gateway that sends PUBACK after the commit (chosen) | The durability boundary is exact, and there is one process | We must make sure that the broker library lets PUBACK wait. A spike comes before this decision becomes final |
| A separate broker (for example Mosquitto), with the gateway as a subscriber | Mature and ready to use | The broker acknowledges when a message arrives. It writes to disk only at intervals, so a crash can lose acknowledged messages. There are two processes |
| Devices push over HTTP only | The simplest option | Many devices can use only MQTT |

#### How the design makes the polled-device gap short

Recovery time is the main control.
Systemd starts the process again immediately. Startup does not wait for a full scan of the store, because SQLite recovers its own WAL. The poller starts first.
The target is that the gateway polls again within 30 seconds after a crash (N4).
A second gateway that polls the same devices would remove the gap, but it costs extra hardware and doubles the data. Section 8 lists it as a future option.

#### Evidence

The PoC kills the gateway with `SIGKILL` 30 times while simulated push devices send data and the cloud fails 15% of uploads. All 255,290 acknowledged records arrived in the cloud, and the cloud removed 14,386 duplicate records ([poc/README.md](../poc/README.md)).

### 3.2 Local storage: how to select the store

The question is: what is the simplest storage that is durable, bounded, and fast enough?

The store must do these things:

- Keep data after a crash or a power loss, once the data is committed.
- Accept many appends, and many deletes from the start of the data after each upload.
- Keep several ordered lanes with different priorities and retention.
- Let the gateway rewrite data in place to downsample it (section 3.3).
- Use little space and little operational effort.

#### Options

([ADR-003](adr/003-local-store.md))

| Option | Advantages | Disadvantages | Result |
|---|---|---|---|
| SQLite in WAL mode with `synchronous=FULL` | Decades of hardening and crash tests. Transactions. Flexible queries for lanes, retention, and downsampling. One file | Only one writer at a time. Space reuse after deletes needs care. Writes must be in batches | Chosen |
| A custom log that only appends | The highest sequential throughput, and full control | Torn writes, checksums, fsync error behavior, recovery, and compaction all become our bugs. Many weeks of tests | Only if a measurement shows that SQLite is not sufficient |
| An embedded key-value store (LSM or B-tree) | High write throughput | Compaction uses CPU and I/O at times that nobody can predict. We still write the logic for lanes and retention | No clear advantage over SQLite at this load |
| An embedded message stream (for example NATS JetStream) | Store-and-forward, consumers, and retention are included | More parts. We must make sure that its durability behavior is correct. It is more difficult to rewrite data in place | A good alternative, but heavier |

#### Why SQLite is sufficient here

The estimated load is about 21,000 points per second (section 5.1).
The cost of durable storage comes mostly from the number of disk syncs per second, not from the number of records per second. Group commit shares one sync among hundreds of records.
The PoC benchmark shows this: with one record in each commit, the store accepted about 2,700 records per second, and with 100 records in each commit, about 248,000 ([poc/README.md](../poc/README.md) has the full table).
If the gateway committed each record alone, the throughput would stop at about the disk-sync rate.
With 100 records in each commit, the cost of a commit stays almost the same, and the throughput becomes about 90 times higher.
These numbers come from a laptop, and its sync does not flush the cache of the drive. The absolute values are therefore too high.
The method is the important part, and the tests on the target hardware repeat it before the design promises any target (section 5.4).
This benchmark measures only the store. Section 5.4 gives a first measurement of the whole path.
If a real fsync made each commit 100 times slower, commits of 1,000 records would still carry several times the estimated load.

#### Storage layout

The store does not keep one row for each record.
Each group commit writes one compressed batch for each lane, and that batch never changes:

```sql
CREATE TABLE lanes   (lane INTEGER PRIMARY KEY, next_seq INTEGER NOT NULL);
CREATE TABLE batches (
  lane     INTEGER NOT NULL,   -- 0 alarm, 1 telemetry, 2 bulk
  seq      INTEGER NOT NULL,   -- per lane, assigned at commit, never reused
  created  INTEGER NOT NULL,
  records  INTEGER NOT NULL,
  flags    INTEGER NOT NULL,   -- e.g. DOWNSAMPLED
  payload  BLOB    NOT NULL,   -- encoded + compressed records
  PRIMARY KEY (lane, seq)
);
```

The trade-off is this. A batch is the unit for upload, deletion, and downsampling, so the gateway cannot query single records.
The gateway does not need such queries, because it is an outbox and not a database.
In return, the row overhead and the index size are very small, and the compression works on many similar values together.

#### The trade-off for the commit window

A longer window gives fewer syncs and better compression. But a push device must then wait longer for its acknowledgment.
The default window is 200 ms for telemetry. When a group contains an alarm, the committer flushes it immediately, as the committer of the PoC does.
Devices that use QoS 1 can have several messages in flight, so a 200 ms delay of the acknowledgment does not decrease their throughput.

### 3.3 Long offline periods and storage pressure

The question is: what happens when the uplink is down for longer than the disk can hold data at full resolution?

Sizing at full resolution (section 5.1 gives the load model):

| Quantity | Value |
|---|---:|
| Telemetry, raw and encoded (21,000 points/s × 32 B) | 0.67 MB/s ≈ 58 GB/day |
| Compressed (4:1 is an assumption, and a measurement on real data must replace it) | ≈ 0.17 MB/s ≈ 14.5 GB/day |
| Disk budget for the outbox (of 256 GB) | 160 GB |
| Capacity at full resolution | ≈ 11 days |
| Target of 72 hours (N2) | ≈ 44 GB, well inside the budget |

The compression ratio is the least certain number in this table.
Industrial values that change slowly usually compress well. But a sample of real facility data must give the actual ratio before the disk budget becomes final (section 5.4).

#### The degradation ladder

When an outage continues past the budget, the gateway degrades in an agreed order and does not fail:

![Degradation ladder: Normal, Pressure, Downsample, Evict, and Refuse, with disk thresholds](diagrams/degradation-ladder.svg)

The ladder follows these rules:

- The gateway never degrades alarms. It reserves 5% of the budget for them. At 1–10 alarms per second, that reserve holds weeks of alarms.
- Downsampling keeps the shape of the data, but not every point.
  When per-minute minimum, maximum, average, and last values replace 1 Hz samples, four values replace sixty. The volume of telemetry decreases by about 15 times, and the peaks stay visible.
- The gateway records each reduction.
  A downsampled batch keeps its batch number and gets a `DOWNSAMPLED` flag.
  For an evicted range, the gateway sends an explicit loss record that gives the lane, the sequence range, the time range, and the reason.
  The cloud can then tell "nothing happened" apart from "a policy removed data".
- Hysteresis prevents fast changes between states. For example, the gateway enters the downsample state at 80% and leaves it below 70%.

#### How a reduction runs safely

The degradation manager works on whole batches, and each step is one SQLite transaction:

- It never reads or changes the alarm lane. Its queries select only the telemetry and bulk lanes. The committer refuses telemetry before the reserved 5% is in use, so the reserve stays for alarms.
- It skips the batches that the sync engine is uploading. The sync engine holds a lease in memory on each batch in flight. The manager starts with the oldest batches, and the sync engine also sends the oldest backlog, so the manager skips the leased batches and continues with the next ones.
- Downsample: one transaction reads a batch, writes the aggregated payload in its place with the same `(lane, seq)`, sets the `DOWNSAMPLED` flag, and adds the counts to the counters of the lane. A crash before the commit leaves the original batch, and a crash after the commit leaves the downsampled batch. No state between the two exists.
- Evict: one transaction deletes a range of batches and writes a loss record into the alarm lane. The loss record gives the lane, the sequence range, the time range, the number of records, and the reason. It therefore goes to the cloud with alarm priority, and a deletion without a loss record cannot happen.
- Age: a batch older than 30 days is evicted in the same way at every disk level, because the cloud keeps the record keys for 30 days (section 3.4).

One conflict with the cloud is possible. The full batch reached the cloud, but its acknowledgment was lost, and then the gateway downsampled the batch. The gateway then uploads the downsampled version with the same batch key. The cloud keeps the first version that it received for a batch key, so it keeps the full data, which is the better result. The aggregated records have their own keys `(source, tag, window_start, aggregate)`, so they never collide with the keys of raw records.

The PoC does not implement degradation ([poc/README.md](../poc/README.md)).

#### Alternatives

([ADR-007](adr/007-degradation-policy.md))

| Policy | Advantages | Disadvantages |
|---|---|---|
| Stop accepting data when the disk is full | The stored data never changes | It loses the newest data, which is usually the most valuable after an outage. Polled data is lost completely |
| Delete the oldest data first (ring buffer) | Simple | It removes complete time ranges and keeps no trace of their shape |
| Downsample, then evict the oldest, with reserved space for alarms (chosen) | Keeps a useful picture of the whole outage, and the alarms stay complete | More logic. The business must agree that downsampled data is acceptable (question 4) |

### 3.4 Synchronization: priority, idempotency, and catch-up

#### Lanes and order

The sync engine shares the uplink between the lanes in two steps:

1. Alarms always go first. The alarm lane is small (1–10 alarms per second, at about 32 B each), so it cannot take the uplink from the other lanes in practice. A rate limit for each device protects this. When a device sends more alarms than its limit, the gateway reports the device as faulty and moves the extra alarms to the telemetry lane with a flag.
2. Telemetry and bulk data share the rest of the uplink by weight (deficit round robin). The default is 90% for telemetry and 10% for bulk data. When one lane has nothing to send, the other lane gets the whole share.

Strict priority between telemetry and bulk data would starve bulk data. After a 72-hour outage, bulk data would wait for the whole telemetry backfill, about 15 hours (see the catch-up arithmetic below). With a share of 10%, bulk data continues to move during the catch-up.
Priority applies at each upload, not only at the start of a cycle. The sync engine reads the head of the queue again before each upload, so a new alarm waits for at most the one upload in progress. After a failed upload, the next try also starts from the head of the queue, so the alarms go first again. One upload carries several batches of the same lane, up to 1 MiB. Each alarm closes its commit group at once, so the alarm lane holds many small batches, and without this grouping, one round trip for each batch can use up the uplink.
A later version can give alarms their own connection, so that an alarm never waits behind a large telemetry upload. The PoC did not need it: at 3 times the load model, the alarm p99 from the device to the cloud was 0.2 s (section 5.4).
The PoC uses strict priority, because it has only an alarm lane and a telemetry lane.

After a long outage, the telemetry lane alternates between the newest data and the oldest backlog. The newest data lets dashboards show the present quickly. A configuration value sets the split of bandwidth between the two, and the default is 50/50.
This is possible because the gateway deletes each batch alone after its acknowledgment. There is no single offset that must move forward in order.

#### Identity and idempotency

([ADR-006](adr/006-identity-and-idempotency.md))

- Each batch carries `(gateway_id, lane, batch_seq)`. The gateway assigns `batch_seq` at the commit and never uses it again, also after it deletes the batch. The PoC tests this.
- Each record carries a natural identity:
  - Push devices with sequence numbers use `(device_id, boot_id, seq)`. The device assigns it, so a message that the device sends again has the same identity.
  - Polled and subscribed data use `(gateway_id, source, tag, event_time)`. Two reads of the same register at the same instant are the same fact.
- The cloud commits batches idempotently by the batch key, and records idempotently by the record key. A batch that the gateway uploads again, or a record that a device sends again, has no second effect.
- The `device_id` is unique in the tenant, because the control plane assigns it when it provisions the device credential (section 7.6). The `boot_id` changes on each start of the device, because many devices count `seq` from 1 again after a restart. Without it, the cloud would treat the new records as duplicates of the old ones and drop them.
- The record key of a push device does not contain the gateway. If a device sends the same message to two gateways (for example during a failover), the cloud keeps it once. A polled register belongs to one gateway in the configuration, so two gateways never poll the same register.
- The cloud keeps the record keys for 30 days. A copy can come again only while its batch is still in an outbox, so the outbox has a maximum age of 30 days for a batch, and it evicts an older batch with a loss record (section 3.3). The batch keys are small, so the cloud keeps them without a limit.
- The PoC uses `(device, boot, seq)` as the record key, and a unit test makes sure that a restart of a device does not make its new records look like duplicates.

#### Loss detection

The batch numbers in each lane have no gaps, so the cloud can calculate the missing ranges.
The batches alone show only the gaps below the highest number that the cloud received. If the last batches of a lane never arrive, no later batch shows the gap. The heartbeat therefore carries the next batch number of each lane (the high-water mark), and the cloud counts as missing every number below it that it did not receive.
While a backlog exists, the missing numbers include the backlog. If a range stays empty after the backlog is uploaded, and no policy-loss record explains it, the cloud raises an alarm.
The PoC sends the high-water mark in its heartbeat, and a test of the fake cloud makes sure that it finds missing batches at the end of a lane.

#### The arithmetic of catch-up

To remove a backlog *B* while the gateway still ingests at rate *R*, the sync rate *S* must be larger than *R*:

```text
time_to_drain = B / (S - R)
```

For a 72-hour outage, B ≈ 44 GB compressed and R ≈ 0.17 MB/s. With an uplink that gives S ≈ 1.0 MB/s (8 Mbit/s):

```text
44,000 MB / (1.0 - 0.17) MB/s ≈ 53,000 s ≈ 15 hours
```

Fifteen hours of backfill is acceptable, because alarms and recent telemetry go first and arrive within minutes.
When bulk data also waits, it takes its share of 10%, and the backfill of telemetry takes about 17 hours: 44,000 MB / (0.9 - 0.17) MB/s.
On a metered link, a configuration value can limit the backfill rate. Catch-up then takes longer, but by a known amount.

#### Retry behavior, and a bug that the PoC found

Retries use exponential backoff with full jitter, so many gateways that recover at the same time do not all call the cloud at the same moment.
The first crash test of the PoC failed, because the backlog did not drain.
15% of the uploads failed, so almost every sync round had one failure.
The backoff doubled until it reached its maximum, and the catch-up rate fell far below the ingest rate.
No data was lost, but on an unreliable link the gateway would never catch up.
The fix is that the backoff increases only after consecutive failures, and it goes back to its start value after any success.
The lesson is that tests must measure the catch-up rate on an unreliable link, not on a clean one (section 7.1).

### 3.5 Order and time

#### What the gateway promises about order

- For each source, records keep their order in a lane. Each adapter submits the records of a device in order, and the committer and the batch numbers keep that order.
- Across sources and lanes, the gateway promises no order, and none is necessary. Alarms pass telemetry on purpose.
- In the cloud, data is ordered by event time, not by arrival time. Backfill arrives hours late by design, so the cloud must accept late data (assumption A8).

#### Input from devices that is out of order

A device that sends data again after it reconnects can deliver older records after newer ones.
The gateway does not put them back in order. A buffer for reordering would add latency and use memory, and it would give no advantage, because the cloud sorts by event time.
The gateway rejects a record whose identity it saw a short time ago (the short dedup window). It passes all other records through with their original event time.

#### Clocks

- For polled data, the gateway adds the time of its own clock when it reads the value.
- Push data keeps the device timestamp, and the gateway adds the time when it received the data.
- If a device timestamp differs from the gateway time by more than a configured skew (default 5 minutes), the gateway keeps the timestamp but adds a flag. It never rejects the record.
- The gateway clock uses NTP (chrony) while the gateway is online, and each batch records whether the clock was synchronized. After a long offline period, the hardware clock limits the drift. The flag tells the cloud how much it can trust the timestamps.

---

## 4. Reliability and failure handling

### 4.1 What the gateway promises

| Promise | Scope |
|---|---|
| No loss of acknowledged data | Push devices, after a process crash. After a power loss only under the conditions below |
| No loss after the read | Polled and subscribed data |
| At-least-once delivery to the cloud | All data |
| Exactly-once effect in the ingestion store of the cloud | When the cloud removes duplicates by the keys in section 3.4 (assumption A7) |
| Each reduction is visible | Downsampling and eviction are recorded and reported |
| Order for each source in a lane | The cloud orders the data by event time |

Exactly-once here means one thing: each record is in the ingestion store of the cloud one time. Delivery is at-least-once, so the gateway sends some records more than once. Systems after the ingestion store, for example a stream processor or an alert service, also receive at-least-once. Each one must use the record key to get an exactly-once effect of its own.

#### When the promise holds after a power loss

The gateway acknowledges after `COMMIT` returns. SQLite in WAL mode with `synchronous=FULL` then wrote the commit frame into the WAL file and called fsync on it. The data survives a power loss only if every layer under SQLite keeps that fsync:

1. The file system sends a cache flush to the drive on fsync. On Linux, ext4 does this by default. The outbox partition must not use `nobarrier`.
2. The drive writes its cache to stable media before it reports that the flush is complete, or it has power-loss protection (PLP) that does this with stored energy. A drive that reports a flush too early can lose acknowledged data, and no software can correct that. The hardware qualification therefore requires an industrial SSD with PLP (section 7.2).
3. A torn write at the end of the WAL is safe. Each WAL frame has a checksum, and recovery ignores the frames after the first frame that is not valid. A torn frame therefore belongs to a transaction whose commit frame never reached the disk, so `COMMIT` never returned, and the gateway sent no acknowledgment.

On macOS, fsync does not flush the cache of the drive (SQLite needs `PRAGMA fullfsync` for that). The PoC runs on macOS without it, so its commit numbers are higher than the numbers of a real durable commit, and its crash test proves only the process-crash case. The power-cut tests in section 7.2 on the target hardware prove the power-loss case.

The gateway does not promise these things:

- Data from polled devices while the gateway is down.
- Offline storage without a limit.
- Delivery of bulk data under pressure.

### 4.2 The internet is not available for a long period

Ingestion continues as usual, and the store grows.
If the outage lasts longer than the budget at full resolution (about 11 days at the estimated load), the degradation ladder starts (section 3.3).
Local metrics continue. The gateway keeps the heartbeats in a queue and sends them after it reconnects, so the cloud sees the history of the outage.
After the reconnect, the gateway sends alarms first, then recent telemetry, then backfill (section 3.4).

### 4.3 The gateway crashes or restarts

- SQLite recovers its own journal when it opens the file. Committed transactions are complete, and SQLite rolls back the transactions that were not committed.
- Systemd starts the process again immediately. The target is that the gateway polls again within 30 s (N4).
- Push devices send again all the data that has no acknowledgment, and the cloud removes the duplicates.
- For polled devices, the samples of the downtime are missing, and the gateway marks the gap with a quality flag.
- The gateway rebuilds the state in memory (the dedup window and the queues), or loses it without harm. No durable data depends on it.
- The leases on batches in flight are in memory only. After a crash, they are gone, and the batches are pending again. The sync engine uploads them again, and the cloud removes the duplicates.
- A planned stop (SIGTERM from systemd or the update agent) is graceful. The gateway stops to accept requests and lets the running requests finish, so each acknowledgment that it sends is still for durable data. Then it commits what is in the queue of the committer, stops the sync engine, and closes the store. An upload that the stop cuts off stays in the store and goes up after the restart.
- A request waits for its commit only while the device waits. If the device disconnects, the handler stops waiting and sends no acknowledgment. The commit can still happen. This is safe: the device sends the data again, and the cloud removes the duplicate.

### 4.4 Local storage runs out

The degradation ladder in section 3.3 acts before this happens.
The disk can still become full, for example when another process fills it or when a drive fails. Then the gateway does these things:

- It refuses telemetry. Push devices receive no acknowledgment, so they keep their data.
- It continues to write alarms into the reserved space.
- It raises a critical alert.

The design also has more layers of protection:

- The outbox has its own partition. Logs and the operating system cannot fill it, and it cannot fill them.
- A write error (`ENOSPC` or an I/O error) makes the commit fail, so the gateway sends no acknowledgment.

How the store uses and frees space:

- When the gateway deletes a batch, SQLite puts its pages on a free list and uses them again for new batches. The file does not become smaller. The degradation ladder therefore measures the space that the outbox really uses, `(page_count − freelist_count) × page_size` plus the WAL, not the size of the file.
- The store uses `auto_vacuum=INCREMENTAL`. When the outbox is almost empty again after an outage, the gateway runs `PRAGMA incremental_vacuum` in small steps to give free pages back to the partition.
- The WAL grows until a checkpoint copies its pages into the database file. SQLite starts a checkpoint after 1,000 pages by default, and `journal_size_limit` makes the WAL file small again after it. A checkpoint cannot pass a read transaction that is still open, so the sync engine keeps each read short: it reads the next batches and closes the transaction before it uploads.
- A checkpoint writes mostly into pages that exist, but the WAL needs space before the checkpoint. The reserve of 5% for alarms also covers this. If a checkpoint fails, SQLite keeps the WAL and tries again later. No committed data is lost, because the WAL still holds it.

### 4.5 Incoming traffic is more than the capacity

Each queue has a limit. When the queue of the committer is full, the gateway pushes back in a way that suits each protocol:

| Source | Mechanism |
|---|---|
| Polled devices | The gateway makes the polling interval longer. It controls the rate itself, so the backpressure is natural |
| MQTT 5 devices | The gateway delays PUBACKs, so the in-flight limit of the device slows it. Then it lowers Receive Maximum. Then it disconnects the device with a reason code for exceeded quota |
| MQTT 3.1.1 devices | The gateway delays PUBACKs, then stops reading from the socket (TCP backpressure), then disconnects the device |
| HTTP | `503` with `Retry-After`, as in the PoC |
| Bulk transfers | The gateway pauses them first |

The order of shedding follows the data classes: bulk data first, then the telemetry rate, and never alarms.
Overload never makes the memory grow. In the worst case, acknowledgments are slower or the gateway refuses a connection, and the metrics show both.

Backpressure travels only on the side of ingestion, and the local store separates the two sides:

- Ingestion: a device sends to an adapter queue, the adapter submits to the queue of the committer, and the committer commits to disk. When the committer is slower than the input, its bounded queue fills, and the adapters push back on the devices as the table shows.
- Sync: the sync engine never pushes back on ingestion. A slow uplink or a slow cloud makes the backlog on disk grow, not the queues in memory. The degradation ladder limits the backlog (section 3.3). In its last state, Refuse, the committer refuses telemetry, so the backpressure reaches the devices through the same path as above.

The PoC load test shows this split. At 3 times the load model, the fake cloud fell behind and the backlog grew, but the gateway still acknowledged each request within 188 ms at p99 (section 5.4).

### 4.6 The same event arrives more than one time

Duplicates are normal, not exceptions. They come from device retries, lost acknowledgments, and uploads that the gateway repeats after a crash.

- The gateway uses a short window in memory to drop exact repeats at low cost. This only improves efficiency, and the gateway loses the window when it restarts.
- The cloud gives the real protection, with idempotency by batch key and by record key (section 3.4).

### 4.7 Devices send data out of order

The gateway accepts the data as it is, with the original event times (section 3.5).
The cloud orders the data by event time and accepts late data.
When devices supply sequence numbers, the cloud can see the changes in order and the gaps.

### 4.8 The cloud is not available for a short time

For the gateway, this is the same as an uplink outage. Uploads fail, the data stays in the store, retries back off with jitter, and the sync engine continues when uploads succeed again.
The gateway puts errors into two groups:

- Network errors and 5xx errors: the gateway tries again.
- 4xx errors, for example a schema rejection: the gateway moves the batch to a quarantine table and raises an alert. One bad batch therefore cannot block a lane forever.

### 4.9 A software update fails

([ADR-008](adr/008-updates-and-rollback.md))

![Update: the agent keeps the old version and rolls back when the health check fails](diagrams/update-rollback.svg)

- The application is a container image (or binary) with a version, and the previous version stays on disk.
- Health means more than a running process. The store is writable, every adapter collects data, and the sync engine either makes progress or is correctly offline.
- The store format works with the previous version. Version N reads all the data that version N−1 wrote, and no migration makes the store unreadable for N−1. A rollback therefore never leaves data behind.
- A migration runs in one transaction with the change of the schema version (`PRAGMA user_version`). If an update stops during the migration, the store keeps the old schema, and the next start runs the migration again.
- Each batch records the codec of its payload. A version reads only the codecs that it knows. A new codec therefore comes in two releases: the first one learns to read it, and the next one starts to write it. A rollback by one version then never meets a payload that it cannot read.
- A build refuses to open a store that is more than one schema version newer than the build. It then reports that the gateway must roll forward.
- The update agent stops the old version with SIGTERM, and the stop is graceful (section 4.3).
- The PoC tests this rule. Under load, it tried three updates: a release that stops uploads and a release that crashes both rolled back, and a good release was confirmed. After each rollback, version 1 ran on the store that version 2 had migrated, and it uploaded the data that version 2 had committed. Each of the five stops with SIGTERM was graceful. No acknowledged record was lost ([poc/README.md](../poc/README.md)).
- Updates of the operating system use two partitions, A and B (for example with RAUC or Mender). If an update of the operating system fails, the gateway starts from the previous partition.
- The rollout has stages: one canary facility, then 10% of the facilities, then the rest. It stops automatically if a canary rolls back.

---

## 5. Performance and scalability

The method has four steps. Calculate the load from the problem. Estimate each resource. Find which resource fails first. Then measure.
The numbers in this section are estimates, and each one gives its source. Section 5.4 shows how measurements turn them into facts.

### 5.1 The load model

This model is for a facility of medium size (assumption A3):

| Source | Tags | Sampling | Points/s |
|---|---:|---:|---:|
| Process values (temperatures, pressures, flows) | 15,000 | 1 Hz | 15,000 |
| Slow values (energy meters, counters) | 4,500 | 0.2 Hz | 900 |
| Fast values (vibration, motor current) | 500 | 10 Hz | 5,000 |
| Total | 20,000 | | ≈ 21,000 |

In normal operation, there are about 1–10 alarms and events per second. During an incident, bursts of hundreds can occur.
Bulk data arrives as occasional files. A rate limit applies to it, and the steady-state estimate does not include it.

A normalized point is about 32 bytes when encoded:

- Tag ID: 4 B.
- Event time: 8 B.
- Value: 8 B.
- Quality and flags: 2 B.
- Framing, plus a share of the overhead of each batch: about 10 B.

### 5.2 Resource estimates

| Resource | Estimate | Basis |
|---|---|---|
| Disk writes (compressed outbox) | ≈ 0.17 MB/s, 14.5 GB/day | 21,000 × 32 B with 4:1 compression |
| Write amplification on disk (the SQLite WAL, then the checkpoint into the database) | ≈ 2×, so ≈ 30 GB/day ≈ 11 TB/year | Each page is written twice |
| Flash endurance | 11 TB/year is far below the endurance that industrial SSDs usually have. The datasheet of the chosen drive must show this | Consumer eMMC and SD cards are a risk (see A2) |
| Disk syncs | 5–50 per second (a 200 ms window, plus alarm flushes) | Far below the measured commit rates |
| Uplink in steady state | ≈ 0.17 MB/s ≈ 1.4 Mbit/s | Fits in the smallest uplink that A5 assumes |
| Memory | Bounded queues: 3 adapters × 10,000 records × about 100 B in memory ≈ 3 MB. SQLite page cache: 64 MB. Go runtime and buffers: ≈ 100 MB | The target is 512 MB RSS or less, and most of the 8 GB stays free |
| CPU | Decoding, encoding, and compressing 21,000 points/s use a small part of one core. This needs a measurement | Compression is the largest CPU cost |

### 5.3 Bottlenecks and scaling

This table shows what fails first when a facility grows:

| Growth | First bottleneck | Response |
|---|---|---|
| More Modbus devices on serial (RS-485) buses | The bus itself. At 19,200 baud, one request and response for 10 registers takes about 20–30 ms, so one bus can serve only about 30–50 polls per second | More buses (USB serial adapters), Modbus TCP converters, or longer intervals for slow values. This is not a CPU problem in the gateway |
| More tags at higher rates | First the CPU for compression, then the disk syncs | Larger commit groups and a faster compression level. Measure before any change |
| Long outages at high rates | The disk budget | The degradation ladder, a larger disk, and per-tag deadband filtering at the adapter ("send only on change") |
| Backfill after outages | The uplink bandwidth | Priority lanes, limits on backfill, and more compression |
| Very large facilities | One process and one disk | Scale out: several gateways, and each owns a separate set of devices. They need no coordination, because each has its own outbox and its own batch numbers |

The design prefers to scale out (more gateways in a facility) and not to scale up (larger gateways).
Each gateway then stays simple, a failure affects fewer devices, and no distributed coordination is necessary.

### 5.4 How measurements prove the numbers

1. Microbenchmarks on the target hardware: the commit throughput by batch size (the PoC benchmark), the compression ratio and its CPU cost on a sample of real facility data, and the distribution of fsync latency.
2. Load tests for each component: test each adapter against a simulator (a Modbus slave simulator, an OPC UA demo server, an MQTT load generator) to find its maximum.
3. A load test of the whole system: run the full gateway at 1×, 3×, and 10× the load model. Measure the latency from end to end for each class, RSS, CPU, the disk write rate, and the queue depths.
4. A soak test: run at 1× load for 7 days, and monitor memory, disk growth, and changes in latency.
5. An outage and catch-up test: keep the gateway offline for 72 hours at 1×, then measure the time to drain on a link with a bandwidth limit and injected errors.

The measurement method is the USE method (utilization, saturation, and errors) for each resource. Latency is measured as histograms (p50, p95, p99, and max), never as averages. Go `pprof` measures CPU and allocations.

The PoC runs a small version of step 3 on a laptop ([poc/scripts/run-load-test.sh](../poc/scripts/run-load-test.sh)). Devices, gateway, and a fake cloud share the machine, and JSON over HTTP takes the place of the device protocols:

| Load | Acknowledged records/s | Acknowledgment p50 / p95 / p99 | Delivery p99: alarm / telemetry | Gateway CPU, peak RSS |
|---|---:|---|---|---|
| Near the load model | 19,100 | 159 / 241 / 309 ms | 0.27 s / 0.43 s | 79% of a core, 24 MB |
| 3 × the load model | 63,285 | 76 / 139 / 188 ms | 0.20 s / 18.8 s | 245% of a core, 35 MB |

Near the load model, every target in section 5.5 held. At 3 times the load model, the gateway still acknowledged every record quickly, and alarms reached the cloud within 0.2 s. But the fake cloud inserts each record alone and could not keep up with telemetry, so telemetry reached it about 18 s late. In this test, 1% of the records are alarms. At 3 times the load model, that is about 630 alarms per second, far more than the 1–10 of the load model, so the test loads the alarm path much more than the model does.
An earlier version of the PoC uploaded one batch at a time, and at 3 times the load model its alarm p99 was 1.8 s. The cause was the many small alarm batches, each with its own round trip and two fsyncs. Uploads that carry several batches of one lane fixed it (section 3.4). The rate of ingestion and the rate of delivery are therefore separate limits, and each one needs its own measurement on the target hardware and against the real cloud.

### 5.5 Performance targets

The targets are 3 times the load model, to leave room for growth and bursts. The tests above must prove them before the design promises them.

| Target | Value | Source |
|---|---|---|
| Sustained ingestion | 60,000 points/s | 3 × 21,000 |
| Alarm latency from end to end (uplink up) | p99 < 5 s | N5 |
| Telemetry latency from end to end (uplink up) | p99 < 60 s | N6 |
| Acknowledgment latency for push devices | p99 < 500 ms | 200 ms window, plus the sync, plus a margin |
| Memory | 512 MB RSS or less | Section 5.2 |
| Recovery after a crash | Less than 30 s to the first poll | N4 |

---

## 6. Technology choices

Each choice has an ADR (architecture decision record) that gives the options and the trade-offs.

| Area | Choice | Main reason | ADR |
|---|---|---|---|
| Build or adopt | Build a thin gateway and use existing protocol libraries | Exact control of the durability boundary and the degradation. No dependency on one cloud vendor | [001](adr/001-build-vs-adopt.md) |
| Language | Go | A single static binary, good concurrency, mature networking, and low operational cost | [002](adr/002-language.md) |
| Local store | SQLite in WAL mode with group commit | Proven durability. Flexible lanes and downsampling. Fast enough, as the measurements show | [003](adr/003-local-store.md) |
| MQTT endpoint for devices | A broker inside the gateway that sends PUBACK after the commit | The acknowledgment must come after durability | [004](adr/004-device-mqtt-endpoint.md) |
| Communication with the cloud | HTTPS batches for data, and MQTT over TLS for control | Simple idempotent uploads, and a persistent control channel that only goes outbound | [005](adr/005-cloud-communication.md) |
| Identity and idempotency | Batch numbers for each lane, and natural record keys | Duplicates cause no harm, and loss is easy to detect | [006](adr/006-identity-and-idempotency.md) |
| Storage pressure | A degradation ladder by data class | A known, agreed loss, not a random one | [007](adr/007-degradation-policy.md) |
| Updates | Images with versions, rollback after a failed health check, and A/B partitions for the operating system | A failed update recovers without a visit to the site | [008](adr/008-updates-and-rollback.md) |

The team selects the protocol libraries during implementation, by maturity, license, and size.
The candidates to examine include gopcua for OPC UA, an established Go Modbus library, and a Go MQTT broker that can run inside the gateway. A spike must make sure that this broker lets PUBACK wait for the commit.

---

## 7. Testing and operations

### 7.1 Test strategy

| Level | What it tests | Examples |
|---|---|---|
| Unit | The store, the committer, degradation, identity, and retries | Batch numbers are never used again after a delete and a reopen. Group commit makes groups. A full queue refuses work. Version N−1 uses a store that version N migrated. (The PoC has all four tests.) |
| Property-based | The invariants of degradation and sync | For any order of commits, deletes, and downsamples: no batch number is used again, no alarm is removed, and each removal is recorded |
| Integration | Each adapter against a simulator | A Modbus simulator, an OPC UA demo server, and MQTT clients with QoS 1 |
| Load | Section 5.4 | 1×, 3×, and 10× the load model. The PoC runs a small version |
| Fault injection | Every scenario in section 4 | Repeated kills (PoC). Cloud errors and lost acknowledgments (PoC). Network loss and latency (Linux `tc netem`, or a proxy such as Toxiproxy). A full disk (a small loop-mounted file system). Clock jumps. Update rollback (PoC) |
| Catch-up with errors | The lesson from section 3.4 | Drain a backlog of 72 hours through a link with 15% errors and added latency |

### 7.2 Tests for power loss

A process kill does not test durability after a power loss, because the page cache of the operating system stays after the kill.
Two tests complete each other:

- Real power cuts: connect the target hardware to a power switch that a test can control. Cut the power at random times under load, at least 100 times. After each cut, compare the log of acknowledged records from the devices with the store and the cloud, as the `verify` command of the PoC does.
- Simulated lost writes: use a file system or block layer that discards writes that were not synced (for example LazyFS or Linux dm-flakey). This test finds code that depends on writes that nobody synced.

A drive that acknowledges a write before the data is on stable media fails the real power-cut test. That result is about the qualification of the hardware, not about a software bug.

### 7.3 Monitoring: is the gateway healthy, is data late, and is data lost?

The gateway is healthy when all of these conditions are true:

- The process runs.
- The store is writable.
- Each adapter collects data. For each adapter, the gateway shows the time of the last success and the error rate.
- Memory and disk are below their thresholds.
- The clock is synchronized.
- The certificate expires in more than 30 days.

These metrics show whether data is late:

| Metric | Meaning |
|---|---|
| `outbox_oldest_age_seconds{lane}` | The age of the oldest batch that the gateway did not send yet. This is the best single signal of how late the data is |
| `outbox_bytes{lane}`, `outbox_batches{lane}` | The size of the backlog |
| `sync_catchup_eta_seconds` | The estimated time to drain the backlog at the current upload rate |
| `ack_latency_seconds` (histogram) | The commit delay that push devices see |

Loss must be visible from outside the gateway, because nobody can trust a broken gateway to report its own losses. Four signals show loss:

1. Gaps in the batch numbers in the cloud, up to the high-water mark that the heartbeat carries for each lane (section 3.4). If a gap for a `(gateway, lane)` pair stays after the backlog is uploaded, and no policy-loss record explains it, data was lost.
2. A conservation check with the heartbeat. Every 60 s, the gateway sends counters for each lane since it started: `received`, `stored`, `uploaded`, `downsampled`, and `evicted`. The cloud makes sure that `received = uploaded + backlog + evicted (+ downsampled reductions)`. A difference is a defect.
3. Device silence. The gateway records the last time that it saw each data source and compares it with the expected interval. A device that is silent is a gap, even when the gateway is healthy.
4. A missing heartbeat. If no heartbeat arrives for 5 minutes, the gateway or its uplink is down. When the gateway comes back, the backlog shows how long the outage was.

### 7.4 Logging

- The logs are structured JSON with the gateway ID, the adapter, the source, the lane, and the batch range.
- The logs have their own partition, they rotate, and they have a fixed maximum size. The logs must never compete with the outbox for disk space.
- The gateway sends errors and state changes with the telemetry, at low priority. An operator can turn on debug logging remotely for a limited time.

### 7.5 Deployment and operations

- Packaging: one Go binary in a container image, or a plain binary under systemd. The configuration is a signed document with a version that comes from the control plane.
- Provisioning: each gateway has its own identity certificate. The installer enrolls the gateway, and the gateway renews the certificate automatically before it expires (section 7.6).
- Updates: the rollout has stages, and a failed health check causes a rollback (section 4.9).
- Runbooks: one for long outages, one for disk pressure, one for adapter failures, and one for alerts from the loss detector. Each alert links to its runbook.

### 7.6 Security

The identity of the gateway:

- Each gateway has a private key that never leaves it. If the hardware has a TPM, the key stays in the TPM.
- The installer enrolls the gateway. The cloud then issues a client certificate that is valid for 90 days. The gateway renews it over the control channel after 60 days, and the health check raises an alert when fewer than 30 days remain.
- The cloud is the only party that checks the certificates of gateways. It keeps a registry of gateways, and the ingestion API and the broker accept a certificate only when the registry marks its gateway as active. To revoke a gateway, an operator disables it in the registry. The change applies at the next connection of the gateway, and no revocation lists are necessary.

A gateway that stays offline for longer than its certificate is valid:

- It continues to collect and store data. Only the uplink needs the certificate.
- When it reconnects with an expired certificate, it calls a re-enrollment endpoint and proves that it has its private key. The cloud issues a new certificate when the registry still marks the gateway as active. If the gateway is disabled, an operator must approve it first. Until then, the data stays in the store, within the limits of the degradation ladder.

Devices that connect to the gateway:

- Each MQTT device has its own credential: a client certificate, or a username and a password for old devices. The control plane provisions the credentials in the configuration of the gateway.
- An access list lets each device publish only to its own topic, `site/{site}/device/{id}/#`. The gateway takes the device ID from the credential, not from the message, so a device cannot write records under the identity of another device.
- The credentials of devices rotate through configuration updates, which are signed and have versions. A removed credential stops working at the next connection.
- For OPC UA, the gateway connects with its own application certificate in the SignAndEncrypt mode, and it trusts only the server certificates in its configuration.
- Modbus has no authentication. The gateway reaches Modbus devices only on an isolated network segment for the machines, and in version 1 it uses only the function codes that read.

Commands and local access:

- Each command from the cloud is signed, has an expiry time, and must have a type that an allowlist contains. In version 1, no command writes to a device.
- The local endpoint for health and metrics listens only on the management network.
- Version 1 does not encrypt the outbox at rest (section 8). Full-disk encryption with a key in the TPM is a possible next step.

---

## 8. Risks, open questions, and future work

| Risk | Mitigation |
|---|---|
| The compression ratio on real data is much lower than 4:1 | Measure on real samples first. The degradation ladder absorbs the difference |
| The chosen MQTT broker library cannot delay PUBACK | A spike before the decision becomes final. If necessary, build a minimal MQTT endpoint on a protocol codec |
| Drives that report a sync that did not happen | A power-cut qualification test for each hardware model |
| The cloud cannot remove duplicates by key (A7) | This is a hard dependency. Discuss it with the cloud team first |
| Data from polled devices is lost while the gateway is down | A fast restart now, and a redundant gateway as a future option |

Future work:

- Pairs of redundant gateways in each facility.
- Deadband filtering and report-by-exception for each tag, at the adapters.
- Local rules and alarms that the gateway calculates itself.
- Encryption of the stored data.
- Configuration templates for the whole fleet.

---

## Appendix A. Glossary

| Term | Meaning in this document |
|---|---|
| Outbox | The local store of batches that wait for upload |
| Lane | An ordered stream of batches for one data class |
| Batch number (`batch_seq`) | A number for each lane that has no gaps and is never used again. The gateway assigns it at the commit |
| Group commit | One transaction that commits many submissions, so they share one disk sync |
| Durability boundary | The point after which the gateway is responsible for a record |
