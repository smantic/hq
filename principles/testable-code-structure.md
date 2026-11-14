---
kind: principle
created: 2026-11-09T17:54:03Z
answered: 2026-11-09T17:54:03Z
---

Testable Code Structure: Design code to be testable from the start. CLIs: `main()` should be thin wrapper calling `Run(ctx, args, opts)`. Servers: Expose `Start()` and `Shutdown()` methods for test lifecycle. Libraries: Export the functions users need
