# Release 1 security and privacy review

Self-review by the implementing agent, 2026-12-24. It is not an independent
audit and does not replace the architect's review.

## Checked

| Area | Control |
|---|---|
| Accounts | Argon2id; at most two verifications at once; failed logins throttled per address and name; sessions hashed at rest; reset revokes sessions |
| Browser | HttpOnly SameSite=Strict cookie, CSRF token plus origin check on writes, strict CSP, no framing |
| Authorisation | Deny by default per camera; administrator-only routes for policy, restrictions, erasure, cloud and reprocessing |
| Workers | Revocable per-worker token; access only to the leased job's inputs; artifact names validated; size limits |
| Files | Object keys validated; no overwrite; hashes verified |
| Deletion | External ledger replayed before serving; chat history and derived files removed; orphan sweep |
| Outbound | Push and cloud off by default, HTTPS, no redirects; push host allow-list and no payload; cloud gets only a minimised question |
| Models | Loopback is not trust: the operator enrols a model server; model text never becomes a fact |
| Dependencies | `govulncheck ./...`: no reachable vulnerability (one in a required module, not called) |

## Fixed during this review

- Derived files, receipt images and uploads could outlive an interrupted
  completion or erasure.
- Unauthenticated login attempts could make the service allocate unbounded memory.
- `/metrics` would have been readable through a local reverse proxy that sets
  `X-Forwarded-For`.
- A shared export copy could remain for up to a minute after erasure.

## Residual risks

- A reverse proxy on the same host that does not set `X-Forwarded-For` exposes
  `/metrics` (counts only) and hides client addresses from login throttling.
- Data at rest is not encrypted by the application; use disk encryption.
  Backups are encrypted.
- Name replacement before cloud routing is best effort.
- Anyone who can read the data directory or the export folder bypasses
  application roles.
- A worker is trusted with the clips it leases.
- Deleted data can persist in older backups until they expire, and on SSD
  blocks until reused.
- Prompt injection can change which read-only tool a question uses; it cannot
  write or add statements.
