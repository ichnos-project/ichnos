# Vision, Scope and Decisions

This page says what Ichnos is for, what it leaves out, and which decisions shaped it, with the reason for each. The [roadmap](../ROADMAP.md) has the release plan, and [proposal 002](proposals/002-ichnos-architecture.md) has the full design. If this page disagrees with either, they win, and this page needs a fix.

## Vision

Every team that builds containers in CI should know why a build was slow, without reading BuildKit logs by hand. Ichnos aims to be the open, CI-agnostic way to explain container build cache behavior, with explanations backed by evidence.

It is for developers whose pull request slowed the build, reviewers who want to see that on the pull request, and platform engineers who look after CI caches.

## Scope

| In scope | Out of scope |
|---|---|
| Name the first unexpected cache miss and the input that changed, with evidence and a confidence level | Image size, package and vulnerability comparison, which Docker Scout covers |
| Say whether the pull request build received the base branch's cache, and if not, why | Layer efficiency, which dive covers |
| Audit the cache setup with rules that fire only on evidence | Dockerfile style linting, which hadolint and Docker build checks cover |
| Report the minutes lost to misses, cache import and cache export | AI-generated explanations |
| Run safely on pull requests from forks | A hosted dashboard or a cache service |
| Work with any CI system | Opening fix pull requests, at least until v1.0 |

## Decisions

A date is when the decision was made or first written down. To change a decision, edit its row in the pull request that changes it, with the new date and reason. Git keeps the old one.

### Product

| Date | Decision | Why | Instead of |
|---|---|---|---|
| 2026-10-28 | Explain the first unexpected miss, and fold the misses that follow from it into one line | One cause usually explains the rest, and mature build systems start from the first miss too | Listing every miss, or only hit rates and timings |
| 2026-10-28 | Report `unknown` when the evidence is not enough | A wrong explanation costs more trust than a missing one | Guessing the likeliest cause |
| 2026-10-28 | Read the build records that BuildKit already keeps | Users change nothing about their builds | A build wrapper or a patched builder |
| 2026-10-28 | Never fail a build by default; gates are opt-in | A tool that explains builds should not break them | Failing on a miss |
| 2026-10-28 | Start with an offline `ichnos compare` in v0.1, and add the GitHub Action in v0.2 | The explanation has to be right before it is posted on pull requests | Starting with the integration |

### Design

| Date | Decision | Why | Instead of |
|---|---|---|---|
| 2026-10-28 | Compare snapshots, Ichnos's own format, never build records | BuildKit's record format is undocumented, so only the collector should depend on it | Reading records in every package |
| 2026-10-28 | One Go binary, a small public API in `pkg/` and everything else in `internal/` | Less surface to keep stable | A public engine |
| 2026-11-02 | Compare step definitions ([#10](https://github.com/ichnos-project/ichnos/pull/10)) | The scenario lab showed that a step's digest changes on every build, even when nothing else does | Comparing digests, line numbers or step names |
| 2026-11-02 | Align steps by Dockerfile text, with unique lines as anchors | It handles added, removed and moved lines, and stays `n log n` | Comparing every pair of steps |
| 2026-11-02 | Add the `evicted` cause ([#14](https://github.com/ichnos-project/ichnos/pull/14)) | A record keeps the error from a lost cache blob, so there is evidence for it | Reporting that step as a hit |
| 2026-11-04 | Require Go 1.27, for `encoding/json/jsontext` ([#26](https://github.com/ichnos-project/ichnos/pull/26)) | Decoding step definitions into maps took about 70 times their size in memory | Decoding into `map[string]any` |
| 2026-11-06 | Keep the cached flag, times and kind on vertices, not steps ([#37](https://github.com/ichnos-project/ichnos/pull/37)) | A record without provenance has vertices but no steps | Copying them onto each step |
| 2026-12-28 | Name changed files from a Git diff in v0.1, with `ichnos compare --repo` ([#21](https://github.com/ichnos-project/ichnos/issues/21)) | A build record holds no hash of a copied file but usually holds the commit, and a miss on a `COPY` is the one that most needs a cause | Waiting for the GitHub Action in v0.2 |
| 2026-12-28 | Match `.dockerignore` with `moby/patternmatcher`, which BuildKit uses ([#21](https://github.com/ichnos-project/ichnos/issues/21)) | Rules of our own could drift from BuildKit's and name a wrong file | Writing a matcher |
| 2026-12-29 | Find the target platform elsewhere in a record whose provenance does not name it | BuildKit names it only since v0.34.0, and a pull request is often compared with a build from before an upgrade | Requiring v0.34.0 |

### Security

| Date | Decision | Why | Instead of |
|---|---|---|---|
| 2026-10-28 | Analyze in an untrusted job, and comment from a separate job that never runs pull request code | Code from a fork must never reach a token that can write | One workflow, or `pull_request_target` |
| 2026-10-28 | Only pushes to the default branch write baselines | A pull request must not replace the build it is compared against | Saving a baseline from any build |
| 2026-11-02 | Remove the CI event payload from lab records ([#12](https://github.com/ichnos-project/ichnos/pull/12)) | It can hold the pusher's email address | Loosening the check that found it |
| 2026-11-04 | Redact before anything is stored or hashed, and withhold a value when unsure ([#26](https://github.com/ichnos-project/ichnos/pull/26)) | Build records can hold credentials, and Ichnos posts on public pull requests | Redacting only what is shown |
| 2026-11-06 | Remove 8-byte fragments of a known credential too, and accept the extra redaction ([#37](https://github.com/ichnos-project/ichnos/pull/37)) | A Dockerfile can cut a credential into parts, and a leak is worse than a withheld step | Removing only whole values |
| 2026-11-06 | Report a step with a withheld input as unknown, never as changed ([#37](https://github.com/ichnos-project/ichnos/pull/37)) | Ichnos cannot tell whether a removed value changed | Counting it as a change |
| 2026-12-25 | Release with GoReleaser from a maintainer's signed tag, and publish through a draft after an approval, with the signing key pinned in the workflow | A published release cannot be changed, and GitHub marks a tag as verified for any user's own key | A release bot, whose tags do not start a workflow without a personal access token, or trusting GitHub's verified mark |
| 2026-12-25 | Keep each version's changes in its GitHub release notes only, with `CHANGELOG.md` pointing to them | The release workflow writes the notes from pull request titles, and a second copy would need a pull request for every release | A generated `CHANGELOG.md` |

### Contracts

| Date | Decision | Why | Instead of |
|---|---|---|---|
| 2026-10-28 | Version the configuration, snapshot and report formats separately | They change for different reasons | One version for all three |
| 2026-10-28 | Readers accept the current and the previous snapshot version | Baselines outlive the release that wrote them | The current version only |
| 2026-11-03 | An audit rule can be renamed if its old ID stays as an alias ([#23](https://github.com/ichnos-project/ichnos/pull/23)) | A poor name can be fixed without breaking anyone's configuration | Never renaming a rule |
| 2026-11-06 | Any change to the snapshot's JSON shape bumps `schemaVersion` ([#37](https://github.com/ichnos-project/ichnos/pull/37)) | Stored files are decoded strictly, so even an added field breaks an older reader | Bumping it only for removed or retyped fields |
| 2026-12-25 | The JSON report lists every miss, and links each one that follows from another to the first. What a person reads still folds them | A tool that reads the JSON can count and time every miss | Folding them in the JSON too |
| 2026-12-25 | An `unknown` cause comes with the causes that are left | Two build records do not hold what a copied file contained, so `ichnos compare` often cannot decide | A bare `unknown`, or a guess |
| 2026-12-25 | Name a cause only when the two records rule out every other one. Otherwise the cause is `unknown`, and the changes found are still listed | A wrong cause sends people after the wrong fix, and costs more trust than `unknown` | Naming the likeliest cause |
| 2026-12-27 | Start the deprecation policy for fields and flags with v1.0 | Until then a minor release may break a format, and the two rules contradicted each other | Deprecating fields before v1.0 too |
| 2026-12-27 | Keep the value of `GPG_KEY` and `GPG_KEYS` when it is nothing but public key fingerprints in upper case | The official Python and PHP images set them, so every `RUN` step on those images was withheld and its miss `unknown` | Withholding every name that looks like a credential |
| 2026-12-27 | Keep a few more harmless values that look like credentials: `OTP_VERSION`, key IDs after `--recv-keys` in any command, and exact forms of `date -u` and `$(id -u):$(id -g)` | The official Erlang images set `OTP_VERSION`, and the others are common in `RUN` steps, whose misses were `unknown` | Reading the shell's quoting to keep more forms, where a mistake shows a password |

### Project

| Date | Decision | Why | Instead of |
|---|---|---|---|
| 2026-10-31 | Prefer the standard library, and approve each new dependency | Every dependency is code the project must keep secure | Adding modules for convenience |
| 2026-11-01 | Keep governance sized for one maintainer ([#2](https://github.com/ichnos-project/ichnos/pull/2)) | Rules for a council that does not exist would be untrue | The CNCF council template, until a second maintainer joins |
| 2026-11-01 | Prove cache behavior in a scenario lab before relying on it ([#8](https://github.com/ichnos-project/ichnos/pull/8)) | BuildKit's formats are undocumented, and the lab has already disproved one design rule | Trusting documentation or memory |
| 2026-11-02 | Ask for no AI disclosure in pull requests ([#15](https://github.com/ichnos-project/ichnos/pull/15)) | AI tools help with most changes here, and the author is responsible either way | A disclosure section |
| 2026-12-25 | Match the plan to the size of the change | A one-line fix does not need a design document | The full plan for every change |
| 2026-12-25 | Review once, except for secrets and untrusted input, and leave nits to the maintainer | Reviewers asked for problems always find some, and fixing all of them adds needless code | Repeating the review until it finds nothing |
| 2026-12-25 | Block agents from commands that discard work | Files that git does not track cannot be recovered | Relying on written instructions |
| 2026-12-27 | Run `govulncheck` on every pull request, at an exact version set in the Makefile | The conventions require a clean result, and nothing checked it. A new advisory can fail a pull request that did not cause it | Adding it to `go.mod` |

## Open Questions

Proposal 002 lists the [open design questions](proposals/002-ichnos-architecture.md#impacts--key-questions), such as how often BuildKit's record format will change.
