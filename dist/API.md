# LAN HIBP API v1

Use HTTPS directly to the VM, for example https://hibp.lan.example:8443.
Trust its CA and verify the hostname. TLS 1.2 or newer is required. Access
is by connecting IPv4/IPv6 address only. There is no API key. Requests from
a shared NAT address have the same access. Forwarding headers are ignored.
No CORS or browser client is required. Make calls from application servers.

Responses from the application are JSON with Cache-Control: no-store.
Paths are case-sensitive, with no trailing slash. Send no query parameters.
Do not send plaintext passwords, a database password verifier such as bcrypt,
or a digest in a URL. A full SHA-1 digest is sensitive. Disable body logging,
debug dumps, Telescope and APM request capture for this route on both ends.
This API gives the LAN service more information than HIBP's prefix API.
The service does not persist client queries or forward them upstream.

## POST /v1/check

Set Content-Type to text/plain. Send exactly 40 hexadecimal ASCII characters,
upper or lower case, without quotes, spaces, newline or JSON wrapper.
Compute SHA-1 over the same password bytes used by the application (usually
UTF-8), without trimming, normalization, salt or extra newline. Continue using
your normal strong password storage algorithm separately.

Example using the public test value "password" after initial sync:

```sh
curl -sS -i -H 'Content-Type: text/plain' \
  --data-binary '5baa61e4c9b93f3f0682250b6cf8331b7ee68fd8' \
  https://hibp.lan.example:8443/v1/check
```

HTTP 200 returns one boolean.

```json
{"possibly_pwned":true}
```

* true means a probable match. Reject the proposed password. The expected
  false positive probability for an absent key is 2^-b, where b is the
  width of that prefix (16, 24 or 32 bits, default 32). Results are deterministic for a given
  filter. Repeating the request does not independently verify a match.
* false means absent from the locally indexed range. It says nothing about
  newer leaks or password strength. Every inserted key is verified at build time.
* Any other response, invalid JSON, missing/non-boolean field, timeout or TLS
  failure is an unavailable check. Never convert these to a negative result.
  Suggested client timeouts are one second to connect and three seconds total.
  Both endpoints are read-only. Use bounded retries with backoff for transient
  failures. Do not redirect requests or fall back to sending full hashes elsewhere.

There is no /range route, per-password count, threshold, padding, NTLM or batch lookup.
The service does not impose a 100 requests/s client limit. The configured
rate applies only to the background HIBP downloader.

## GET /v1/status

Send no body. HTTP 200 means the status request succeeded even while downloading.

```json
{
  "version": "1.22.0",
  "log_level": "info",
  "uptime_seconds": 90061,
  "total_lookups": 12500,
  "average_lookups_per_second": 0.1387948168463597,
  "lookups_per_second_60s": 1.25,
  "peak_lookups_per_second": 12,
  "peak_lookups_per_second_at": "2026-12-26T10:15:30.123Z",
  "last_lookup_at": "2026-12-26T10:18:20.456Z",
  "last_positive_match_at": "2026-12-26T10:17:01.123Z",
  "last_lookup_ip": "192.0.2.5",
  "last_positive_match_ip": "2001:db8::1",
  "positive_matches": 342,
  "positive_match_percentage": 2.74,
  "database_size_bytes": 6442450944,
  "total_hashes": 1038090240,
  "database_scanning": false,
  "database_scan_files_processed": 524288,
  "database_scan_files_total": 524288,
  "database_scan_files_per_second": 0,
  "database_scan_percent_complete": 100,
  "database_scan_eta_seconds": 0,
  "invalid_filters": 0,
  "filter_bits": 32,
  "filters_pending_conversion": 0,
  "next_prefix_index": 524288,
  "percent_complete": 50,
  "effective_limit_rps": 50,
  "ranges_per_second": 50,
  "download_mib_per_second": 3.85,
  "eta_seconds": 10486,
  "last_completed": "0001-01-01T00:00:00Z",
  "resume_at": "0001-01-01T00:00:00Z",
  "consecutive_failures": 0,
  "ready": false,
  "total_prefixes": 1048576
}
```

* version is the running service version as a major.minor.bugfixes string. The API path remains /v1. Builds before 1.1.0 omit this field.
* log_level is the active journal level (`none`, `error`, `warn`, `info` or
  `debug`). It defaults to `info`. Configuration edits take effect on restart.
  Versions before 1.22.0 omit this field.
* uptime_seconds is the elapsed time in whole seconds since the service
  process started, including startup and database scanning.
* average_lookups_per_second divides total_lookups by elapsed service time
  in seconds, including fractional seconds and idle time. It resets on
  restart and is zero before the first completed lookup.
* lookups_per_second_60s is the number of completed lookups in the last
  60 seconds divided by 60. During the first minute the divisor is elapsed
  uptime in fractional seconds. The rate is zero before the first lookup
  and after 60 seconds without a completed lookup.
* peak_lookups_per_second is the highest integer count of completed lookups
  in any rolling one-second window since startup. Each completion updates
  the window, excluding lookups exactly one second old. The peak starts at
  zero, survives idle periods and refreshes, and resets on service restart.
* peak_lookups_per_second_at is the UTC timestamp (RFC 3339 with optional
  fractional seconds) of the completion that first set the current peak.
  Ties keep the earlier time. The field is null until the first completed
  lookup after startup.
* last_lookup_at is the completion time of the most recent successful
  POST /v1/check, including negative results.
* last_positive_match_at is the completion time of the most recent check
  that returned possibly_pwned=true. Both timestamps use UTC (RFC 3339
  with optional fractional seconds). Each is null until its first event
  after service startup. Failed requests and refreshes leave both unchanged.
* last_lookup_ip and last_positive_match_ip identify the TCP peers for
  last_lookup_at and last_positive_match_at respectively. Each is null
  until its event occurs after startup, then an IPv4 or IPv6 string without
  a port or zone. IPv4-mapped addresses use dotted IPv4 notation. Forwarding
  headers are ignored. All clients with status access can see these IPs.
* positive_match_percentage is 100 × positive_matches / total_lookups,
  rounded to two decimal places. It is zero before the first completed lookup.
* total_lookups counts completed POST /v1/check decisions since the service
  started. positive_matches counts the subset returning possibly_pwned=true,
  including any filter false positives. Repeated checks count individually.
  Rejected or unavailable checks, status requests and background work do
  not count. Both counters reset on process restart.
* database_size_bytes is the number of bytes allocated to filter files on
  disk, excluding directory metadata, TLS assets, logs and state.
* total_hashes is the number of distinct SHA-1 digests represented by valid
  filters. Each prefix contributes once, even when downloaded repeatedly.
* database_scanning is true while startup verification is in progress.
  Treat sizes and counts as partial until false. invalid_filters counts
  corrupt or unreadable entries, including inaccessible directories.
  Missing ranges that have not been downloaded do not count as invalid.
* database_scan_files_total counts filter files discovered during startup.
  It stays zero during enumeration. database_scan_files_processed counts
  verification attempts, including invalid files. New files downloaded after
  enumeration contribute to the database totals without changing this scan.
* database_scan_files_per_second is the average number of files checked per
  second since verification began. It is recalculated on each status request,
  rounded to two decimal places and zero during listing and after completion.
* database_scan_percent_complete is the processed percentage, truncated
  to two decimals. database_scan_eta_seconds estimates verification time
  left from average files per second, rounded up. It is null during listing
  and before the first file is processed. Once the scan finishes, including
  on an empty database, the percentage is 100 and the ETA is zero. These
  values are independent of download progress and API readiness.
* filter_bits is the configured target. filters_pending_conversion counts
  existing valid filters whose stored width differs from the target.
  Individual prefixes can use different widths during conversion.
* percent_complete is the current sweep percentage, truncated to two decimal
  places. Between completed sweeps it stays at 100 while the cursor is reset.
* effective_limit_rps is the aggregate ceiling for the current or next
  sweep, including adaptive backoff. While paused it shows the rate for
  resumption. Optional adaptive_target_rps and adaptive_guard_rps show
  the saved target and the threshold for slower recovery. A lower configured
  ceiling always wins.
* ranges_per_second counts consecutive prefixes checked per second, including
  unchanged HTTP 304 responses. download_mib_per_second is decoded HTTP 200
  payload throughput, excluding headers. Both use the latest 30-second log
  interval and show zero on startup, during backoff and between sweeps.
* eta_seconds is the remaining range count divided by the latest rate,
  rounded up. It is null until a sample is available, when progress stalls
  or during a retry delay. It is zero after completion until the next sweep.
* ready becomes true after the first successful sweep. It stays true during
  refreshes and outages. It is not a per-file integrity or freshness check.
* next_prefix_index is a zero-based decimal cursor. Divide by total_prefixes
  for progress. It advances only over consecutive completed ranges, so it may jump when a slower request finishes. It resets to zero on completion.
* last_completed is the UTC completion time of the last entire sweep.
* resume_at is the earliest next scheduled sweep or retry time. Both timestamps
  are RFC 3339. Year 0001 means never completed or no scheduled wait respectively.
* Optional retry_until is an upstream retry deadline in UTC. The local --update command honours it even when the next scheduled refresh falls later.
* consecutive_failures resets on the next successful range. Alert on repeated
  failures, stalled cursor during a sweep and stale last_completed. The data
  can remain in service indefinitely during outages. Each prefix was last checked
  at some point during the current or previous sweep.

## Errors

Example body: `{"error":"initial_sync"}`. Protocol errors before the handler,
including TLS failures, may have no JSON body.

| HTTP | error | Client action |
|---|---|---|
| 400 | invalid_sha1 | Check digest length, characters and body format |
| 400 | query_not_allowed | Remove query parameters |
| 403 | forbidden | Check actual source address and allowlist |
| 404 | not_found | Check version and path |
| 405 | method_not_allowed | Use the method in the Allow header |
| 415 | expected_text_plain | Correct Content-Type |
| 503 | initial_sync | Wait for ready before switching applications |
| 503 | range_unavailable | Check disk, permissions and integrity. Next pass fetches damaged or missing ranges unconditionally |

## Laravel integration (tested with a local Laravel 13 vendor tree)

Copy laravel/LanPwnedVerifier.php to app/Services/LanPwnedVerifier.php.
In config/services.php add this entry inside the returned array:

```php
'lanhibp' => ['url' => env('LANHIBP_URL')],
```

Set this in .env, using a hostname in the certificate:

```dotenv
LANHIBP_URL=https://hibp.lan.example:8443
```

Register in App\Providers\AppServiceProvider::register():

```php
$this->app->singleton(
    \Illuminate\Contracts\Validation\UncompromisedVerifier::class,
    \App\Services\LanPwnedVerifier::class
);
```

Rebuild cached configuration and restart long-running workers after deployment.
The existing Password::min(12)->uncompromised() validation rule can remain.
The adapter returns true for an absent digest and false for a probable match.
A nonzero threshold throws LogicException because counts cannot be recovered.
Audit custom clients and direct calls to api.pwnedpasswords.com separately.
For example, search app, config and routes for "uncompromised", "pwnedpasswords"
and "UncompromisedVerifier". Existing login checks may have a different outage
policy. This example blocks password changes with HTTP 503 on service failure.
Review that choice before enabling it on login or other critical paths.

To exercise the adapter with mocked HTTP responses without booting the application:

```sh
php laravel/check.php /path/to/laravel/vendor
```
