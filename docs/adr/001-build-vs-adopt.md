# ADR-001: Build a thin gateway, not an edge platform

Status: proposed.

## Context

Several platforms already solve parts of this problem:

- Edge runtimes from cloud vendors, such as AWS IoT Greengrass with its stream manager, and Azure IoT Edge.
- Open-source frameworks, such as EdgeX Foundry and Eclipse Kura.

The assignment does not name a cloud vendor.

## Options

| Option | Advantages | Disadvantages |
|---|---|---|
| An edge runtime from a cloud vendor | Store-and-forward, deployment, and device management are included, so there is less code | It ties the facility to one cloud. It is larger. The vendor, not we, decides the behavior for durability and degradation |
| An open-source edge framework | Many protocol connectors, and no dependency on one vendor | Its microservice architecture is heavy for one box. We still write the logic for store-and-forward and degradation |
| A thin custom gateway that uses existing protocol libraries | Exact control of the durability boundary, the priorities, and the degradation. It is small, and it is one binary | We own the code, the tests, and the operation |

## Decision

Build a thin gateway. It is one Go process that uses existing libraries for each protocol. We write the pipeline from normalization to upload.

## Consequences

- We must test the parts that make the gateway correct: the durability boundary, the outbox, the priorities, and the degradation. The PoC starts these tests.
- The gateway supports more protocols when we add adapters, not when we adopt a framework.
- Look at this decision again if the company selects one cloud as its standard. The store-and-forward function of that vendor's runtime could then replace the outbox, but only if it passes the same crash tests and loss tests.
