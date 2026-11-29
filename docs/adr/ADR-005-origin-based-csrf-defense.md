---
id: ADR-005
title: "Origin and Sec-Fetch-Site CSRF Defense Without Tokens"
status: accepted
date: 2026-11-28
superseded_by: null
issues: [ACL-33, ACL-156]
scope: [internal/web, internal/auth, internal/config]
---

# ADR-005: Origin and Sec-Fetch-Site CSRF Defense Without Tokens

## Context
Every state-changing action is a form post from a server-rendered page, many of them swapped in by HTMX, under a strict CSP (`script-src 'self'`, no inline script, no `style` attributes). The session lives in a cookie. A cross-site page could make a signed-in browser post to the site, so something must stop it. The defense was introduced with the session middleware (`e5c820a`, test-first in `8b83cf0`) and is part of the "Security rules" of `AGENTS.md`; this record gives the reasoning and the conditions it depends on.

## Options Considered
1. **Synchronizer tokens (a hidden field per form, checked against the session):** the classic answer, but it needs per-session state, a field in every form and every HTMX fragment, and renewal on cache and back-button cases. More code and more failure modes than the threat needs.
2. **Double-submit cookie:** no server state, but a second cookie, a header or field to keep in step in every form, and it is weaker when a sibling subdomain can set cookies.
3. **Origin and `Sec-Fetch-Site` checks plus `SameSite=Lax` (chosen):** every modern browser sends `Origin` on a cross-origin or same-origin POST, and the check needs no state and no change to any form or template.

## Decision
Refuse any request that could change state unless it provably comes from this site, and add no CSRF token.

- **The check.** `sameOrigin` (`internal/web/auth.go`) lets `GET`, `HEAD` and `OPTIONS` through. For any other method it answers 403 (`origem não permitida`) when the `Origin` header is missing, is not exactly `APP_ORIGIN`, or when `Sec-Fetch-Site` is `cross-site`. `Sec-Fetch-Site: same-origin` or `same-site` passes the second test, but `Origin` still has to match.
- **Order of the middleware.** `Router` (`internal/web/app.go`) runs `requestLog`, `recovery`, `securityHeaders`, `limitBody` (64 KiB) and then `sameOrigin`, and only after that `loadSession` and the routes. A cross-site request is therefore refused before any session lookup and before any handler reads its body.
- **Mutations are POST only.** No route changes state on `GET` (a `GET /confirmar-email` only shows the confirm button and does not consume the token), which is what lets `sameOrigin` leave `GET` alone.
- **The cookie.** The session cookie is `__Host-acl_session`: `Secure` (also in dev), `HttpOnly`, `SameSite=Lax`, `Path=/`, no `Domain` (`setSessionCookie`). `Lax` keeps the cookie off cross-site POSTs; `__Host-` stops a sibling subdomain from planting or overwriting it.
- **No CORS.** The app sends no `Access-Control-*` header, so no other origin can read a response or preflight a request.

## Conditions the defense depends on
Each of these breaks it if it stops being true:
- **`APP_ORIGIN` is exact** (scheme, host and port): `config` normalizes it to `scheme://host[:port]` (`parseOrigin`: lower-cased host, default port dropped, a path, query or userinfo refused) and the comparison is a string equality with the browser's `Origin`. A mistyped value refuses every post of the real site, and a value that names another origin would trust that origin (its pages would pass the check while the real site failed), so `APP_ORIGIN` must be the site's own origin. The widening is real only for a same-site sibling origin or a browser that sends no Fetch Metadata, because `sameOrigin` (`internal/web/auth.go`) also refuses `Sec-Fetch-Site: cross-site`.
- **No `GET` changes state.** A state-changing `GET` would skip the check, and `SameSite=Lax` sends the cookie on top-level `GET` navigation.
- **No CORS relaxation.** Adding `Access-Control-Allow-Origin` or credentials for another origin would let it read pages and then post from a page the check treats as trusted.
- **A reverse proxy must pass `Origin` unchanged.** The production path (Cloudflare Tunnel, ADR-006) is expected to; the pre-deploy checks must confirm it. A proxy that rewrote or dropped `Origin` would make every post fail (or, if it set `Origin` itself, defeat the check).
- **The site stays on one origin**, with no sibling subdomain that serves untrusted content; `__Host-` covers cookie planting but not a same-site page that the browser reports as `same-site`.

## Consequences
- **Positive:** no state, no hidden field, nothing to render in an HTMX fragment, and the same rule covers forms that work without JavaScript and HTMX posts. The check is one function with its own tests.
- **Non-browser clients must send `Origin`** with the exact `APP_ORIGIN` on every `POST` (a script, a health probe, a test). Tests set the header; `TestSameOriginRunsBeforeTheSession` pins that the check precedes the session.
- **Negative:** the defense relies on the browser sending `Origin`. A very old browser that omits it on same-origin posts is locked out, which is acceptable for a closed community. It is a defense against forged cross-site requests only, not against script injection on the site itself (the CSP covers that, see BDR-007).

## Verification & Links
- **Code / Contracts:** `internal/web/auth.go` (`sameOrigin`, `setSessionCookie`), `internal/web/app.go` (`Router`), `internal/auth/session.go` (`SessionCookieName`), `internal/config/config.go` (`APP_ORIGIN`)
- **Tests:** `internal/web/auth_test.go` (`TestSameOrigin`, `TestSameOriginInTheRouter`, `TestSameOriginRunsBeforeTheSession`)
- **Tracker:** `ACL-33` (the session middleware and the Origin check, `e5c820a` and `8b83cf0`), `ACL-156` (this record)
- **Related:** `docs/bdr/BDR-007-web-security-progressive-enhancement-and-ux.md`, ADR-004 (limits keyed on the client address that sits behind the same proxy)
