# Release process

Loom releases are created from version tags. The release workflow is tag-driven: ordinary pushes and pull requests do not publish binaries.

## Create a release

After the source on `main` is ready for a release, create and push a semantic version tag:

```sh
git switch main
git pull --ff-only
git tag v0.1.0
git push origin v0.1.0
```

Pushing a `v*` tag runs the release workflow. It runs the Go test suite and builds both `loom` and `plugin-demo` with CGO disabled for:

- Linux: amd64, arm64
- macOS: amd64, arm64
- Windows: amd64, arm64

Each archive includes both executables and a SHA-256 checksum file. Once all six platform builds succeed, GitHub creates a release for the tag and attaches the archives.

## Scope and limitations

- This workflow builds and publishes binaries; it does not deploy Loom to a server or publish Go modules.
- The workflow does not create version tags automatically. A maintainer chooses when a version is ready.
- Cross-compilation proves that the commands compile for the target OS/architecture. It does not replace runtime acceptance on each operating system.
- The current CLI may depend on host tools for selected execution modes (for example Docker, Podman, bwrap, or Seatbelt). Those runtime dependencies are not bundled in the archives.
