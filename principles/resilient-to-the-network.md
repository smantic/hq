---
kind: principle
created: 2026-11-30T17:46:50Z
answered: 2026-11-30T17:46:50Z
---

**You must assume the network will fail.** Design every process so that it can be tried again. Where the platform retries for you, build on that. Where it does not, make the operation idempotent, so its caller can safely retry.
