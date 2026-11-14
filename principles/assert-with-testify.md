---
kind: principle
created: 2026-11-09T17:53:56Z
answered: 2026-11-09T17:53:56Z
---

Do NOT use `if (condition) { t.Error() }` for assertions. Use `github.com/stretchr/testify/require` and `github.com/stretchr/testify/assert`
