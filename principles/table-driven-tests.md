---
kind: principle
created: 2026-11-09T17:53:51Z
answered: 2026-11-09T17:53:51Z
---

Table-driven tests are preferred for parameter validation. Use `for _, test := range []struct {` style test when testing error cases.

Use a table whenever cases differ only in their inputs and expected results.
