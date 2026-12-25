# What a Report Holds

> [!IMPORTANT]
> Ichnos is not released yet, and no command writes a report yet. This page describes schema version 1, which may change before the first release.

A report is the result of comparing a pull request's build with its base build: which steps missed the cache, and why. Ichnos makes it from two [snapshots](snapshot.md), so it holds no credential that redaction finds.

The Go types are in [`pkg/report`](../pkg/report). The design is in [proposal 002](proposals/002-ichnos-architecture.md#explanation-algorithm).

## Fields

Every field is always written, except a change's `name`. A list with nothing in it is `[]`.

| Field | Holds |
|---|---|
| `schemaVersion` | The version of this format, 1. |
| `status` | `compared`, or why the builds could not be compared. Check it first: only with `compared` does an empty `misses` mean that nothing missed. |
| `baseProvenance`, `prProvenance` | Whether each record's provenance, which holds the step definitions, was read: `read`, or `missing`, `unsupported` or `no-steps`, as in a [snapshot](snapshot.md#contents). |
| `cache` | Whether the pull request's build received a cache: its `state`, the type of each of its `imports` (`local`, `registry`, `gha`, `s3`, `azblob` or `unknown`), how many failed (`failedImports`), whether the build was asked not to use the cache (`noCache`, or `noCacheStages` for some stages), and how long at least one import or export was running (`importMillis`, `exportMillis`). |
| `platforms[]` | For each platform that both builds have: `platform`, how many steps hit (`hits`), and `misses[]` in Dockerfile order. |
| `platforms[].misses[]` | The `step`, its `cause`, the miss it `follows`, the `changes[]` that the records show, the `possible[]` causes when the cause is `unknown`, and how long the step ran (`millis`). |
| `platforms[].misses[].changes[]` | The `kind` of change, the variable's `name` for `environment`, and the `step` that changed, which can come before the step that missed. |
| `notCompared[]` | The platforms that only one of the builds has. |

- A `step` has its Dockerfile `text`, after redaction, and its `lines` (`start` and `end`, from 1). They are from the pull request's Dockerfile, except in a `removed` change, where they are from the base build's.
- `follows` is an index in `misses`, from 0, of the first miss that the step descends from. It is -1 unless the cause is `earlier-miss`.
- `millis` is 0 when the record does not say how long a step ran. Steps can run at the same time, and platforms can share a step, which is then a miss of each, so a sum can be longer than the build.
- A step that BuildKit reported nothing about is neither a hit nor a miss.
- `COPY --link` is two steps, a copy and a link, with the same text and lines. One can hit when the other misses.
- `FROM` lines are never in `misses`, because BuildKit never reports a cache hit for one.

## Values

`status`:

| Value | Meaning |
|---|---|
| `compared` | The builds were compared. |
| `base-no-steps`, `pr-no-steps` | Ichnos read no step definitions from the record of that build. `baseProvenance` or `prProvenance` says why: a failed build has none, and an older provenance format is not supported. |
| `fingerprint-versions-differ` | Different versions of Ichnos made the two snapshots. |
| `no-common-platform` | The builds have no target platform in common. |

`cache.state`:

| Value | Meaning |
|---|---|
| `used` | At least one step used the cache. |
| `no-import` | No step did, and the record shows no import. An empty local cache looks the same. |
| `all-imports-failed` | No step did, and every import reported an error. |
| `not-used` | No step did, although an import worked. |

`cause`:

| Value | Meaning |
|---|---|
| `input-changed` | An input of the step changed, or one of a step before it. `changes` says which. |
| `earlier-miss` | The step descends from another miss, whatever caused that one. `follows` names the first such miss. The step can have `changes` of its own. |
| `no-cache` | The build was asked not to use the cache. |
| `evicted` | The step was in the cache, but its result could not be loaded. |
| `no-cache-import` | The build imported no cache. |
| `cache-import-failed` | Every cache import failed. |
| `cache-not-used` | A cache was imported, and no step used it. |
| `incomplete-cache` | Nothing about the step changed, and the cache did not hold it. |
| `unknown` | The records hold too little to tell. `possible` lists what is left. |

`changes[].kind`:

| Value | Meaning |
|---|---|
| `instruction` | The line has other text. |
| `added`, `removed`, `moved` | The line is new, is gone or is in another place. |
| `base-image` | A `FROM` line loads another image, which can happen when the line itself is the same. |
| `environment` | An environment variable was added, removed or given another value. |
| `remote-source` | The content of a remote `ADD` or a Git source changed. |
| `other-field` | Another field changed, such as the user or a mount. A snapshot does not say which. |

`possible[]`:

| Value | Meaning |
|---|---|
| `source-content` | A file that the step copies or mounts may have changed. |
| `ignore-patterns` | The `.dockerignore` patterns changed, which may change what the step copies. |
| `remote-source` | The content of a remote `ADD` or a Git source may have changed. |
| `no-cache-filter` | A `--no-cache-filter` may cover the step. |
| `withheld-input` | Redaction removed an input of the step, which may have changed. |
| `incomplete-cache` | The cache may not have held the step. |

## What a Report Cannot Say

- Two build records do not hold the content of the files that a build copied. When a `COPY` misses and its definition is the same in both builds, the cause is `unknown`.
- When a step's environment gained or lost a variable, the report names the variable, and cannot say whether another field of the same step changed too.

## Untrusted Text

`step.text`, `platform`, `notCompared`, `noCacheStages` and a change's `name` come from build records, which the author of a pull request controls. Anything that shows them must escape them for where they go.

## Versions

`schemaVersion` changes with any change to the JSON shape: a field added, removed, renamed or retyped, or a new enum value. There is no JSON Schema for the report yet, so a report has no `$schema` field.
