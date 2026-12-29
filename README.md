<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/banner-dark.svg">
    <img alt="Ichnos: explains why your container build cache missed, on every pull request" src="docs/images/banner-light.svg" width="100%">
  </picture>
</p>

<p align="center">
  <a href="https://github.com/ichnos-project/ichnos/releases/latest"><img alt="Latest release" src="https://img.shields.io/github/v/release/ichnos-project/ichnos"></a>
  <a href="https://github.com/ichnos-project/ichnos/actions/workflows/lint.yml?query=branch%3Amain"><img alt="CI" src="https://img.shields.io/github/actions/workflow/status/ichnos-project/ichnos/lint.yml?branch=main&amp;label=ci"></a>
  <a href="https://www.bestpractices.dev/projects/18967"><img alt="OpenSSF Best Practices" src="https://www.bestpractices.dev/projects/18967/badge"></a>
  <a href="LICENSE"><img alt="License: Apache-2.0" src="https://img.shields.io/badge/license-Apache--2.0-blue"></a>
</p>

# Ichnos

Ichnos is a command-line tool that explains why a container build missed its cache. It compares a pull request's BuildKit build with a build of its base branch, finds the first step that missed the cache, and names what changed when the build records show it: the instruction, an environment variable or the base image. Given a clone of the repository, it also names the changed files. It also reports how long the steps that missed ran. Checking the cache setup and a CI integration are planned.

> [!IMPORTANT]
> Ichnos is in early development. Until v1.0, a minor release can change its flags and formats. See the [roadmap](ROADMAP.md).

## Why Ichnos?

- Docker's build summary and hosted builders report cache hit rates and timings, but not why a step missed the cache. Build systems such as Gradle Develocity and BuildBuddy explain cache misses by comparing two builds; Ichnos brings that to container builds.
- With `--repo`, Ichnos uses the Git diff between the two built commits to name the changed files behind a `COPY` miss, after `.dockerignore` for a local build context. BuildKit applies no `.dockerignore` to a Git context.
- Every explanation rests on evidence in the build records or in Git. Confidence levels are planned. When the evidence is not enough, Ichnos reports "unknown" rather than guessing.
- Ichnos needs no changes to your build. It reads the build records BuildKit already keeps, which `docker/build-push-action` uploads by default.
- The planned CI integration is safe on pull requests from forks: the job that comments never runs pull request code, and the jobs that run pull request code never get a write token.

## Getting Started

Download the archive for your system from the [releases page](https://github.com/ichnos-project/ichnos/releases), [verify it](RELEASES.md#verifying-a-release) and unpack it. Or run `make build` in a clone of this repository, with the Go version in [`go.mod`](go.mod) or a later one, which writes `bin/ichnos`. Put the program in a directory on your `PATH`.

On macOS, unpack the archive in a terminal, for example with `tar -xzf ichnos_0.1.0_darwin_arm64.tar.gz`. The program is not notarized by Apple, so macOS blocks it when you download the archive with a browser and unpack it in Finder.

Then give it the build records of two builds, one of the base branch and one of the pull request:

```console
$ ichnos compare main.dockerbuild pr.dockerbuild
```

In a clone of the repository that was built, add `--repo .` before the two records. Ichnos can then [name the files](docs/report.md#changed-files) that made a `COPY` miss.

On GitHub.com, `docker/build-push-action` uploads such a record with each build by default: see [how to download it](docs/github-actions.md#compare-two-builds-by-hand). For a local build, `docker buildx history export -o pr.dockerbuild` writes the record of the last one. The report explains the first step that missed the cache, and says how many later ones missed because of it. With `-f json`, it lists every miss. When the two records do not show the cause, it says so and lists what is left to check.

The builds must run on BuildKit v0.28.0 or later: older versions record their steps in a format that Ichnos does not read. `docker buildx inspect` shows the version of your builder. Docker's built-in builder can be older, and `docker buildx create --use` starts a current one.

- [What a report holds](docs/report.md)
- [What a snapshot holds](docs/snapshot.md)
- [Using Ichnos with GitHub Actions](docs/github-actions.md), by hand now and in a workflow later
- [Cache setup audit rules](docs/audit-rules.md), which are planned

## How It Works

Ichnos reads the build record BuildKit keeps for every build and removes the credentials it [recognizes](docs/snapshot.md#what-redaction-removes). It matches each step with the same step in the base branch's build, by its Dockerfile instruction, and finds the first step that missed the cache. It reports the result as Markdown or JSON. A cache miss never makes it fail. Later releases will also check the cache setup against rules that fire only on evidence, and report as a pull request comment, SARIF or OpenTelemetry data.

An example of the planned pull request comment:

> ### Docker build: 6 of 14 steps re-ran (main: all 14 cached) · about +3m 12s
>
> | Step | Dockerfile | main | this PR | Time |
> |---|---|---|---|---|
> | 9 `COPY . .` | line 12 | cached | **ran** | +0.4s |
> | 10 `RUN npm ci` | line 13 | cached | **ran** | +2m 41s |
> | 4 more steps re-ran because step 9 changed | | | | +31s |
>
> **First miss: step 9 `COPY . .`** (expected): `src/server.ts` changed in this pull request.<br>
> **What it cost:** every later step re-ran, including `RUN npm ci` (2m 41s), which does not read `src/`.<br>
> **Suggestion:** copy `package.json` and `package-lock.json` and run `npm ci` before `COPY . .`.

## Roadmap

The [roadmap](ROADMAP.md) lists the planned releases, from an offline compare in v0.1 to stable configuration and report schemas in v1.0. The changes in each version are in its [release notes](https://github.com/ichnos-project/ichnos/releases), and the release process is described in [RELEASES.md](RELEASES.md).

## Community

- Ask questions and share ideas in [GitHub Discussions](https://github.com/ichnos-project/ichnos/discussions).
- Report bugs and request features in [GitHub Issues](https://github.com/ichnos-project/ichnos/issues).
- The project is run as described in [GOVERNANCE.md](GOVERNANCE.md); the maintainers are listed in [MAINTAINERS.md](MAINTAINERS.md).
- If you use Ichnos, please add your organization to [ADOPTERS.md](ADOPTERS.md).

## Contributing

Our project welcomes contributions from any member of our community. To get started contributing, please see our [Contributor Guide](CONTRIBUTING.md).

## Security

To report a vulnerability, please follow our [Security Policy](SECURITY.md). Do not open a public issue.

## License

This project is licensed under the [Apache License 2.0](LICENSE).

## Code of Conduct

We follow the [CNCF Code of Conduct](CODE_OF_CONDUCT.md).
