---
kind: principle
created: 2026-11-09T17:54:00Z
answered: 2026-11-09T17:54:00Z
---

Use `require` for critical assertions that should halt the test on failure, use `assert` for non-critical assertions that allow the test to continue. Use `require` for: error checking (`require.NoError`), nil checks that prevent further operations, setup/teardown operations. Use `assert` for: value comparisons (`assert.Equal`), boolean checks (`assert.True`/`assert.False`), length checks (`assert.Len`), existence checks where test can continue
