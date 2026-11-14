---
kind: principle
created: 2026-11-09T17:54:32Z
answered: 2026-11-09T17:54:32Z
---

Always design for processes to be resilient to network unreliability. Use temporal activities when appropriate to allow for natural retries, but when adjusting an existing process that does not already use temporal, rely on idempotency to allow for the caller to do a retry in the case of network unavailablity.
