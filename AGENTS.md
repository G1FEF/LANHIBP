# Publishing LANHIBP releases

Keep only the current Debian release archive on the main branch. When publishing
a new version, verify the new archive against dist/ first, then remove older
tracked lanhibp-debian13-X.Y.Z.tar.gz archives in the same release commit.
Update the download link in README.md and preserve all version history entries.
Before pushing, verify that the Git index contains exactly one release archive
and that its version matches ribbon/main.go and dist/VERSION_HISTORY.md.
