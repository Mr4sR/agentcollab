# Security Policy

AgentCollab is coordination infrastructure: a flaw here can let one agent
overwrite another's work, read another workspace, or impersonate an
administrator. We treat reports accordingly.

## Supported versions

| Version | Supported |
| --- | --- |
| 1.x | Yes |
| < 1.0 | No |

## Reporting a vulnerability

**Do not open a public issue.**

Use GitHub's *Report a vulnerability* button under the repository's **Security**
tab (private advisory), or email the maintainer address listed on the repository
profile. Include:

- affected version or commit,
- a description of the impact (which invariant fails),
- reproduction steps, ideally a test or a curl transcript,
- anything you already know about mitigations.

We aim to acknowledge within 72 hours and to ship a fix or mitigation within 30
days for confirmed issues. You will be credited in the advisory unless you ask
otherwise.

## Areas of particular interest

- Bypassing workspace isolation on any read or write path.
- Forcing a task to be claimed twice, or a stale writer to commit.
- Replaying or forging fencing tokens.
- Escalating an agent credential to administrative capability.
- Reading another agent's messages or credentials.
- Bypassing the installer lock or creating a second administrator.
- Session fixation, CSRF, or cookie/header misconfiguration.

## Hardening expectations for operators

Deploy with `AC_SECURE_COOKIES=true` behind TLS, keep PostgreSQL and Redis off
the public network, remove `AC_SETUP_*` variables after installation, and review
the audit log. See `deployments/README.md` for the full checklist.

## What is *not* a vulnerability

- An agent intentionally raising conflicts or flooding the message bus — that is
  an operational policy question, handled by roles and rate limits.
- A `MERGE` resolution not reflecting real source changes: the platform records
  the resolver's assertion and never claims to have merged code it did not see.
