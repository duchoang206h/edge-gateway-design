# ADR-002: Go as the implementation language

Status: proposed.

## Context

The gateway runs without supervision on modest hardware.
It handles many connections and polling loops at the same time, and operators update it remotely.
The deciding factors are simple operation, predictable use of resources, and speed of development. The speed of each record is not a deciding factor, because section 5 of the design shows that the load is modest.

## Options

| Option | Advantages | Disadvantages |
|---|---|---|
| Go | A single static binary. Goroutines suit many adapters that run at the same time. A strong standard library for networking and TLS. Built-in profiling (pprof). Fast development | The garbage collector adds small pauses. The binary is larger than a C or Rust binary |
| Rust | No garbage collector, the smallest size, and strong safety | Slower development and fewer available engineers. This load does not need its advantages |
| Java or another JVM language (for example Eclipse Kura) | Mature industrial libraries | The JVM uses much memory and starts slowly on small hardware |
| Python or Node.js | Fast prototypes and many libraries | They need a runtime on the device. They are weaker under a constant concurrent load |

## Decision

Go.

## Consequences

- The pauses of the garbage collector are much shorter than the latency targets, which are hundreds of milliseconds. Explicit queue limits, not the language, keep the memory bounded.
- The PoC uses a SQLite driver that is written in Go only. The build therefore needs no C toolchain, and cross-compiling for ARM gateways is simpler. Compare its performance with the C-based driver on the target hardware.
