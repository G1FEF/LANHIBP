# LAN HIBP Ribbon service

[Version history](VERSION_HISTORY.md) · [Production update procedure](UPDATING.md)

Go service for Debian 13. Downloads the [HIBP Pwned Passwords SHA-1 corpus](https://haveibeenpwned.com/API/v3#PwnedPasswords)
in prefix order and builds a 16-, 24- or 32-bit Ribbon filter per range.
See [API.md](API.md) for the HTTPS contract and Laravel integration.
Independent implementation using the Go standard library. No PHP, SQLite,
cron, reverse proxy, HIBP key or external Go modules are needed on the VM.

## Sizing for up to 100 lookups/s

* Start with **2 vCPUs, 16 GiB RAM and 40 GiB SSD-backed virtual disk**
  including the OS. The service reads only one small file per request. Linux
  can use most available RAM for its filesystem cache. For a mechanical HDD,
  use 24 GiB RAM and 40 GiB disk and test cold-cache latency. Random seeks can
  bottleneck even with ample CPU. Prefer SSD when consistent latency matters.
* With 32-bit fingerprints, 32 live ranges containing 63,362 hashes projected to 9.26 GiB of file bytes
  and 12 GiB allocated on 4 KiB blocks, before inode and directory overhead.
  Allow for growth. Use local ext4 with at least 1.2 million **free inodes**
  before initial sync (check df -i). There are 1,048,576 files in 4,096
  subdirectories. No second corpus copy or plaintext staging is needed.
* Local ARM Mac smoke test with 256 synthetic cached files and TLS connection
  reuse ran 1,000 positive checks at 100/s in 9.99s, p95 1.96 ms and p99
  3.33 ms. This does not measure Debian VM, LAN, TLS handshake or cold HDD
  performance. Validate latency with your actual clients before cutover.

## Command-line help

Run `/usr/local/bin/lanhibp --help` or `lanhibp -h` to list the installed
version, available commands, options and default paths. Help exits without
reading the service configuration or contacting GitHub.

## Database storage

The default database root is **`/var/lib/lanhibp/`**. The systemd unit
passes this directory with `-data`. Check the live command for overrides.

```sh
systemctl show lanhibp --property=ExecStart
sudo /usr/local/bin/lanhibp --status
sudo du -sh /var/lib/lanhibp
```

| Relative path | Contents |
|---|---|
| `000/00000.r32` through `FFF/FFFFF.r32` | One filter per five-digit hexadecimal prefix |
| `state.json` | Sweep cursor, completion and retry times, pacing and filter target |
| `lock`, `status.sock`, `update.sock` | Service lock and private local interfaces |
| `letsencrypt/`, `letsencrypt-staging/` | Optional Certbot account, certificate and key files |

The first three prefix characters select a directory. For example, prefix
ABCDE maps to `/var/lib/lanhibp/ABC/ABCDE.r32`. A complete sweep creates
4,096 directories with 256 filters each (1,048,576 files). Each filter has
a width and format marker, a JSON header containing the prefix, seed, ETag
and distinct hash count, packed little-endian cells and a SHA-256 checksum.
The filename suffix stays **.r32 for all widths** to preserve the existing
layout and allow atomic replacement. The marker R16v1, R24v1 or R32v1
identifies the actual width. The service stores membership information.
It cannot enumerate passwords or return their original breach counts.

At startup the service reads and verifies existing filters in the background.
`--status` and `GET /v1/status` mark totals as partial until this finishes.
The startup scan first lists existing files and then verifies them.
For example, `Startup scan:  25.00% (100/400 files) | 10.00 files/s | ETA 30s` means
100 of the 400 discovered files have been checked. The rate updates on
each status request and returns to zero when verification finishes. The ETA uses the
average verification speed since listing finished. It is unknown until
the first file is checked. Completion includes invalid files, so check
the invalid count separately. A completed scan does not mean the initial
download is complete. Check `Ready` before switching clients over.
Large databases on slow disks may take time to scan. Thereafter each file
replacement updates the totals in memory. Status requests do no directory
walk. The hash total sums counts from valid filter headers. Database size
counts allocated filesystem blocks for filter files only. The du command
above also includes directory blocks, certificates, logs and state. Keep
the filters and state together when moving the service. Stop the service
before external changes and restart it to recount.

## Choose the filter width

Set the numeric `filter_bits` property in `/etc/lanhibp/config.json`.
The default is 32 when omitted. For example, to select 24 bits add this
property inside the existing JSON object, with a comma before the next entry:

```json
"filter_bits": 24
```

| Bits | Stored bytes per cell | Expected false positive probability for an absent hash |
|---|---:|---:|
| 16 | 2 | 1 in 65,536 |
| 24 | 3 | 1 in 16,777,216 |
| 32 (default) | 4 | 1 in 4,294,967,296 |

Prefer 32 bits for the lowest false positive probability. Narrower cells
save file bytes, although filesystem block rounding can reduce the savings.
The width does not change which SHA-1 digest clients send.

Restart with `systemctl restart lanhibp`. A changed width triggers a new
sweep from prefix 00000 and honours backoff. Existing completed databases
remain available during conversion, with each lookup using its range's
actual width. A partial first download stays unready until a sweep finishes.
An unchanged wider range can be narrowed locally after HTTP 304. Widening
requires downloading the full contents of each narrower range again. Allow
additional bandwidth and disk space. Check `filters_pending_conversion` after
the startup scan and wait for the sweep to complete.

Before downgrading to a pre-1.8 binary, switch back to 32 bits, finish the
conversion, check for zero pending and invalid files, and remove the
`filter_bits` setting. Older versions cannot read narrower files or accept
the new configuration key.

## Check the installed version

```sh
/usr/local/bin/lanhibp --version
```

From 1.2.0 this prints `lanhibp 1.2.0` for that release and exits without
loading configuration, locking data or starting the service. It works while
systemd is stopped. To check a running process after replacing the binary,
compare with the version reported by `GET /v1/status`.

## Check live download progress

From 1.3.0, run on the VM as root or the lanhibp service user:

```sh
/usr/local/bin/lanhibp --status
```

For a continuously updated display use `watch -n 5 /usr/local/bin/lanhibp --status`.
The report shows the running version, sync phase, readiness, percentage,
range counts, rate, adaptive limit, payload throughput and estimated time
left. Rates use the latest 30-second sample. The ETA is unknown until
progress is measurable or while paused. Idle and paused reports include
the next scheduled refresh or retry time in UTC.

Both status views show service uptime and the percentage of completed lookups
that returned a positive match. The percentage is zero before the first lookup
and rounded to two decimal places. The average lookups per second
equals completed lookups divided by elapsed service time, including startup
and idle time. It starts at zero and resets on restart.

Both status views count successful password lookups and positive filter
matches since service startup. Each repeat lookup counts separately.
Refreshes leave the counters intact. A service restart, including one
during an upgrade, resets both to zero. The rolling rate
(`Lookups/s (last 60s)`) counts completed lookups in the preceding minute
and divides by 60. During the first minute it divides by actual uptime.
`Peak lookups/s` shows the most completed lookups in any rolling one-second
window since startup. Idle periods and database refreshes leave the peak
intact. `Peak recorded at` shows the UTC date and time when the service
first reached that peak. A restart resets the peak to zero and the time
to `never` until the first completed lookup.
`Last lookup` shows when the latest successful check finished, whether
positive or negative. `Last positive match` changes only on a positive
result. Both show UTC or `never` until the corresponding event occurs
after startup.
Each timestamp includes the connecting server’s IPv4 or IPv6 address.
All clients allowed to read status can see these addresses. Behind a proxy
or NAT, the address is the peer seen by LANHIBP. The service ignores
forwarding headers. Status counters and timestamps reset on restart.
At `debug`, journald also receives IP addresses and lookup outcomes.
LANHIBP never logs the submitted hashes.

The CLI reads the same live snapshot as GET /v1/status through a private
status-only Unix socket at /var/lib/lanhibp/status.sock. If your service
uses a custom data directory, pass the same `--data /path` to the command.
No configuration, HTTPS connection or allowlist change is needed. The command
exits nonzero if the service is stopped, inaccessible or too old. It does
not start a second service. Check the journal for listener errors.

## Trigger a database refresh

From 1.4.0 run as root or the service user on the VM:

```sh
/usr/local/bin/lanhibp --update
/usr/local/bin/lanhibp --status
```

The first command asks the running service to start a full conditional
refresh now and exits after the scheduler accepts it. Check progress with
the second command. The current filters remain available. Unchanged ranges
are checked with ETags and the configured refresh rate, concurrency and
adaptive backoff apply. The next scheduled refresh is measured from completion.

This command skips only the normal interval between sweeps. It exits nonzero
when the initial download or another sweep is running, a retry delay applies,
or the service cannot be reached. It never queues a second sweep. It uses
the private update.sock in /var/lib/lanhibp. Supply the same --data directory
as the service if customised. No network API can trigger a refresh.

## Install from GitHub

These steps are for a **fresh Debian 13 VM** (amd64 or arm64). For an
existing installation, use [the upgrade guide](UPDATING.md) to preserve
the site's configuration. The public repository includes prebuilt binaries.
You do not need Go, a GitHub account or an SSH key.

Start a root Bash session on the VM. Check the [storage requirements](#sizing-for-up-to-100-lookups) above.
Fetch a clean copy into a private temporary directory and verify the package.

```bash
apt-get update
apt-get install -y ca-certificates git curl
checkout=$(mktemp -d /root/lanhibp-install.XXXXXXXX)
git clone --depth 1 --branch main https://github.com/G1FEF/LANHIBP.git "$checkout"
cd "$checkout/dist"
git rev-parse HEAD
sha256sum -c SHA256SUMS
dpkg --print-architecture
head -n 20 VERSION_HISTORY.md
```

Stop on any error. Check that every checksum reports OK and the first
version heading is the release you intend to run. These checks trust the
GitHub repository. Continue in this same `dist` directory.

1. Follow [Installation](#installation) below, starting at `adduser`. Use
   the branch for your TLS setup. For automatic HTTPS skip the manual
   config and both PEM installation commands, install the systemd unit,
   then follow [Automatic HTTPS](#automatic-https) before starting it.
2. Configure the production host and allowlist. Keep the API port private.
3. Check `/usr/local/bin/lanhibp --version`, then `/usr/local/bin/lanhibp --status`.
   The initial download begins automatically. Wait for `Ready: yes` before
   switching application servers over. Test HTTPS from an allowed client
   using [the API guide](API.md).
4. For future versions, follow [Upgrade from GitHub](UPDATING.md#upgrade-from-github).
   Running `git pull` in the checkout alone does not change the installed service.

## Installation

Use a dedicated DNS name pointing to the LAN IP for internal clients.
For automatic issuance, follow [Let’s Encrypt HTTP-01](#automatic-https)
below in place of the manual configuration and PEM installation commands.
For manual TLS, have a trusted certificate
and matching unencrypted private key ready. Install your private CA on clients
if applicable. Run the following as root in the extracted release directory.
The binary names match dpkg architectures amd64 and arm64.

```sh
sha256sum -c SHA256SUMS
apt-get update
apt-get install -y ca-certificates curl
adduser --system --group --no-create-home lanhibp
install -m 0755 "lanhibp-linux-$(dpkg --print-architecture)" /usr/local/bin/lanhibp
install -d -o root -g lanhibp -m 0750 /etc/lanhibp
install -o root -g lanhibp -m 0640 deploy/config.json /etc/lanhibp/config.json
install -o root -g lanhibp -m 0640 /path/to/fullchain.pem /etc/lanhibp/fullchain.pem
install -o root -g lanhibp -m 0640 /path/to/key.pem /etc/lanhibp/key.pem
editor /etc/lanhibp/config.json
install -m 0644 deploy/lanhibp.service /etc/systemd/system/lanhibp.service
systemd-analyze verify /etc/systemd/system/lanhibp.service
systemctl daemon-reload
systemctl enable --now lanhibp
systemctl status lanhibp
journalctl -u lanhibp -f
```

The supplied config listens on TCP 8443 and permits only loopback. Replace
the allow array with your actual clients. Example:

```json
"allow": ["127.0.0.1", "::1", "192.168.1.42", "10.20.30.0/24", "fd12:3456::/64"]
```

An empty array denies everyone. Invalid entries stop startup. Mapped IPv4
peers use IPv4 rules. Use network addresses for CIDRs. Restrict TCP 8443
with the VM firewall as well because HTTP 403 happens after TLS negotiation.
Permit outbound DNS and HTTPS to api.pwnedpasswords.com. Restart lanhibp
after changing configuration or manually replacing a certificate. A changed
refresh_days takes effect when the next sweep completes.

Check progress via an allowed client or locally using your certificate name:

```sh
curl --fail --resolve hibp.lan.example:8443:127.0.0.1 https://hibp.lan.example:8443/v1/status
df -h /var/lib/lanhibp
df -i /var/lib/lanhibp
```

## Automatic HTTPS

Optional on Debian 13. The service runs Certbot in webroot mode to request
and renew a single hostname certificate from Let’s Encrypt. The Go process
binds TCP 80 during Certbot checks and serves only GET requests for challenge
tokens under /.well-known/acme-challenge/. Its HTTP listener has no API,
redirect or LAN allowlist. Outside checks the listener closes. API requests
always use HTTPS on the configured listen address and the regular allowlist.

1. Choose a hostname under a public domain you control. Public A and any
   AAAA records must route to the VM for validation. Forward public TCP 80
   to VM TCP 80 if using NAT. Leave port 80 available for future renewals
   and allow outbound HTTPS to Let’s Encrypt. No other process may bind
   port 80 on the VM. Keep TCP 8443 private. Split DNS can resolve the
   same hostname to the LAN IP for clients. A LAN-only DNS name or blocked
   inbound HTTP cannot pass [HTTP-01](https://letsencrypt.org/docs/challenge-types/).
2. Install the new binary, service user, /etc/lanhibp directory and base
   systemd service as above. Run the following from the release directory
   as root. The drop-in lets the unprivileged service bind a low port.

```sh
apt-get install -y certbot
install -d -m 0755 /etc/systemd/system/lanhibp.service.d
install -m 0644 deploy/http01.conf /etc/systemd/system/lanhibp.service.d/http01.conf
test -e /etc/lanhibp/config.json || install -o root -g lanhibp -m 0640 deploy/config-http01.json /etc/lanhibp/config.json
editor /etc/lanhibp/config.json
```

3. For an existing installation, keep the allowlist and sync settings,
   remove certificate and private_key and add this object inside the JSON
   configuration. Replace the example hostname and email. Review the
   [subscriber agreement](https://letsencrypt.org/repository/) and set
   agree_tos to true only if you accept. False prevents managed startup.

```json
"letsencrypt": {
  "domain": "hibp.example.org",
  "email": "admin@example.org",
  "agree_tos": false,
  "staging": true
}
```

4. Test validation in staging before production. Staging certificates are
   untrusted by normal clients. Check the journal for the certificate expiry.

```sh
systemctl daemon-reload
systemctl enable lanhibp
systemctl restart lanhibp
journalctl -u lanhibp -f
```

5. After staging succeeds, set staging to false and restart lanhibp. Verify
   the production endpoint from an allowed client with normal TLS checks.

```sh
curl --fail https://hibp.example.org:8443/v1/status
```

Production and staging certificates, account keys and Certbot logs live under
/var/lib/lanhibp/letsencrypt and /var/lib/lanhibp/letsencrypt-staging
respectively. Protect and preserve these when moving or rebuilding the
filter database. No DNS credentials or additional cron jobs are required.
Without a valid cached certificate the initial request blocks startup of
HTTPS and the downloader. Failures retry hourly. The service checks for
renewal every 12 hours using Certbot's --keep-until-expiring option. New
TLS handshakes use the replacement certificate without restarting the
service. Renewal errors leave the previous certificate loaded. Monitor
the journal and certificate expiry, as clients will reject expired certificates.

## Journal logging

Set `log_level` in `/etc/lanhibp/config.json`. For example, add
`"log_level": "warn",` before the existing `filter_bits` entry.
Omitting the setting defaults to `info`. Use one of the lowercase values
below. Other values prevent startup.

| Level | Messages sent to the systemd journal |
| --- | --- |
| `none` | No LANHIBP messages, including fatal errors |
| `error` | Errors such as failed downloads, certificate failures and listener errors |
| `warn` | Errors plus warnings about upstream backoff or invalid database entries |
| `info` | All of the above plus startup version and log level, listeners, sync events and certificate status |
| `debug` | All of the above plus worker and rate settings, checkpoints, scan and sync progress, and incoming connections and requests |

Use `--status` to see the running service’s active setting under `Log level`.
Only the private status socket supplies it. Editing the file alone leaves it unchanged.
Restart after editing and check the active level and journal with

```sh
sudo systemctl restart lanhibp
sudo /usr/local/bin/lanhibp --status
sudo journalctl -u lanhibp -f
```

CLI and API progress remain available at every level. At `none`, systemd can
still report unit starts, stops and failures. If the configuration cannot
be read, LANHIBP can report the error before the setting takes effect.

On each start or restart, LANHIBP logs the version and active level together
at information priority. For example, with the default setting you’ll see

```text
lanhibp starting version=1.24.0 log_level=info
```

At `debug` the line ends in `log_level=debug`. The `warn`, `error` and `none`
settings suppress this message. You can still check the level with `--status`.

### Connection logging

Set `"log_level": "debug"` and restart the service to trace the HTTPS API
and the temporary HTTP-01 listener. Follow their entries with

```sh
sudo journalctl -u lanhibp -f -o cat --grep='connection='
```

Each accepted TCP connection gets an ID local to that listener. Each
handled request has its own result, including requests sharing a connection
via keep-alive or HTTP/2. For example,

```text
listener=api connection=12 source_ip=192.0.2.5 method=- endpoint=- status=- outcome=accepted
listener=api connection=12 source_ip=192.0.2.5 method=POST endpoint=/v1/check status=200 outcome=no_match
listener=api connection=13 source_ip=2001:db8::7 method=GET endpoint=/v1/status status=403 outcome=forbidden
```

`accepted` means the TCP connection reached LANHIBP. The application checks
access later. Before a request reaches the handler, unavailable fields
show `-`. A failed handshake produces `tls_handshake_failed`. A connection
that closes without reaching a handler produces `closed_before_request`,
including malformed HTTP rejected by Go. LANHIBP cannot observe attempts
blocked by the firewall or dropped before TCP acceptance.

The source IP comes from the socket. Logs exclude hashes, request and
response bodies, headers, query strings and challenge tokens. Unrecognised
paths appear as `unknown` and nonstandard methods as `other`. A positive
filter result appears as `positive_match`. Restrict journal access because
these records associate client IPs with lookup outcomes. Debug traffic
can be high and journald may rate-limit or expire entries.

## Monitor progress

Set `"log_level": "debug"` and restart LANHIBP to send detailed startup
scan, initial download and refresh progress to the systemd journal.
LANHIBP leaves any existing `progress.log` and `progress.log.1` untouched.
Journald controls retention of new entries. The startup version appears at
`info` and `debug` and is always available from `GET /v1/status`.

Follow progress entries with

```sh
sudo journalctl -u lanhibp -f -o cat --grep='phase=(scan|initial|refresh)'
```

While the startup scan is active, the service writes a `phase=scan`
entry every 300 seconds. It also logs completion for scans shorter than
five minutes. Example after five minutes of verification:

```text
2026-12-26T12:05:00Z phase=scan state=running progress=15000/60000 (25.00%) rate=50.00 files/s eta=15m0s invalid=0
```

The scan rate is the average number of files checked per second since
verification began. Percentage and ETA use the same calculation as
`--status` and `GET /v1/status`. While the service is still listing
files, the log shows `state=listing` and `eta=unknown`. The invalid count
includes unreadable or corrupt entries. To follow scan entries only:

```sh
sudo journalctl -u lanhibp -f -o cat --grep='phase=scan'
```

Example entry during a scheduled refresh with all ranges unchanged:

```text
2026-12-24T12:00:00Z phase=refresh state=running progress=524288/1048576 (50.00%) rate=50.00 ranges/s payload=0.000 MiB/s eta=2h54m46s
```

Both initial and refresh sweeps log at start, every 30 seconds while active,
and on pause, shutdown or completion. Times are UTC. A pause records the
earliest retry time and completion records the next scheduled start. No
periodic entries are written during idle time. Use journalctl -u lanhibp
for error details.

* Progress counts consecutive completed prefixes, including HTTP 304 checks.
  Out-of-order results may cause short stalls followed by jumps.
* Rate is the advance since the last sample divided by elapsed time.
  Payload is the decoded HTTP 200 body volume per second, before filtering.
  HTTP 304 contributes no payload. Network compression and headers are excluded.
* ETA divides the remaining range count by the current rate. It is unknown
  at startup, during pauses and when progress stalls. Restarting or resuming
  resets the rate sample and retains the saved cursor.

## Updates and recovery

systemd creates /var/lib/lanhibp for the unprivileged service. First start
begins a complete sweep. Do not switch clients over until ready is true.
Initial sync and scheduled refreshes each default to eight simultaneous
range requests with an aggregate ceiling of 50 starts per second. HTTP/2
may multiplex requests on one connection. The theoretical minimum for
1,048,576 ranges is about 5 h 50 min per sweep. A short live test rechecked
128 ranges in 2.63 seconds (48.7/s). All returned HTTP 304. Allow extra
time for storage latency, changed filters, bandwidth and retries.
The default schedule waits seven days after completion before starting again.

| JSON setting | Default | Allowed | Scope |
|---|---:|---:|---|
| initial_concurrency | 8 | 1–32 | Simultaneous initial downloads and builds |
| initial_requests_per_second | 50 | 1–100 | Aggregate initial request starts per second |
| refresh_concurrency | 8 | 1–32 | Simultaneous scheduled range checks |
| requests_per_second | 50 | 1–100 | Scheduled refresh request starts per second |
| refresh_days | 7 | 1–365 | Wait after each complete sweep |

Existing settings are honoured. Older installations with requests_per_second
set to 5 will still take at least 58 hours. For the faster refresh, edit
/etc/lanhibp/config.json and change requests_per_second to 50. The new
refresh_concurrency defaults to 8 when omitted. Set it to 1 for serial
updates. Keep the existing initial settings, TLS paths, allowlist and data.
For application upgrades, follow the [production update procedure](UPDATING.md).

[HIBP publishes no fixed
Pwned Passwords rate limit](https://haveibeenpwned.com/API/v3#RateLimiting).
The configured rates are ceilings. Both sweeps automatically share one
adaptive rate. HTTP 429, HTTP 503 or a future Retry-After halves the current
ceiling once per pause, down to one request per second. Simultaneous failures
do not multiply the reduction. Each successful minute after resuming raises
the rate by 10% (rounded down, minimum one request/s) up to 90% of the
rate that triggered backoff. From there it adds one request/s every 30
healthy minutes up to the configured limit. The reduced target survives
restarts. Time spent paused or offline does not count towards recovery.
See /v1/status for effective_limit_rps and journalctl -u lanhibp for changes.
Local validation and storage errors still pause the job without reducing
the target.

Errors pause new requests across all workers with exponential backoff from one minute to 24
hours. In-flight requests finish and the longest Retry-After date or delay
is honoured. The progress cursor advances only over consecutive successes.
Later ranges may be revalidated after a retry or restart. A persistent failure
stops progress at that range. Check the journal and fix the cause.

Ranges are validated, including Content-MD5 when provided. Each filter solves
a banded linear system with 64-bit coefficient bands and 32-bit fingerprints.
The service verifies every inserted key, then atomically replaces that prefix.
ETags and conditional requests avoid rebuilding unchanged filters. Checksums
detect damaged files. Lookups return 503 for a failed read. The next pass
repairs that range. The cursor is checkpointed every 64 ranges, on backoff
and on clean shutdown. A crash may repeat some requests. Keep state.json and
the filters together if moving the service. Stop the service before moving
data. To force a complete recheck, stop it, move state.json aside and start
again. This disables checks until a full sweep completes. For a completely
fresh rebuild move the entire state directory aside while stopped, ensuring
space for both copies. Do not reuse the earlier PHP SQLite files.

## Source build and tests

Use Go 1.24 or newer in the source folder. The release includes source in src/.
On Debian use golang-go and build-essential for race testing.

```sh
go vet ./...
go test ./...
go test -race ./...
CGO_ENABLED=0 go build -trimpath -o lanhibp .
LANHIBP_LOAD=1 go test -count=1 -v -run '^TestLoad$'
LANHIBP_LIVE=1 go test -count=1 -v -run '^TestLive$'
```

The last two optional tests bind a loopback TLS port and download 32 public
prefixes respectively. Both use temporary storage.

To download and then recheck 128 live ranges concurrently in a temporary
directory, run `LANHIBP_PARALLEL_LIVE=1 go test -count=1 -v -run '^TestParallelLive$'`.
