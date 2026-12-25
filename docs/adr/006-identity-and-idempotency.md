# ADR-006: Batch numbers for each lane, and natural record keys

Status: proposed. The PoC supports the batch numbers.

## Context

At-least-once delivery causes duplicates at every step:

- Devices retry.
- Acknowledgments are lost.
- The gateway uploads again after a crash.

These duplicates must have no effect. Also, people outside the gateway must be able to detect a loss.

## Options

| Option | Advantages | Disadvantages |
|---|---|---|
| A random ID from the gateway for each record | Simple | A message that a device sends again gets a new ID, so duplicates pass. Gaps are not visible |
| Natural record keys, and batch numbers with no gaps in each lane | A message that a device sends again keeps its identity. Gaps in the batch numbers show loss | The cloud must remove duplicates on two keys |
| A hash of the content of each record | Needs no help from the devices | Two readings that are really identical become one. Gaps are not visible |

## Decision

- The record key is `(device_id, boot_id, seq)` for push devices that number their messages. For other data, the record key is `(gateway_id, source, tag, event_time)`, because two reads of the same value at the same instant are the same fact.
- The batch key is `(gateway_id, lane, batch_seq)`. The gateway assigns `batch_seq` at the commit. It has no gaps in each lane, and the gateway never uses it again, also after it deletes the batch. The PoC tests this rule across a delete and a reopen.

## Consequences

- The cloud commits idempotently on both keys. The fake cloud of the PoC does this, and in one run it removed 14,386 duplicate records.
- If a gap in the batch numbers has no in-flight batch and no policy-loss record that explains it, data was lost (section 7.3 of the design).
- Devices without sequence numbers depend on the event-time key. Two different readings of the same tag with the same timestamp therefore become one. This is acceptable for sampled values.
