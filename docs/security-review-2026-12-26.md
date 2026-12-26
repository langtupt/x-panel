# Security and logic review — 2026-12-26

Review of the API, the agent, the installer and every page of the web UI.

## Fixed

### Security

- **"Log in as" sessions outlived the person who opened them (high).** Resetting the password of a reseller, suspending it, or moving a customer away from it left its open "log in as" sessions working. They now end together, and each request checks that the opener may still manage the account.
- **Access tokens worked for up to 15 minutes after revocation (medium).** A password change or suspension now ends them at once (`users.session_epoch`).
- **PHP repository key downloaded to a fixed name in `/tmp` as root (low).** It now goes to a private directory.
- **Open MariaDB connections survived a suspension (low).** They are closed, as PostgreSQL connections already were.
- **Dependencies.** `go.opentelemetry.io/otel` 1.48.0 (GO-2026-6974).

### Logic

- **One broken Node.js, Next.js or Go application blocked its whole account.** Changes to other websites, certificate renewals and suspension failed while it could not start. It is now reported as a warning.
- **Restore on a new server failed** when a top-level directory of the home was missing.
- **Several browser tabs renewing the session together** signed the user out everywhere. Only a token that was already exchanged, and comes back more than 30 seconds later, counts as stolen.
- **Changing aliases replaced an uploaded or self-signed certificate** with a Let's Encrypt request. The certificate is kept and a warning shown. Reissuing from the Websites page also keeps wildcard names.
- **Concurrent mail changes** of two accounts could drop one of them from the mail server until the next change.
- **Backup retention** counted Google Drive and FTP together. Each destination now keeps its own number of backups.
- Backups include deploy commands and per-site PHP settings.
- Passwords over 72 bytes gave an internal error; email addresses with a display name were accepted.
- Traffic between the last reading and a log rotation was not counted.
- Node.js pre-releases (27 alpha) were offered, and became the version of every website without a chosen one. Only stable versions are offered.
- Installing or removing packages waits for another running `apt` instead of failing.
- Ended sessions (30 days) and finished tasks (90 days) are pruned.

### Web UI

- "New file" could empty an existing file of the same name.
- Fast navigation or switching accounts in the file manager could show the wrong folder.
- Uploads and downloads failed when the session had just expired.
- Banning or unbanning an address discarded unsaved firewall settings.
- "+1 month" from 31 January gave 3 March.
- Confirmation before suspending an account, turning off HTTPS, replacing a certificate, and deleting a database backup.
- The activity log names every action.

## Tests

- New `tests/e2e/sessions.sh`; `tests/e2e/backup.sh` restores into a home without `www`.
