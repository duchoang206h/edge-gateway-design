# ADR-007: A degradation ladder by data class under storage pressure

Status: proposed. The product team must agree to the policy.

## Context

An outage can continue past the disk budget, and the gateway must then reduce some data. The question is which data, and whether anyone can see the reduction.

## Options

| Option | Advantages | Disadvantages |
|---|---|---|
| Refuse new data when the disk is full | The stored data never changes | It loses the newest data. Polled data is lost completely. It can refuse alarms |
| A ring buffer that deletes the oldest data | Simple | It removes complete time ranges and keeps no trace of their shape |
| A ladder: drop bulk data, then downsample the oldest telemetry, then evict the oldest downsampled data, then refuse telemetry. Alarms have reserved space | It keeps a useful picture of the whole outage. While reserved space remains, no alarm is lost. Each step is visible | More logic. The product team must agree that downsampled data is acceptable |

## Decision

Use the ladder. Its thresholds are 70%, 80%, 90%, and 97% of the outbox budget, with hysteresis.
Downsampling replaces 1 Hz samples with the minimum, maximum, average, and last value of each minute.
5% of the budget is reserved for alarms.

## Consequences

- Each downsampled batch has a flag. Each eviction makes a loss record with the lane, the sequence range, the time range, and the reason. The gateway uploads the loss record like data.
- The thresholds and the downsampling interval are configuration values, and the product team owns them (question 4 of the design).
