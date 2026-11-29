---
id: ADR-004
title: "Process-Local Rate Limiting and Single-Instance Deployment"
status: accepted
date: 2026-11-28
superseded_by: null
issues: [ACL-156, ACL-41, ACL-43, ACL-145, ACL-146, ACL-148]
scope: [internal/auth, internal/web, internal/config, cmd/agenda]
---

# ADR-004: Process-Local Rate Limiting and Single-Instance Deployment

## Context
The site is public and has anonymous POSTs that cost money (email through a free SMTP plan of 1,000 messages a month) or CPU (Argon2). It runs as one app container on one VM (ADR-006). ADR-002 split the limiters by dimension and action; this record states where the counters live and what the design therefore assumes. It does not repeat ADR-002.

## Options Considered
1. **A shared store (Redis or MongoDB) for the counters:** survives restarts and would allow several instances, at the price of another moving part (Redis) or a database write on every request (MongoDB), and of a failure mode for the limiter itself. Not needed for one instance.
2. **Limits only at Cloudflare:** the edge sees traffic before the app, but it cannot key on an email hash, a user or a wrong-password count, and it does not protect a deployment reached any other way. It is kept as an extra layer (ADR-006 names an edge rate-limit rule on the three anonymous POSTs), not as the only one.
3. **In-memory limiters in the process (chosen).**

## Decision
Rate limits live in memory in each process, and the deployment is exactly one app instance.

- **The limiter.** `auth.Limiter` (`internal/auth/limiter.go`) is a fixed window per key: a key's window starts at its first hit. It is in memory and safe for concurrent use. `LimiterMaxKeys` is 100,000 and, at the cap, a new key is denied (fail closed), so a flood of distinct keys neither grows memory nor lifts the limit of a known key; expired keys are swept at most once per window. `Blocked` asks without counting and, at the cap, reports an unknown key as blocked, so the password block fails closed too.
- **One limiter per action.** `Limits` in `internal/web/app.go` holds these (limit per window, key):

  | Limiter | Limit | Key |
  | :--- | :--- | :--- |
  | `Login`, `Confirm`, `Reset` | 10 / minute each | client |
  | `Signup`, `Resend`, `Forgot`, `ProfileEmail` | 5 / hour each | client |
  | `SignupEmail`, `ResendEmail`, `ForgotEmail`, `ProfileEmailEmail` | 5 / hour each | email hash |
  | `Suggestions` | 60 / minute | client |
  | `PasswordCheck` | 30 / minute | user |
  | `PasswordFailures` | 5 / 15 minutes | client |
  | `Requests` | 10 / hour | user |
  | `AnonymousMail` | 100 / 24 hours | the whole site (one fixed key) |

- **The client key.** `clientKey` (`internal/web/client_key.go`) is the IPv4 address (an IPv4-mapped IPv6 address counts as IPv4) or the masked /64 prefix of an IPv6 address, because one connection owns a whole /64 and can change address inside it at will; the fixed key `unknown` stands for an empty address. It reads `c.ClientIP()` only (ACL-145, see ADR-002).
- **Login block by client, not by account.** 5 wrong passwords from one client in 15 minutes block that client (`Limits.PasswordFailures`, `Blocked`) in `POST /entrar`, `POST /senha/trocar` and `POST /perfil/email`, whichever account it tried. This replaced the per-account lockout of ACL-43 by a product-owner decision of 2026-11-28 (ACL-146, recorded in BDR-001 and BDR-002): anyone could lock another person's account by failing on purpose. A wrong password never locks an account now.
- **A global budget for email without login.** `AnonymousMail`, charged last by sign-up, resend and forgot-password (ACL-148, ADR-002), puts a hard ceiling on the SMTP cost.
- **Client address.** `Router` calls `SetTrustedProxies(TRUSTED_PROXY_CIDRS)` and sets `RemoteIPHeaders` to `CF-Connecting-IP` only; `TrustedPlatform` is never set (`internal/web/app.go`). `config.Load` refuses a `/0` prefix and, with `APP_ENV=prod`, an empty `TRUSTED_PROXY_CIDRS`.

## Assumptions the design depends on
- **Exactly one app instance.** Two instances would each keep their own counters, so every limit and the 100-a-day mail budget would double; and each would run the in-process jobs (`startJobs` in `cmd/agenda/main.go`: the outbox worker, `purgeLoop`, and `dailyLoop` with `SendPasswordReminders` and `PurgeUnconfirmedSignups`). The daily jobs are written to be idempotent (a reminder is marked in the same transaction that queues it), which narrows the harm of a double run, but that is not a design for two instances.
- **A restart forgets every counter.** The limits, the login block and the mail budget reset at each restart or deploy. Someone who can trigger restarts would get fresh budgets; the operator would see the restarts.
- **`TRUSTED_PROXY_CIDRS` is correct.** It must list the proxy peer as the app sees it (the `cloudflared` address). Without it every client would share the proxy's key, so one person's failures would block everyone; production refuses to start without it. Set too wide, it would let a client forge `CF-Connecting-IP`.

## Consequences
- **Positive:** no extra service, no network hop on the hot path, nothing to fail but the process; bounded memory; the behavior is covered by plain unit tests.
- **Accepted risks** (from BDR-001, BDR-002 and ADR-002, not new ones):
  - there is no per-account limit against a password attack from many addresses (product-owner decision of 2026-11-28);
  - an attacker who spends the global mail budget also stops legitimate sign-ups, resends and resets for the rest of the window, which trades availability for a ceiling on SMTP cost; the Error log line `anonymous email budget spent` is the signal to act;
  - counters vanish at restart.
  - because `clientKey` (`internal/web/client_key.go`) keys by the IPv4 address or the IPv6 /64, clients that share one public address (the same wi-fi, or a mobile carrier's NAT) share a limiter key, and a login block or a budget hit applies to all of them for up to 15 minutes. The product owner accepted this on 2026-11-28 (BDR-001): the alternative, locking the account, let anyone lock another person's account by typing wrong passwords. The Privacy Notice and the Terms of Use say that the block reaches everyone on the same network.
- **Switching later:** a second instance, or a restart-proof counter, needs the limiters behind a small interface with a shared backend, and the daily jobs under a lock or a single owner. `Limits` is the one place that builds the limiters.

## Verification & Links
- **Code / Contracts:** `internal/auth/limiter.go`, `internal/web/app.go`, `internal/web/client_key.go`, `internal/web/routes_login.go`, `internal/config/config.go`, `cmd/agenda/main.go`
- **Tests:** `internal/auth/limiter_test.go`, `internal/web/client_key_test.go`, `internal/web/auth_test.go` (`TestNewAppLimits`), `internal/web/routes_login_test.go` (`TestLoginBlocksTheClientAfterFiveWrongPasswords`, `TestLoginSuccessDoesNotResetTheFailures`, `TestLoginBlockIsPerIPv6Prefix`), `internal/web/mail_budget_test.go`
- **Tracker:** `ACL-156`; decisions carried by `ACL-41`, `ACL-43`, `ACL-145`, `ACL-146`, `ACL-148`
- **Related:** ADR-002 (separate limiters), `docs/bdr/BDR-001-secops-backlog-decisions.md`, `docs/bdr/BDR-002-account-lifecycle-and-auth-policy.md`, ADR-006
