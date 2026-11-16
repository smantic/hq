---
kind: principle
created: 2026-11-15T18:35:24Z
answered: 2026-11-15T18:35:24Z
---

The Twelve-Factor App, III. Config: Store all configuration that varies between deployments in environment variables rather than in code. Never define default values in code - all config must come from environment variables. Use the Go empty value if possible. Provide a DSN string for database connection parameters instead of splitting into multiple variables.
