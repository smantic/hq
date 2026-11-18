---
kind: principle
created: 2026-11-09T17:53:49Z
answered: 2026-11-09T17:53:49Z
---

ALWAYS test the public interface. Tests should interact with the system as end-users would, never calling internal/private functions directly. HTTP APIs test via requests, libraries via exported functions, CLIs via command execution. Tests MUST always be in the test package `package XXX_test` and not `package XXX`.
