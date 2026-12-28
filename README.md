# LAN HIBP Ribbon service

[Version history](ribbon/VERSION_HISTORY.md) · [Production update procedure](ribbon/UPDATING.md)

The Go service mirrors HIBP Pwned Passwords and provides a private HTTPS API.

- [Install from GitHub on Debian 13](ribbon/README.md#install-from-github)
- [Upgrade an existing installation](ribbon/UPDATING.md#upgrade-from-github)
- [Move from 1.4.0 or earlier](ribbon/UPDATING.md#first-upgrade-from-140-or-earlier)
- [API reference and Laravel client integration](ribbon/API.md)
- [Debian 13 release 1.22.0 for AMD64 and ARM64](lanhibp-debian13-1.22.0.tar.gz)

## Production commands

Run these on the Debian VM. From 1.6.0, --check-upgrade works without root or a running service. Use root for --upgrade, --status and --update. The upgrade command requires 1.5.0
or newer and restarts the service only when a newer build is installed.

```sh
/usr/local/bin/lanhibp --help     # List commands, options and default paths
/usr/local/bin/lanhibp --version  # Installed application
/usr/local/bin/lanhibp --status   # Startup scan and download progress
/usr/local/bin/lanhibp --update   # Refresh the password database
/usr/local/bin/lanhibp --check-upgrade  # Check GitHub without installing
/usr/local/bin/lanhibp --upgrade  # Upgrade the application from GitHub
```

The default database directory is `/var/lib/lanhibp`. See [database storage](ribbon/README.md#database-storage) and [filter width settings](ribbon/README.md#choose-the-filter-width) for details.

Run `go test ./...` from `ribbon/`. The `dist/` directory contains the unpacked release.
