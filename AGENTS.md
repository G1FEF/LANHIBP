# Preparing LANHIBP releases

Keep changes local until the user explicitly requests publication. This
supersedes all previous standing permission to publish automatically.
Do not push commits, tags, archives or releases to GitHub or deploy to a
server without an explicit request for that action. A request to change,
test or build the app does not authorise publication.

For application changes, prepare and verify the release locally.

1. Increment the version in `ribbon/main.go` using the major.minor.bugfixes
   rules in `ribbon/VERSION_HISTORY.md`.
2. Add a dated entry to the top of the version history describing the changes
   and any upgrade steps. Update affected documentation and examples.
3. Run the tests, build the Debian 13 AMD64 and ARM64 executables, refresh
   `dist/` and its checksums, and create the versioned release archive.
4. Verify the package against `dist/`. Update the download link in README.md
   and preserve all version history entries. Stop before publishing.

## When the user explicitly requests publication

Keep only the current Debian release archive on the main branch. After
verifying the new archive, remove older tracked lanhibp-debian13-X.Y.Z.tar.gz
archives in the same release commit. Verify the Git index contains exactly
one release archive and its version matches ribbon/main.go and
dist/VERSION_HISTORY.md. Commit the application changes, documentation
and release artifacts together. Push to origin/main on G1FEF/LANHIBP and
verify the remote commit matches the local release commit.
