# ADR-005: HTTPS batches for data, and MQTT over TLS for control

Status: proposed.

## Context

The gateway uploads compressed batches. Sometimes these are hours of backlog, and the link can be slow or metered.
The gateway must also receive commands while it is behind NAT and has no inbound ports.

## Options

| Option | Advantages | Disadvantages |
|---|---|---|
| HTTPS (HTTP/2) batch upload for data, and MQTT 5 over TLS for control | Uploads are simple and stateless. Each request is idempotent. Proxies and load balancers handle them well. MQTT gives a persistent outbound channel for commands | There are two protocols to operate |
| MQTT for everything | One connection. It is common in industrial IoT platforms | Large backfill batches do not suit the message size limits and the throughput of a broker. The acknowledgment comes from the broker, not from the storage |
| gRPC streaming for everything | Efficient, typed, and works in both directions | We need our own gRPC endpoint. Corporate proxies handle it less well. Its complexity is not necessary at about 1.4 Mbit/s in steady state |

## Decision

The gateway uploads data as HTTPS batches with mutual TLS.
The cloud acknowledges a batch only after it commits the batch durably, and it commits idempotently by `(gateway_id, lane, batch_seq)`.
For commands, configuration, and heartbeats, the gateway uses MQTT 5 over TLS on a connection that it opens to the cloud.

## Consequences

- The cloud ingestion API must remove duplicates by the batch key and by the record keys (assumption A7 of the design).
- Look at this decision again if the platform already has an MQTT ingestion pipeline whose acknowledgments come from storage. One MQTT connection can then be simpler overall.
