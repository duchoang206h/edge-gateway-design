# ADR-004: An MQTT endpoint inside the gateway that acknowledges only after the commit

Status: proposed. It needs a spike.

## Context

MQTT devices publish with QoS 1, and they discard a message when they receive PUBACK.
If the gateway sends PUBACK before it commits the message, a crash between the two loses data that the device thinks is safe.

## Options

| Option | Advantages | Disadvantages |
|---|---|---|
| A broker inside the gateway process that sends PUBACK from the commit callback | The durability boundary is exact. There is one process. Delayed PUBACKs give backpressure | We must make sure that the chosen library can delay PUBACK. We operate a broker |
| A separate broker (for example Mosquitto) on the gateway, with the gateway as a subscriber | Mature and familiar | The broker acknowledges when a message arrives. It writes to disk only at intervals, so a crash can lose acknowledged messages. There are two processes to operate |
| No MQTT. Devices use HTTP | The simplest option | Not possible for devices that can use only MQTT |

## Decision

A broker inside the gateway, which sends PUBACK after the commit.

## Spike before the decision becomes final

Prove these three things with the candidate Go broker library:

1. The gateway can hold PUBACK until an external callback.
2. More than 2,000 device connections fit in the memory budget.
3. A delayed PUBACK slows a device as expected.

If no library can do item 1, build a minimal endpoint on an MQTT packet codec. The gateway needs only CONNECT, PUBLISH with QoS 0 and 1, SUBSCRIBE for commands, and keep-alive.

## Consequences

- For push devices, the acknowledgment latency includes the commit window (default 200 ms). Because QoS 1 allows several messages in flight, this does not slow the devices.
