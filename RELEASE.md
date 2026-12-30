# Making a release

1. Put the new version and what changed at the top of `CHANGELOG.md`. The builds take their version from there. Set `toolchain` in `go.mod` to the newest
   Go, which the builds then use; they stop if it has known flaws. Merge, and wait for
   the checks: a branch named `try/…` builds every download and tries it on a fresh computer.
2. Tag it: `git tag v0.1.0 && git push origin v0.1.0`. GitHub builds and tries the Windows and Linux downloads and makes a
   **draft** release. Nobody else sees a draft.
3. On a Mac with the Developer ID certificate: `tools/release/mac.sh --attach`. It signs, has Apple check, and adds the Mac
   download.
4. `gh workflow run try-mac.yml -f version=0.1.0` tries that file on a fresh Mac.
5. Try the installers yourself, then publish the draft on GitHub. Leave "pre-release" off, or the *latest* link skips it.

A tag is never used twice: after a mistake, raise the version.
