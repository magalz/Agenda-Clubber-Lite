# Architecture Decision Index (`docs/adr/INDEX.md`)

> Valid statuses: `proposed` | `accepted` | `superseded` | `refuted` | `deprecated` | `stale`

| ID | File | Short Description | Status | Superseded By | Issues / Scope |
| :--- | :--- | :--- | :--- | :--- | :--- |
| ADR-001 | [ADR-001-mongostore-reference-write-locking.md](./ADR-001-mongostore-reference-write-locking.md) | Serialize MongoDB reference-checked writes against concurrent deletes via atomic `$inc: {rev: 1}` in `inTx` | `accepted` | — | `ACL-21`, `internal/store/mongostore/` |
| ADR-002 | [ADR-002-separated-signup-email-rate-limits.md](./ADR-002-separated-signup-email-rate-limits.md) | Isolate IP and email-hash rate limiters and pre-validate `POST /cadastro` before charging `SignupEmail` | `accepted` | — | `ACL-41`, `internal/web/`, `internal/accounts/` |
| ADR-003 | [ADR-003-mongodb-behind-domain-store-interfaces.md](./ADR-003-mongodb-behind-domain-store-interfaces.md) | MongoDB single-node replica set behind `internal/domain` store interfaces: typed filters, strict validators at every start, serialized collectives | `accepted` | — | `ACL-156`, `internal/domain/`, `internal/store/` |
| ADR-004 | [ADR-004-process-local-rate-limiting-single-instance.md](./ADR-004-process-local-rate-limiting-single-instance.md) | In-memory rate limiters per action and client, so the deployment is exactly one instance | `accepted` | — | `ACL-156`, `internal/auth/`, `internal/web/` |
| ADR-005 | [ADR-005-origin-based-csrf-defense.md](./ADR-005-origin-based-csrf-defense.md) | CSRF defense by exact `Origin` and `Sec-Fetch-Site` checks on every non-GET request, with no tokens | `accepted` | — | `ACL-33`, `ACL-156`, `internal/web/` |
| ADR-006 | [ADR-006-production-deployment-backup-rollback.md](./ADR-006-production-deployment-backup-rollback.md) | One OCI VM with Podman Compose and Cloudflare Tunnel; `mongodump` backups; rollback is previous image plus pre-upgrade dump | `accepted` | — | `ACL-156`, `deploy/` |
