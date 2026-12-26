# Publishing LANHIBP releases

The user authorises the full release workflow for every application change.
Complete it without asking for confirmation to build, commit or push, unless
the user explicitly requests otherwise for that change.

1. Increment the version in `ribbon/main.go` using the major.minor.bugfixes
   rules in `ribbon/VERSION_HISTORY.md`.
2. Add a dated entry to the top of the version history describing the changes
   and any upgrade steps. Update affected documentation and examples.
3. Run the tests, build the Debian 13 AMD64 and ARM64 executables, refresh
   `dist/` and its checksums, and create the versioned release archive.
4. Verify the package and apply the archive cleanup rules below.
5. Commit the application changes, documentation and release artifacts together.
   Push to `origin/main` on `G1FEF/LANHIBP` without a separate approval request.
   Verify that the remote commit matches the local release commit.

Keep only the current Debian release archive on the main branch. When publishing
a new version, verify the new archive against dist/ first, then remove older
tracked lanhibp-debian13-X.Y.Z.tar.gz archives in the same release commit.
Update the download link in README.md and preserve all version history entries.
Before pushing, verify that the Git index contains exactly one release archive
and that its version matches ribbon/main.go and dist/VERSION_HISTORY.md.
