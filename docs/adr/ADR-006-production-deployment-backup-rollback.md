---
id: ADR-006
title: "Production Deployment, Backup and Rollback"
status: accepted
date: 2026-11-28
superseded_by: null
issues: [ACL-156]
scope: [deploy, cmd/agenda, internal/config, docs/playbooks]
---

# ADR-006: Production Deployment, Backup and Rollback

## Context
The product is a small closed community (ADR-004 assumes one instance). Before the first production deploy the product owner decided, on 2026-11-28 and earlier, where it runs, how it is published, how its data is backed up and how a bad release is undone. The README ("Deploy") and `AGENTS.md` carry fragments; this record is the one place for the decision and its reasons. The step-by-step procedures are in `docs/playbooks/production-runbook.md` and `docs/playbooks/production-operations.md`, written by other tasks of the same phase; this record does not repeat them.

## Options Considered
1. **A managed database:** less to operate, but a recurring cost and a second vendor for a community this size, and it would not remove the need for the application-level backup discipline below. Rejected.
2. **Kubernetes (or another orchestrator):** far more machinery than one app and one database need. Rejected.
3. **Cloudflare Access on the whole hostname:** simple to reason about, but sign-up pages and the links in confirmation and password-reset emails must be reachable by people who have no account yet; a login wall in front of them would stop the product from working. Rejected in favor of Access on `/admin` only.
4. **One VM, Podman Compose, Cloudflare Tunnel (chosen).**

## Decision
- **Host.** One OCI ARM64 virtual machine in Brazil running a Podman Compose stack (the stack lives in the operator's `magalz-infra` repository, not here). One app instance (ADR-004).
- **Image.** Built on the host from `deploy/Containerfile`: a `golang:1.27-alpine` builder with `CGO_ENABLED=0` cross-compiling for the target architecture, and a `gcr.io/distroless/static-debian12:nonroot` final image that runs as `nonroot`, listens on `8120` and starts `/app/agenda serve`. The OCI `HEALTHCHECK` is ignored by Podman unless built with `--format docker`, so the compose file defines the health check with `/app/agenda healthcheck`.
- **Database.** MongoDB as an authenticated single-node replica set on the compose network only, with no published port (ADR-003). The database user needs `dbAdmin` as well as `readWrite` because the app installs its validators at every start.
- **Publication.** Cloudflare Tunnel to `https://agendaclubber.magalz.space` (`APP_ORIGIN`, ADR-005). The `cloudflared` peer address is in `TRUSTED_PROXY_CIDRS`, which production requires (ADR-004). Cloudflare Access protects `/admin` only; the rest of the site is public, since access control is the app's own login and approval. An edge rate-limit rule covers the three anonymous POSTs (`/cadastro`, `/confirmar/reenviar`, `/senha/esqueci`), on top of the in-process limits.
- **Email.** SMTP2GO on port `587` with mandatory STARTTLS and login (`APP_ENV=prod` refuses a config without `SMTP_HOST` or `SMTP_USERNAME`). The free plan allows 1,000 emails a month, which the global anonymous budget of ADR-004 protects.
- **Backups.** `mongodump`, run outside the app: there is no `backup` subcommand (the SQLite one was removed with the move to MongoDB, ADR-003). Weekly, two copies kept on the VM and rotated, and replicated to a second server in Brazil.
- **Rollback.** The previous image plus the dump taken before the upgrade. The image alone is not enough: `EnsureSchema` replaces the stored validators with the ones the running binary knows, and an older binary's strict `additionalProperties: false` validator would refuse documents written under the newer schema. So every upgrade starts with a fresh dump, and a rollback restores it together with the previous image.
- **Logs.** Kept for 90 days. The app logs structured JSON through `log/slog` without secrets, bodies or cookies.
- **Bootstrap.** The first admin is created with `/app/agenda create-admin`. `seed-dev` refuses to run with `APP_ENV=prod`.

## Consequences
- **Positive:** a small, cheap and well-understood stack; the database is unreachable from outside the compose network; the public site works for people who are not signed in; a rollback has one defined shape.
- **Negative and accepted:**
  - one VM and one instance: an outage of either is an outage of the site, and a deploy restarts the app and resets its in-memory limits (ADR-004);
  - the weekly schedule means a failure between two dumps can lose up to a week of data unless an extra dump is taken; the dump before every upgrade narrows this for releases only;
  - a rollback that crosses a schema change discards what was written after the dump;
  - Cloudflare Access covers `/admin` only, so the admin pages rely on it and on the app's own admin check together.
- **Open:** the exact retention counts, the replication mechanism and the restore drill belong to the operations playbook; this record fixes the policy, not the commands.

## Verification & Links
- **Code / Contracts:** `deploy/Containerfile`, `deploy/compose.dev.yml` (the dev stack only), `cmd/agenda/main.go` (subcommands, `openStore`, `EnsureSchema`), `internal/config/config.go` (production requirements), `README.md` ("Deploy")
- **Playbooks:** `docs/playbooks/production-runbook.md`, `docs/playbooks/production-operations.md` (being written by other tasks of this phase)
- **Verification status:** the code facts above are checked against the repository. The VM, tunnel, Access rule, edge rate limit, backup schedule, replication, retention and the log period are product-owner and operator decisions of 2026-11-28 recorded here; they live outside this repository and are not verifiable from it.
- **Tracker:** `ACL-156`
- **Related:** ADR-003 (database and validators), ADR-004 (single instance, trusted proxy), ADR-005 (origin)
