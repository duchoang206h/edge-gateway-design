# Take-home Assignment: Edge Gateway System Design

## Background

We're working on a platform that collects data from devices deployed across multiple industrial facilities.

Each facility has its own set of sensors, machines, and connected devices. These devices continuously generate data that needs to be collected, processed, and eventually delivered to our cloud platform.

The challenge is that these facilities don't always have reliable internet connectivity. Some devices use different communication protocols, hardware resources at the edge are limited, and the system needs to keep running even when parts of the infrastructure become unavailable.

We're looking to build an Edge Gateway that sits between these devices and our cloud platform.

Your task is to design this system.

## What we'd like you to do

Start by understanding the problem rather than jumping straight into implementation.

We haven't defined all the technical requirements or made any technology decisions. We expect you to make reasonable assumptions, do your own research, and explain the decisions behind your design.

There isn't a predefined architecture or a specific technology stack you need to use.

Your design should cover the following areas:

### 1. Understanding the problem

Describe how you understand the system and what you think it needs to achieve.

Identify the main functional and non-functional requirements. If something is unclear, make an assumption or explain what you would want to clarify with the product or engineering team.

We'd also like to understand which requirements you consider most important and why.

### 2. System design

Propose an architecture for the Edge Gateway.

Explain how data moves through the system, what each major component is responsible for, and how the gateway communicates with both devices and the cloud.

Include an architecture diagram and any additional diagrams that help explain your design.

You have the freedom to choose the protocols, storage solutions, communication patterns, and technologies you think are appropriate.

### 3. Technical deep dive

Choose the parts of your design that you think are the most challenging and go deeper into them.

For example, you might want to explore how to handle concurrent ingestion, local data persistence, offline buffering, message ordering, data synchronization, or resource constraints.

Don't just describe what components you would use. Explain how they work, why you chose that approach, and what alternatives you considered.

We're particularly interested in understanding the trade-offs behind your decisions.

### 4. Reliability and failure handling

An edge system needs to handle situations where things don't go as planned.

Think about what happens when:

- Internet connectivity is unavailable for an extended period.
- The gateway unexpectedly crashes or restarts.
- Local storage runs out of space.
- Incoming traffic exceeds the gateway's processing capacity.
- The same event is received multiple times.
- Devices send data out of order.
- The cloud platform is temporarily unavailable.
- A software update fails.

Explain how your design handles these situations and what guarantees it can realistically provide.

### 5. Performance and scalability

Consider how the system would perform as the number of connected devices and the amount of incoming data increase.

Explain how you would estimate resource requirements, identify potential bottlenecks, and measure system performance.

If you define performance targets, explain where those numbers come from and how you would validate them.

We care more about how you approach performance engineering than about impressive numbers without supporting evidence.

### 6. Technology choices

Document the important technology decisions in your design.

For example, why would you choose a particular programming language, storage engine, messaging protocol, or communication mechanism?

You don't need to compare every available technology. Focus on decisions that have a meaningful impact on the system.

### 7. Testing and operations

Explain how you would test and operate the system in a real environment.

Consider load testing, failure testing, recovery, monitoring, logging, deployment, and software updates.

What would you monitor to know whether the gateway is healthy? How would you know if data is being delayed or lost?

## Deliverables

Please provide:

- A system design document in Markdown or PDF.
- An architecture diagram.
- Sequence diagrams or data-flow diagrams where useful.
- Technical references you used during your research.
- Any additional notes that help explain your decisions.

You may also include a small proof of concept if you think it helps demonstrate an important part of your design. This is optional; we are not expecting a complete implementation.

## A few things to keep in mind

We don't expect you to know everything about edge computing before starting this assignment. Researching unfamiliar areas is part of the exercise.

Feel free to make assumptions, but document them clearly. If you see multiple ways to solve a problem, explain the options and why you prefer one over the others.

You don't need to over-engineer the solution. A simple design with well-understood trade-offs is often better than a complicated architecture without a clear reason.

We are interested in how you approach an unfamiliar engineering problem, how deeply you investigate the important parts, and how you make technical decisions.

**Suggested time:** 8–16 hours.

Focus on the quality of your thinking and design, not the amount of code or documentation you produce.
