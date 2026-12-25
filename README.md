# Edge Gateway: design submission

This is the design of a store-and-forward gateway. It sits between many kinds of industrial devices and a cloud platform, and it continues to work through long uplink outages on limited hardware.

## How to read this

| Order | File | Time |
|---|---|---|
| 1 | [docs/design.md](docs/design.md): a summary, then the seven sections that the assignment asks for | 30–40 min |
| 2 | [poc/README.md](poc/README.md): what the proof of concept proves, with results | 5 min |
| 3 | [docs/adr/](docs/adr/): eight short decision records with options and trade-offs | As needed |
| 4 | [docs/references.md](docs/references.md): sources | As needed |

```text
edge-gateway-design/
├── README.md            this file
├── docs/
│   ├── design.md        main design document
│   ├── adr/             decision records 001–008
│   ├── diagrams/        five figures (HTML source and SVG)
│   └── references.md
└── poc/                 Go proof of concept, with a crash test, an update test, and a load test
```

## Proof of concept

`poc/` is a small Go program that tries to break two claims of the design. The crash test kills the gateway 30 times under load while the cloud fails, and no acknowledged record is lost. The update test rolls back two bad releases and confirms a good one, and no acknowledged record is lost. A load test measures the throughput and the latency of the whole path. [poc/README.md](poc/README.md) has the method and the numbers.

```sh
cd poc && go test ./... && ./scripts/run-crash-test.sh && ./scripts/run-update-test.sh
```
