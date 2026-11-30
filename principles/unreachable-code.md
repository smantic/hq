---
kind: principle
created: 2026-11-30T17:46:48Z
answered: 2026-11-30T17:46:48Z
---

**You must keep nothing that cannot be reached from outside.** What cannot be tested through the public interface is removed or exposed. If it does not matter, remove it: what is not used need not exist, and you never add what is not used. If it matters, make it observable, but only in a way someone running the system would use too. Otherwise prove it through the outputs the system already has.
