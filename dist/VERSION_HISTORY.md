# LAN HIBP version history

Versions use **major.minor.bugfixes**. Increase the major number for incompatible
changes, the minor number for backward-compatible features and the bugfix
number for corrections. Reset the numbers to the right of the one changed.
Record each release's creation date as YYYY-MM-DD, newest first. Include
changes to configuration, stored data, deployment and rollback when applicable.

## 1.24.0 — 2026-12-28

- At `debug`, log TCP connections, TLS failures and HTTP request outcomes
  for the API and HTTP-01 listeners. Include source IP, method, endpoint
  label and HTTP status where available. Omit hashes, bodies, headers,
  query strings and challenge tokens.

**Upgrade from 1.23.0.** Once published, run `sudo /usr/local/bin/lanhibp --upgrade`.
Existing `debug` configurations will log client IPs and match outcomes.
Choose `info` or a quieter level to disable access logging. No database
changes are required.

## 1.23.0 — 2026-12-28

- Include the active `log_level` alongside the service version in the
  informational journal entry on every start or restart. This entry appears
  at `info` and `debug`.

**Upgrade from 1.22.1.** Run `sudo /usr/local/bin/lanhibp --upgrade` once published.
No configuration or database changes are required.

## 1.22.1 — 2026-12-28

- Keep the active journal level in local `--status` output and omit
  `log_level` from `GET /v1/status`, restoring the 1.21.0 API fields.

**Upgrade from 1.22.0 or earlier.** Run `sudo /usr/local/bin/lanhibp --upgrade`.
No configuration or database changes are required.

## 1.22.0 — 2026-12-28

- Show the active journal log level in `--status` and in the `log_level`
  field of `GET /v1/status`.

**Upgrade from 1.21.0.** Run `sudo /usr/local/bin/lanhibp --upgrade`.
No configuration or database changes are required.

## 1.21.0 — 2026-12-28

- Send startup scan, initial download and refresh progress exclusively to
  the journal at `debug`. Stop creating, writing and rotating progress files.
  Existing files remain untouched. CLI and API progress work at every level.

**Upgrade from 1.20.0.** Run `sudo /usr/local/bin/lanhibp --upgrade`.
For detailed progress, set `"log_level": "debug"` and restart LANHIBP.
Replace any progress file monitors with `journalctl -u lanhibp -f --grep='phase='`.
No database changes are required.

## 1.20.0 — 2026-12-28

- Add `log_level` for systemd journal output. Select `none`, `error`, `warn`,
  `info` (default) or `debug`. The separate progress log is unchanged.

**Upgrade from 1.19.0.** Run `sudo /usr/local/bin/lanhibp --upgrade`.
Existing configurations work unchanged. To change verbosity, set
`log_level` after upgrading and restart the service. Remove the key before
rolling back to an older binary. No database changes are required.

## 1.19.0 — 2026-12-26

- Show the connecting server’s IP address for the last completed lookup
  and the last positive match in `--status` and `GET /v1/status`.
  All clients with status access can see these addresses.

**Upgrade from 1.18.0.** Run `sudo /usr/local/bin/lanhibp --upgrade`.
No configuration or database changes are required.

## 1.18.0 — 2026-12-26

- Show the UTC date and time of the last completed password lookup and
  the last positive match in `--status` and `GET /v1/status`.

**Upgrade from 1.17.0.** Run `sudo /usr/local/bin/lanhibp --upgrade`.
No configuration or database changes are required.

## 1.17.0 — 2026-12-26

- Show the UTC date and time when the service first reached its current
  peak lookup rate in `--status` and `GET /v1/status`.

**Upgrade from 1.16.0.** Run `sudo /usr/local/bin/lanhibp --upgrade`.
No configuration or database changes are required.

## 1.16.0 — 2026-12-26

- Show the highest number of completed password lookups in any rolling
  second since service startup in `--status` and `GET /v1/status`.

**Upgrade from 1.15.0.** Run `sudo /usr/local/bin/lanhibp --upgrade`.
No configuration or database changes are required.

## 1.15.0 — 2026-12-26

- Show the rolling 60-second password lookup rate alongside the lifetime
  average in `--status` and `GET /v1/status`.

**Upgrade from 1.14.0.** Run `sudo /usr/local/bin/lanhibp --upgrade`.
No configuration or database changes are required.

## 1.14.0 — 2026-12-26

- Show average completed password lookups per second since service startup
  in `--status` and `GET /v1/status`.

**Upgrade from 1.13.0.** Run `sudo /usr/local/bin/lanhibp --upgrade`.
No configuration or database changes are required.

## 1.13.0 — 2026-12-26

- Show service uptime and the percentage of completed password lookups
  with positive matches in `--status` and `GET /v1/status`.

**Upgrade from 1.12.0.** Run `sudo /usr/local/bin/lanhibp --upgrade`.
No configuration changes or database rebuild are required.

## 1.12.0 — 2026-12-26

- Report completed password lookups and positive matches since service
  startup in `--status` and `GET /v1/status`.

**Upgrade from 1.11.0.** Run `sudo /usr/local/bin/lanhibp --upgrade`.
No configuration changes or database rebuild are required.

## 1.11.0 — 2026-12-26

- Show the current average startup scan rate in files per second in
  `--status` and as `database_scan_files_per_second` in `GET /v1/status`.

**Upgrade from 1.10.0.** Run `sudo /usr/local/bin/lanhibp --upgrade`.
No configuration changes or database rebuild are required.

## 1.10.0 — 2026-12-26

- Log the startup database scan every 300 seconds and on completion,
  including files checked, percentage, average files per second, estimated
  time remaining and invalid entries. Download logging stays at 30 seconds.
- Coordinate scan and download writes during log rotation.

**Upgrade from 1.9.0.** Run `sudo /usr/local/bin/lanhibp --upgrade`.
No configuration changes or database rebuild are required.

## 1.9.0 — 2026-12-26

- Report startup scan progress, files processed, total files and estimated
  time remaining separately from sync progress in `--status` and `GET /v1/status`.

**Upgrade from 1.8.0.** Run `sudo /usr/local/bin/lanhibp --upgrade`.
No configuration changes or database rebuild are needed.

## 1.8.0 — 2026-12-26

- Show allocated filter bytes, distinct hash totals, scan status and width
  conversion progress in `--status` and `GET /v1/status`.
- Support 16-, 24- and 32-bit filters via `filter_bits`. The existing
  32-bit format remains the default.
- Document the [storage layout](README.md#database-storage), startup scan,
  [width conversion and downgrade procedure](README.md#choose-the-filter-width).

**Upgrade from 1.7.0.** Run `sudo /usr/local/bin/lanhibp --upgrade`.
No rebuild or configuration change is required to retain 32 bits. Before
rolling back, convert all filters to 32 bits and remove the new config key.

## 1.7.0 — 2026-12-26

- Add `--help` and `-h` with command descriptions and default paths.
- Document the database layout and how to check the service data path.

**Upgrade from 1.6.0.** Run `sudo /usr/local/bin/lanhibp --upgrade`.
No configuration or data changes are required.

## 1.6.0 — 2026-12-26

- Add `lanhibp --check-upgrade` to compare the local application version
  with GitHub without downloading a binary, installing it or restarting
  the service. The check works without root access.

**Upgrade from 1.5.0.** Run `sudo /usr/local/bin/lanhibp --upgrade`.
No configuration or data changes are required.

## 1.5.0 — 2026-12-26

- Add `--upgrade` to compare the installed version with GitHub main,
  verify the architecture and SHA-256 checksum, replace the executable
  and restart the systemd service. Restore the previous build if restart
  or the local version check fails.
- Document [installation from GitHub](README.md#install-from-github) and
  [application upgrades](UPDATING.md#upgrade-from-github).

**First upgrade from 1.4.0 or earlier.** Follow the
[one-time manual procedure](UPDATING.md#first-upgrade-from-140-or-earlier).
No configuration changes, systemd changes or database rebuild are needed.

## 1.4.0 — 2026-12-26

- Add `lanhibp --update` to trigger a conditional refresh from the VM.
  The running scheduler preserves the active sweep and upstream retry delays.

**Upgrade from 1.3.0.** Replace the binary and restart the service to
enable the local command. No configuration changes or filter rebuild
are needed. See the [production update guide](UPDATING.md).

## 1.3.0 — 2026-12-26

- Add `lanhibp --status` for a live summary of initial downloads and
  scheduled updates through a private local Unix socket.

**Upgrade from 1.2.0.** Replace the executable and restart the service
to enable the status socket. No configuration, systemd or data changes
are required. See the [production update procedure](UPDATING.md).

## 1.2.0 — 2026-12-26

- Add `lanhibp --version` to print the installed version and exit before startup.

**Upgrade from 1.1.0.** Replace the executable using the
[production update procedure](UPDATING.md). Restart to run the new build.
No configuration or data migration is required.

## 1.1.0 — 2026-12-26

- Return the running application version in `GET /v1/status`.
- Record the version in the systemd journal and progress log at startup.
- Include the version in the Debian release filename.

**Upgrade from 1.0.0.** Replace the binary and restart the service using the
[production update procedure](UPDATING.md). Existing configuration, filters,
certificates and checkpoints remain compatible in both directions.

## 1.0.0 — 2026-12-26

First numbered release of the Go service. This entry groups the features
developed before version tracking began.

- Serve SHA-1 membership checks via HTTPS using 32-bit Ribbon filters.
  Restrict access by IPv4 and IPv6 address or subnet.
- Download and refresh HIBP ranges concurrently with ETags, adaptive pacing,
  shared backoff and resumable checkpoints.
- Report rates, progress and estimated time remaining in the rotating log
  and at `GET /v1/status`.
- Support manual TLS certificates and optional Let's Encrypt HTTP-01
  issuance and renewal through Certbot.
- Package Debian 13 AMD64 and ARM64 binaries, a systemd unit, source,
  checksums and a Laravel verifier.

**Upgrade from the preceding unnumbered Go build.** The executables are
unchanged. If the installed binary matches the release binary, no restart
is needed. No configuration change, filter rebuild or data migration is
required for this release. See the [production update guide](UPDATING.md).
