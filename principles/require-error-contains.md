---
kind: principle
created: 2026-11-09T17:53:57Z
answered: 2026-11-09T17:53:57Z
---

Do NOT use `require.Contains(t, err.Error(), test.wantErr)` use `require.ErrorContains(t, err, test.wantErr)` instead.
