# ADR-0003: Single-flight re-login retry on session expiry

Date: 2026-09-15
Status: Accepted

## Context

The switch Web UI issues a session cookie at login (`POST /logon.cgi`); every
later request must carry it, and the switch serves the login form instead of
any requested page once the session has expired. Terraform applies can span
longer than the switch keeps its session (idle timeouts, reboots, admin
logouts). Before this decision, a mid-plan expiry surfaced
`client.ErrPageReturnedLogin` and aborted the apply — with some resources
already written and no recovery path, because no module owned re-login:
`Authenticate` ran exactly once, at provider Configure time.

## Decision

- The protected-request envelope (`webui/transport.go`, `protectedRequest`)
  owns expiry recovery: on a login-page response it re-authenticates with the
  retained credentials and retries the original request exactly once. A
  retried request that is still a login page fails with
  `client.ErrPageReturnedLogin`.
- The retry fires ONLY on login-page responses, never on other failures
  (timeouts, 5xx). A login page is proof the switch never processed the
  request — the Web UI serves the login form before any page or Set.cgi
  handler runs — so a retried write cannot double-execute. Other failure
  kinds carry no such proof.
- Re-authentication is single-flight: a mutex plus a generation counter
  ensures concurrent expiring requests trigger at most one re-login; the
  rest skip re-login and retry against the fresh cookie.
- A failed re-login surfaces the Authenticate error (`ErrLoginFailed`
  semantics visible); there is no retry loop.
- `Authenticate` remains the Configure-time login — wrong credentials still
  fail at provider startup; the retry exists only for mid-plan expiry.

## Consequences

- A session expiring mid-plan stops aborting applies; the cost is one extra
  `/logon.cgi` POST per expiry.
- The contract is pinned by CI httptest tests: expiry → re-auth → retry
  succeeds (logon hit exactly twice); rejected re-login → clean error, no
  loop; an expired write executes exactly once on retry (server-counted);
  concurrent expiries share exactly one re-login under `-race`.
- Reviews must not extend the retry to non-login failures (unsafe for
  writes), remove the single-flight guard, or retry more than once — the
  safety argument above is the only reason the retry is sound.
