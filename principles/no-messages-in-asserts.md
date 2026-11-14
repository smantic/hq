---
kind: principle
created: 2026-11-09T17:53:58Z
answered: 2026-11-09T17:53:58Z
---

Avoid placing explanations in require or assert statements. Do not include descriptive messages as the final parameter. Instead use: `require.NotNil(t, page1)`, `require.NoError(t, err)`, `require.NotEmpty(t, endCursor)`
