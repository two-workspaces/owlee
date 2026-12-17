# Deploy and Host Owlee on Railway

[![Deploy on Railway](https://railway.com/button.svg)](https://railway.com/deploy/owlee?referralCode=sLjDXb&utm_medium=integration&utm_source=button&utm_campaign=owlee)

[Owlee](https://github.com/coollabsio/owlee) is a self-hosted uptime monitor, status page, error tracker, log and trace store, web analytics tool and link shortener from coolLabs, the team behind Coolify. This template runs Owlee 0.1.0 with a private PostgreSQL database on Railway.

## About Hosting Owlee

Open the Railway domain and sign in with `ADMIN_EMAIL` and the generated `ADMIN_PASSWORD` from the Owlee service's Variables tab. Set your email before deploying; it defaults to `admin@example.com`. The template creates the owner (Owlee's root account) on the first start, before the first visitor arrives, so the public setup link is never shown and nobody else can claim the instance. Change the password in Owlee afterwards; editing the variables later does not reset an existing account.

Sign-up is closed. Add people with a workspace invite or in Admin > Users. Sign-in and ingest are rate limited per visitor address; the template tells Owlee how to read the visitor's address behind Railway's edge.

Owlee 0.1.0 is its first release. Each upgrade migrates the database forward with no way back, so back up Postgres before taking a template update.

## Common Use Cases

- Watch websites and APIs with HTTP and TCP checks, and publish a status page with incidents and maintenance windows.
- Collect errors from the official Sentry SDKs, with source maps and session replay.
- Send logs and traces over OpenTelemetry, count page views without cookies, and run short links on your own domain.

## Dependencies for Owlee Hosting

The included private Postgres service stores everything: accounts, checks, errors, replays, logs and analytics. Its volume lives at `/var/lib/postgresql/data`. Owlee itself keeps no files, so its service has no volume. Replays and source maps can move to an S3-compatible bucket in Admin > Storage.

### Deployment Dependencies

- [Owlee install and configuration](https://github.com/coollabsio/owlee/blob/main/docs/install.md)
- [Template source](https://github.com/two-workspaces/owlee)

### Implementation Details

`OWLEE_APP_KEY` is generated at deploy and encrypts the secrets Owlee saves (SMTP password, notification channels, monitor headers). Keep it with your backups and never change it: with another key Owlee cannot read them. Railway checks `/api/health/ready`. If a variable is wrong, a page explains which one instead of a crash loop.

Notifications go out by webhook, Slack, Discord and Telegram on every plan. Email alerts, invitations by mail and password resets need an SMTP server, and Railway only allows outbound SMTP on the Pro plan; an HTTPS mail relay or the other channels work everywhere. For a status page or short links on your own hostname, add the domain in Railway's Networking settings, then verify it in Owlee.

**Memory.** Measured on Railway with both services capped at 0.5 GB and at 1 GB: about 50 MB for Owlee and 100 MB for Postgres at rest, and at most 160 MB for Owlee while 12 clients sent errors, page views and API requests (about 100 requests a second). That is roughly $1.50 a month in memory at rest, plus CPU, storage and traffic; it fits the Free plan. Error replays and long log retention grow the database, so watch the Postgres volume.

## Why Deploy Owlee on Railway?

Railway gives Owlee a public HTTPS domain, a private database network and a persistent volume, and Owlee's checks run around the clock from Railway's network. Use one replica.

This independent community template has no affiliation with coolLabs. Owlee is Apache-2.0 licensed; the wrapper is MIT.
