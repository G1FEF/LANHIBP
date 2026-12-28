# Updating the production LAN HIBP service

Use this procedure to upgrade the **Go executable** on Debian 13. Regular
HIBP data refreshes run automatically. An application upgrade does not
require deleting the database or starting a new sweep.

These commands assume the standard [systemd installation](README.md#installation).
Run them in the same root Bash session on the VM. Check each step before
continuing. Schedule a short interruption for the restart. Applications
using the supplied Laravel verifier can return HTTP 503 during that interval.

**Compatibility with versions before 1.8.0.** If you have changed filter
width, follow the [conversion instructions](README.md#choose-the-filter-width)
before restoring an older executable. It requires 32-bit filters and a
configuration without the `filter_bits` key.

## Check the installed version

Run `/usr/local/bin/lanhibp --version` even when the service is stopped.
This reports the executable on disk. The running service may still use
a previous build until restarted. Versions before 1.2.0 do not recognise
the flag. Use the binary comparison below for those installations.

## Check GitHub without installing

From version 1.6.0 run the following as a normal user on the VM:

```bash
/usr/local/bin/lanhibp --check-upgrade
```

This compares the invoked executable with the version listed on GitHub
main. It reads only commit metadata and version history. It works with
the service stopped and leaves the installation, database and systemd
untouched. Exit status 0 means the check succeeded, whether or not a newer
version exists. A failed check returns nonzero. Run `--upgrade` separately
when you want to install the latest version.

If you have 1.5.0, first install 1.6.0 using the next section.

## Upgrade from GitHub

**Already running 1.5.0 or later?** Run these commands on the VM as root.
For older versions, use the [one-time manual upgrade](#first-upgrade-from-140-or-earlier)
below. For a new VM, use [Install from GitHub](README.md#install-from-github).

```bash
/usr/local/bin/lanhibp --version
/usr/local/bin/lanhibp --status
/usr/local/bin/lanhibp --upgrade
/usr/local/bin/lanhibp --version
/usr/local/bin/lanhibp --status
systemctl status lanhibp --no-pager
journalctl -u lanhibp -n 30 --no-pager
```

Use `--update` for the HIBP database. **`--upgrade` updates the application.**
It is a manual command. It never runs on a timer. Review the
[release notes on main](https://github.com/G1FEF/LANHIBP/blob/main/dist/VERSION_HISTORY.md)
first, especially for changes requiring migration. The command installs the
latest newer build immediately without prompting. For a custom service data
directory supply the matching `--data /path` to both --upgrade and --status.

- The command queries api.github.com over HTTPS. It pins the first version
  in dist/VERSION_HISTORY.md, dist/SHA256SUMS and the Linux executable
  to one commit on G1FEF/LANHIBP main. It compares numeric version components.
  An equal or older version leaves the executable and service untouched.
- It verifies the selected architecture and checksum before switching files.
  This trusts the repository and its maintainers. The checksum comes from
  the same repository and is not an independent release signature.
  API errors, including GitHub rate limits, stop the upgrade before replacement.
- The executable must be a regular file at /usr/local/bin/lanhibp on the
  standard Debian installation. The upgrade keeps one backup at
  /usr/local/bin/lanhibp.previous and atomically replaces the executable.
  Configuration, systemd files, certificates and filters stay in place.
- It restarts lanhibp.service and waits up to 30 seconds for the expected
  version on the local status socket. On failure it attempts to restore
  and restart the previous version and exits nonzero. Inspect the journal
  if this happens. Verify HTTPS from a client after success. The local
  check does not verify the external network or TLS trust.

For a later problem after a successful upgrade, restore the retained
executable with the following commands as root. Only do this if the old
version can read the current data and configuration.

```bash
binary=/usr/local/bin/lanhibp
test -x "$binary.previous" &&
staged=$(mktemp /usr/local/bin/.lanhibp.XXXXXXXX) &&
install -o root -g root -m 0755 "$binary.previous" "$staged" &&
cmp "$binary.previous" "$staged" &&
mv -fT "$staged" "$binary" &&
systemctl restart lanhibp
systemctl status lanhibp --no-pager
/usr/local/bin/lanhibp --version
```

## First upgrade from 1.4.0 or earlier

The installed 1.4.0 binary cannot recognise --upgrade. Replace it once
using the steps below. These steps also work for a manual upgrade if the
GitHub API is unavailable.

### 1. Verify the release before changing the server

In a root Bash shell choose **one** source. For the current build on GitHub:

```bash
umask 077
apt-get update
apt-get install -y git ca-certificates curl
checkout=$(mktemp -d /root/lanhibp-release.XXXXXXXX)
git clone --depth 1 --branch main https://github.com/G1FEF/LANHIBP.git "$checkout"
release="$checkout/dist"
```

Alternatively, transfer a trusted versioned archive to the VM and extract
it instead of cloning. Substitute your release number if different.

```bash
umask 077
release=$(mktemp -d /root/lanhibp-release.XXXXXXXX)
tar -xzf /root/lanhibp-debian13-1.24.0.tar.gz -C "$release"
```

For either source, continue in the same shell. Stop if any command fails.

```bash
cd "$release"
sha256sum -c SHA256SUMS
head -40 VERSION_HISTORY.md
candidate="$release/lanhibp-linux-$(dpkg --print-architecture)"
binary=/usr/local/bin/lanhibp
test -x "$candidate" && sha256sum "$candidate" "$binary"
systemctl cat lanhibp
systemctl is-active lanhibp
```

Stop if a checksum fails, the architecture is unsupported, or the current
service is unhealthy. Confirm the unit uses the expected executable, config
and data paths. If the two executable hashes match, the installed file is
already current. Check the running process with the command below. If both
match and the release has no other required changes, skip the restart.

```bash
cmp "$candidate" "/proc/$(systemctl show -p MainPID --value lanhibp)/exe" && echo "Running release matches"
```

Read the [version history](VERSION_HISTORY.md) for every intervening
release. This procedure assumes compatible configuration and stored data.
If a later release requires migration, follow its directions and take a
consistent VM snapshot or stopped-service backup before migration.

## 2. Record baseline health and save the current installation

Use the certificate hostname and an address allowed by the ACL. Replace
the example hostname and port. If loopback is excluded, use an allowed
client for the HTTPS checks. Keep certificate verification enabled.

```bash
host=hibp.example.org
port=8443
api="https://$host:$port"
check_api() {
    curl --fail --silent --show-error --max-time 10 \
        --resolve "$host:$port:127.0.0.1" "$api/v1/status"
}
check_api
df -h /usr/local/bin /var/lib/lanhibp /root
df -i /var/lib/lanhibp
backup=$(mktemp -d /root/lanhibp-backup.XXXXXXXX)
echo "Keep this rollback path: $backup"
cp -a "$binary" "$backup/lanhibp"
cp -a /etc/lanhibp "$backup/config"
cp -a /etc/systemd/system/lanhibp.service "$backup/"
if test -d /etc/systemd/system/lanhibp.service.d; then
    cp -a /etc/systemd/system/lanhibp.service.d "$backup/"
fi
cmp "$binary" "$backup/lanhibp" && echo "Backup binary verified"
```

Record the backup path and the existing `ready`, `last_completed` and
`next_prefix_index` values. Keep the backup private because the configuration
directory can contain TLS keys. This is a rollback copy for a binary update.
It excludes the large filter database and managed certificates under
`/var/lib/lanhibp`. Preserve that directory intact, including `state.json`,
the prefix directories and any Let's Encrypt account and certificate files.

The optional `log_level` setting defaults to `info`. Add it only after
upgrading to 1.20.0 or later. Remove it before rolling back to an older
version because older binaries reject unknown configuration keys.

## 3. Stage the executable and restart

If `log_level` is already `debug`, upgrading enables journal entries for
every incoming connection and handled request, including source IPs and
match outcomes. Choose `info` or a quieter level before restarting if you
do not want this information retained.

For 1.24.0 keep the production config, allowlist, service unit and HTTP-01
drop-in as installed. No daemon reload is needed for a binary-only change.
The commands stage the file on the destination filesystem and verify it
before stopping the service. The old service can finish its checkpoint on
shutdown. Run the block only after the preceding checks pass.

```bash
staged=$(mktemp /usr/local/bin/.lanhibp.XXXXXXXX) &&
install -o root -g root -m 0755 "$candidate" "$staged" &&
cmp "$candidate" "$staged" &&
systemctl stop lanhibp &&
mv -fT "$staged" "$binary" &&
systemctl start lanhibp
```

If any command fails, check the service state immediately. If the service
stopped and the replacement failed, use the rollback below.

## 4. Verify before ending maintenance

```bash
/usr/local/bin/lanhibp --version
/usr/local/bin/lanhibp --status
systemctl status lanhibp --no-pager
journalctl -u lanhibp -n 40 --no-pager
cmp "$candidate" "/proc/$(systemctl show -p MainPID --value lanhibp)/exe" && echo "Running release matches"
check_api
```

Check for `"version":"1.24.0"` in the status response. At `info` or `debug`,
the startup journal entry includes `version=1.24.0` and the active `log_level`. Detailed progress now
goes only to the journal at `debug`. Existing progress files are untouched.
To follow progress, set `"log_level": "debug"`, restart the service and run
`sudo journalctl -u lanhibp -f --grep='phase='`.

When rolling back to 1.0.0 use the binary comparison
instead because that version predates these fields.

The local status command requires a running 1.3.0 or newer service.
The HTTPS check also verifies client access and TLS.

Confirm that the unit stays active and the HTTPS status request succeeds.
A previously ready mirror should still report `ready: true`. A first download
can still be incomplete. Check that the cursor advances from the saved
position, or that a future `resume_at` explains the wait. Between sweeps the
cursor resets to zero. The startup entry appears even between sweeps.

Once ready, verify a known public test digest from an allowed client.
The response should be HTTP 200 with `{"possibly_pwned":true}`.

```bash
curl --fail --silent --show-error --max-time 10 \
    --resolve "$host:$port:127.0.0.1" \
    -H 'Content-Type: text/plain' \
    --data-binary '5baa61e4c9b93f3f0682250b6cf8331b7ee68fd8' "$api/v1/check"
```

Also check from an application server using normal DNS without `--resolve`.
Retain the previous binary until the release is accepted.

## 5. Roll back a failed binary update

If startup, TLS or previously working lookups fail after the upgrade, save
the journal output, then restore the verified executable. Use the recorded
backup path if you have opened a new shell. Set `binary=/usr/local/bin/lanhibp`
again in that case. Leave the current filters and checkpoint together.

```bash
journalctl -u lanhibp -n 100 --no-pager > "$backup/failed-update.log"
staged=$(mktemp /usr/local/bin/.lanhibp.XXXXXXXX) &&
install -o root -g root -m 0755 "$backup/lanhibp" "$staged" &&
cmp "$backup/lanhibp" "$staged" &&
systemctl stop lanhibp &&
mv -fT "$staged" "$binary" &&
if systemctl is-failed --quiet lanhibp; then systemctl reset-failed lanhibp; fi &&
systemctl start lanhibp
systemctl status lanhibp --no-pager
cmp "$backup/lanhibp" "/proc/$(systemctl show -p MainPID --value lanhibp)/exe" && echo "Rollback binary matches"
```

Repeat the HTTPS checks in step 4. This binary-only rollback assumes the
unit and configuration were left unchanged. If a release also changed the
unit, restore the matching unit and drop-ins and run `systemctl daemon-reload`
before starting. Follow release-specific rollback instructions for migrations.
