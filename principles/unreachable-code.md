---
kind: principle
created: 2026-11-09T17:54:04Z
answered: 2026-11-09T17:54:04Z
---

Unreachable Code Decision: If code cannot be tested via public interface: Not important? → Remove it (dead code). Never add code to a pull request that doesn't get used. if the code doesn't get used it doesn't need to exist. Important? → Expose observability (Stats() API, metrics, debug endpoints)

Expose stats or metrics only when someone running the system would use them too. Otherwise test through the outputs the system already has.
