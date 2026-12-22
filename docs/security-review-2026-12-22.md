# Security and logic review — 2026-12-22

Code review of the agent, the API and the file manager, started from a report that extracted ZIP files sometimes show folders and files as blank files.

## Fixed

### Archives and uploads

- **Folders and files extracted as blank files.** ZIP tools on Windows may write folders as `name\` or as an empty entry without a folder mark; both became empty files. Names are now normalised first, and names in a legacy code page are converted to UTF-8.
- **Partial extraction.** Extraction was killed after 120 seconds or when the browser disconnected, and it wrote straight to the final path. It now unpacks and verifies everything in a hidden staging directory and then moves it into place. A damaged, password-protected or unsupported archive, or a full quota, changes nothing and gives a clear message. Extract, compress and copy may take up to one hour, with at most three running per account.
- **Truncated uploads.** A dropped upload left a truncated file that could then be extracted. A file now appears only once it has arrived completely.
- Compressing a folder that contains a FIFO no longer hangs. Skipped links are reported.

### Security

- **Root could be tricked into creating files and directories outside a home (high).** `fsutil` checked a path and then used it again as root. An account could swap a directory for a symlink in between and get a directory it owns elsewhere on the server. Every step now works on open directory handles.
- **Mail interception through a website domain (high).** The rule from the previous review could be bypassed by first adding a website named `gmail.com`. Accounts can no longer add public mail providers, or a subdomain of a domain another account hosts. Administrators are not restricted, and resellers may share a domain between their own customers.
- **Suspended account switched back on (medium).** A task holding old account data, such as a certificate request, could re-enable the websites of an account suspended meanwhile. The current state is now read under the account lock.
- **FTP backup destination could reach local services (medium).** The agent runs `curl` as root, so an account could probe loopback ports and link-local addresses. These are refused, and the checked address is pinned.
- **Unlimited password guessing from a stolen session (low).** Changing the password, turning off 2FA and renewing recovery codes are limited to 10 failures in 15 minutes.
- **Bcrypt cost in an imported backup (low).** A crafted backup could give a mailbox a cost of 31 and overload the mail server. Only costs 4–12 are accepted.
- **Session signing key visible during installs and upgrades (medium).** The installer passed `xpanel.env`, including `XPANEL_JWT_SECRET`, and the administrator password as command-line arguments, which every process on a server can normally read. Customer jobs, sites and builds are already kept from seeing other processes, but programs started by a PostgreSQL restore were not. Both now go through the environment.
- **PostgreSQL restore ran outside the account's limits (low).** psql commands in a dump (`\!`) can start programs. The import now runs in the account's own slice with the same restrictions as builds, and ends with the restore.
- **Dependencies.** Go 1.26.12, go-jose 4.1.5, golang.org/x updates, Next.js 16.5.3. `govulncheck` finds no vulnerability the code can reach, and `npm audit` reports none.

### Logic

- An account without mailboxes could not be moved to a package below 100 MB, and such packages were given 100 MB anyway.

## Verified

On Debian 13 (1 CPU, 4 GB RAM, ext4 with quotas):

- The archive tests of `tests/e2e/files.sh` fail on v1.6.2 (folders become empty files, a damaged archive leaves part of its files, a dropped upload leaves a truncated file) and pass now.
- The symlink swap test makes the previous `fsutil` create files outside the home in every run (5 of 5), and never the new one.
- A process watching command lines during an upgrade finds the signing key and the administrator password with the previous installer, and neither with the new one.
- The new `tests/e2e/security.sh` attacks each fix through the panel and sweeps the API for missing permission checks.
- An upgrade from v1.6.2 and all e2e suites pass.

## Limits

This is not a full penetration test. Ubuntu, Debian 12, XFS and arm64 were not tested; arm64 is only compiled.
