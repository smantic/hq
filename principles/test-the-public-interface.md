---
kind: principle
created: 2026-11-30T17:46:52Z
answered: 2026-11-30T17:46:52Z
---

**You must prove a system only from the outside.** A test uses the system as its users do: an API through requests, a library through what it exports, a command by running it. A test never calls what is internal, and it stands outside the code it tests. To check what happens inside, read what the system exposes, such as stats or metrics.
