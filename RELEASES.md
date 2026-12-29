# Release Process

This document describes the release process for Ichnos.

## Release Cadence

Ichnos follows a feature-based release cadence. Until v1.0, a minor release is made when a [roadmap](ROADMAP.md) milestone is complete, approximately every 2 to 3 months. Patch releases are made as needed.

## Versioning

Ichnos follows [Semantic Versioning](https://semver.org/):

* **Major (X.0.0):** Incompatible API changes
* **Minor (x.Y.0):** New functionality, backwards compatible
* **Patch (x.y.Z):** Bug fixes, backwards compatible

The CLI, the configuration file, the snapshot and report formats and the audit rule IDs are the project's API. Until v1.0, a minor release may include breaking changes, and each one is listed in the release notes.

### Deprecation Policy

The first two rules start with v1.0. Until then, a minor release may remove a field or a flag without deprecating it first. The rule about audit rule IDs always applies.

* A deprecated configuration or report field produces a warning, and is removed no earlier than two minor releases or six months later, whichever is later.
* A deprecated CLI flag remains for at least two minor releases.
* Audit rule IDs are never reused, and a renamed rule keeps its old ID as an alias.

## Release Types

| Type | Description | Example |
| ---- | ----------- | ------- |
| Stable | Production-ready releases | v1.2.0 |
| Pre-release | Release candidates and betas | v1.3.0-rc.1 |
| Security | Patches for security vulnerabilities | v1.2.1 |

## Branch Strategy

* `main` - Development branch for the next release
* `release-x.y` - Maintenance branches for supported releases

## Supported Versions

Until v1.0, Ichnos maintains support for the most recent minor release only. The support policy for v1.0 and later will be published here before v1.0.

| Version | Status |
| ------- | ------ |
| Latest release | Active |

## Release Artifacts

Each release includes:

* Binary archives for linux/amd64, linux/arm64, darwin/amd64, darwin/arm64, windows/amd64 and windows/arm64: `zip` for Windows, `tar.gz` for the others
* A Software Bill of Materials (SBOM) in SPDX format for each archive
* `checksums.txt`, with the SHA-256 checksum of every archive and SBOM
* `checksums.txt.sigstore.json`, a [Sigstore](https://www.sigstore.dev/) signature of `checksums.txt`
* SLSA build provenance for every archive and SBOM, stored as a GitHub artifact attestation
* Source code archives (tar.gz, zip), which GitHub generates and the checksums do not cover

Releases are published as immutable GitHub releases. Container images are not published yet: they are planned for v0.2, with the GitHub Action.

### Verifying a Release

Check that the release workflow built an archive from the tag, for example v0.1.0:

```sh
gh attestation verify ichnos_0.1.0_linux_amd64.tar.gz \
  --repo ichnos-project/ichnos \
  --signer-workflow ichnos-project/ichnos/.github/workflows/release.yml \
  --source-ref refs/tags/v0.1.0
```

Or check the signature of the checksums, then the archive:

```sh
cosign verify-blob checksums.txt \
  --bundle checksums.txt.sigstore.json \
  --certificate-identity https://github.com/ichnos-project/ichnos/.github/workflows/release.yml@refs/tags/v0.1.0 \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com &&
  grep ' ichnos_0.1.0_linux_amd64.tar.gz$' checksums.txt | sha256sum -c -
```

## Creating a Release

1. A maintainer signs an annotated tag on a commit of `main` and pushes it: `git tag -s v0.1.0-rc.1 -m v0.1.0-rc.1`, then `git push origin v0.1.0-rc.1`.
2. The [release workflow](.github/workflows/release.yml) checks that the tag is signed with a maintainer's key and is on `main`, runs the tests, scans for known vulnerabilities and builds the command.
3. A maintainer approves the run in the `release` environment.
4. The workflow builds, signs and attests every artifact, attaches them to a draft release, checks that the draft holds exactly those files and publishes it. The release notes are generated from the Conventional Commit titles of the merged pull requests.
5. A maintainer writes a short summary at the top of the release notes: what users can do now, what they must change when they upgrade, and every fixed vulnerability, with its CVE identifier where one exists. GitHub still allows this [after an immutable release is published](https://docs.github.com/en/code-security/concepts/supply-chain-security/immutable-releases).

If a run fails before it publishes, fix the cause. Re-run it if the tag is still right; otherwise tag the next version. The assets and tag of a published release cannot be changed, and its tag name cannot be used again, even after the release is deleted.

If a run fails while it publishes or after, the error says what to do. When it says to check the release by hand, look at the releases page first:

* If the release is still a draft, re-run the failed job.
* If it is public and marked immutable, download every asset, verify the signature of `checksums.txt` as in [Verifying a Release](#verifying-a-release), and run `sha256sum -c checksums.txt` for the archives and SBOMs. The release must hold no other file than those, `checksums.txt` and `checksums.txt.sigstore.json`, apart from the source code that GitHub adds. When all of this passes, the release is good, and only its summary (step 5) is left to write. A failed download says nothing about the release, so download that asset again. When a signature or checksum of a complete download is wrong, or a file is missing or extra, delete the release and tag the next version.
* If it is public and not marked immutable, delete it, enable release immutability and re-run the failed job.

A tag push runs the `release.yml` of the tagged commit, so the checks in that file cannot stop someone who can push tags. Rulesets that restrict who can create, move and delete `v*` tags, and a required reviewer on the `release` environment, are therefore required. So is release immutability in the repository settings: the workflow can only check it once the release is public.

A new maintainer's signing key is added to the release workflow in a pull request. Tags on a `release-x.y` branch are refused until the workflow allows that branch.

## Release Roles

Release management is handled by the project maintainers.
