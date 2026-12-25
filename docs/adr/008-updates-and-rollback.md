# ADR-008: Images with versions, and rollback after a failed health check

Status: proposed.

## Context

The gateways are remote, and a visit to a facility is expensive.
If an update fails, the gateway must recover without a visit. An update must never leave data in a format that the previous version cannot read.

## Options

| Option | Advantages | Disadvantages |
|---|---|---|
| An upgrade of the package in place | Simple | No atomic rollback, and an upgrade can stop halfway |
| An application image with a version (a container or a binary), with the previous version kept, and A/B partitions for the operating system | An atomic switch and an immediate rollback. The operating system and the application update separately | It needs an update agent and disk space for two versions |
| A full A/B image for everything | One mechanism | Each change to the application sends a whole image of the operating system. This is slow on limited links |

## Decision

- Application: an image with a version. The previous version stays on disk.
- Operating system: A/B partitions, with a tool such as RAUC or Mender.
- Health gate: the update agent requires 10 minutes of real health. If any of these conditions is false, the agent rolls back and reports the reason:
  - The store is writable.
  - Each adapter collects data.
  - The sync engine makes progress or is correctly offline.
- Compatibility of the store: version N reads all the data that N−1 wrote. Migrations only go forward, and they never make the store unreadable for N−1.
- Rollout: in stages. First one canary facility, then 10% of the facilities, then all of them. The rollout stops automatically if a canary rolls back.

## Consequences

- Each release must pass a rollback test in CI: N−1 must read a store that N wrote.
- The PoC has this test (`poc/internal/outbox/upgrade_test.go`) and an update test under load (`poc/scripts/run-update-test.sh`): 2 rollbacks, 1 confirmed update, and no acknowledged record lost.
- Signed manifests prevent the installation of changed images.
