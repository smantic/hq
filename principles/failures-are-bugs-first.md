---
kind: principle
created: 2026-11-09T17:54:17Z
answered: 2026-11-09T17:54:17Z
---

Investigate test failures as potential bugs first. When tests fail after code changes, the default assumption should be that the implementation broke expected behavior, not that the tests are wrong. Before concluding "the tests need to be updated," thoroughly investigate whether the implementation correctly preserves the original business semantics. Tests encode business requirements: test expectations often represent the correct business behavior that should be preserved, and changing tests to match a broken implementation can mask real functional regressions.
