# References

> Before submission: these sources come from prior knowledge, and nobody opened them again during this session.
> Open each link and make sure that it still says what the design uses. Remove each link that does not.

## Protocols

- MQTT Version 5.0, OASIS Standard: https://docs.oasis-open.org/mqtt/mqtt/v5.0/mqtt-v5.0.html
  QoS 1 flow, PUBACK, Receive Maximum, reason codes (design 2.3, 3.1, 4.5).
- MQTT Version 3.1.1, OASIS Standard: https://docs.oasis-open.org/mqtt/mqtt/v3.1.1/mqtt-v3.1.1.html
- Modbus Application Protocol Specification V1.1b3, and Modbus over Serial Line V1.02: https://modbus.org/specs.php
  Request/response model, RTU framing and timing used in the serial-bus estimate (design 5.3).
- OPC Unified Architecture (IEC 62541), OPC Foundation: https://opcfoundation.org/about/opc-technologies/opc-ua/
  Subscriptions, monitored items and server-side queues (design 3.1).

## Storage and durability

- SQLite: Write-Ahead Logging: https://www.sqlite.org/wal.html
- SQLite: Atomic Commit: https://www.sqlite.org/atomiccommit.html
- SQLite: `PRAGMA synchronous`: https://www.sqlite.org/pragma.html#pragma_synchronous
- SQLite: How SQLite Is Tested: https://www.sqlite.org/testing.html
  Basis for choosing SQLite over a custom log (ADR-003).
- T. S. Pillai et al., "All File Systems Are Not Created Equal: On the Complexity of Crafting Crash-Consistent Applications", OSDI 2014: https://www.usenix.org/conference/osdi14/technical-sessions/presentation/pillai
  Why custom logs are risky.
- Dan Luu, "Files are hard": https://danluu.com/file-consistency/
- LWN, "PostgreSQL's fsync() surprise" (2018): https://lwn.net/Articles/752063/
  fsync error semantics on Linux.
- LazyFS (simulating lost unsynced writes): https://github.com/dsrhaslab/lazyfs
- Linux device-mapper dm-flakey: https://docs.kernel.org/admin-guide/device-mapper/dm-flakey.html

## Distributed systems and reliability

- Martin Kleppmann, *Designing Data-Intensive Applications*, O'Reilly, 2017
  Chapters on stream processing, exactly-once effects and idempotence.
- Marc Brooker, "Exponential Backoff And Jitter", AWS Architecture Blog, 2015: https://aws.amazon.com/blogs/architecture/exponential-backoff-and-jitter/
- Google, *Site Reliability Engineering*, chapter "Monitoring Distributed Systems": https://sre.google/sre-book/monitoring-distributed-systems/
- Brendan Gregg, "The USE Method": https://www.brendangregg.com/usemethod.html

## Edge platforms reviewed (ADR-001)

- AWS IoT Greengrass V2, stream manager: https://docs.aws.amazon.com/greengrass/v2/developerguide/manage-data-streams.html
- Azure IoT Edge, offline capabilities: https://learn.microsoft.com/en-us/azure/iot-edge/offline-capabilities
- EdgeX Foundry: https://www.edgexfoundry.org/
- Eclipse Kura: https://eclipse.dev/kura/
- NATS JetStream: https://docs.nats.io/nats-concepts/jetstream

## Updates

- RAUC: https://rauc.io/
- Mender: https://mender.io/

## Tools for testing

- Toxiproxy: https://github.com/Shopify/toxiproxy
- Linux `tc netem`: https://man7.org/linux/man-pages/man8/tc-netem.8.html
