# What a Report Holds

> [!IMPORTANT]
> This page describes schema version 1, which `ichnos compare -f json` writes. Until v1.0, a minor release can change the format, and changes `schemaVersion` with it. The wording of the Markdown report can change in any release, so scripts should read the JSON.

A report is the result of comparing a pull request's build with its base build: which steps missed the cache, and why. Ichnos makes it from two [snapshots](snapshot.md), so it holds no credential that redaction finds.

The Go types are in [`pkg/report`](../pkg/report). The design is in [proposal 002](proposals/002-ichnos-architecture.md#explanation-algorithm).

## Example

This is the whole report on two recorded builds, [`two-cache-imports`](../testdata/buildkit-v0.34.0/two-cache-imports). The pull request added a `COPY` line, which missed the cache because the base build does not have it.

```json
{
  "schemaVersion": 1,
  "status": "compared",
  "baseProvenance": "read",
  "prProvenance": "read",
  "gitDiff": "not-requested",
  "cache": {
    "state": "used",
    "imports": [
      {
        "type": "local"
      },
      {
        "type": "local"
      }
    ],
    "failedImports": 0,
    "noCache": false,
    "noCacheStages": [],
    "importMillis": 8,
    "exportMillis": 0
  },
  "platforms": [
    {
      "platform": "linux/amd64",
      "hits": 5,
      "misses": [
        {
          "step": {
            "text": "COPY extra.txt .",
            "lines": {
              "start": 7,
              "end": 7
            }
          },
          "cause": "input-changed",
          "follows": -1,
          "changes": [
            {
              "kind": "added",
              "step": {
                "text": "COPY extra.txt .",
                "lines": {
                  "start": 7,
                  "end": 7
                }
              }
            }
          ],
          "omittedChanges": 0,
          "possible": [],
          "millis": 10
        }
      ]
    }
  ],
  "notCompared": []
}
```

## Exit Codes

Unless a signal ends it, `ichnos compare` exits with one of these codes:

| Code | Meaning | stdout |
|---|---|---|
| 0 | The builds were compared, whatever missed the cache. | A report with the status `compared`. With `--help`, the help text. |
| 2 | An argument or a flag is wrong. | Empty. |
| 3 | A record or the repository of `--repo` cannot be read, or the builds cannot be compared. | Empty when a record or the repository cannot be read. When the builds cannot be compared, a valid report whose `status` says why. |
| 4 | Any other failure, or the run was interrupted. | Do not use it: it can be empty or cut short. |

## Fields

Every field is always written, except a change's `name`. A list with nothing in it is `[]`.

| Field | Holds |
|---|---|
| `schemaVersion` | The version of this format, 1. |
| `status` | `compared`, or why the builds could not be compared. Check it first: only with `compared` does an empty `misses` mean that nothing missed. |
| `baseProvenance`, `prProvenance` | Whether each record's provenance, which holds the step definitions, was read: `read`, or `missing`, `unsupported` or `no-steps`, as in a [snapshot](snapshot.md#contents). |
| `gitDiff` | Whether Ichnos compared the commits of the two builds, which `--repo` asks for, and if not, why. Only with `compared` does the absence of a `file` change say anything about the copied files. When both builds have the same problem, it names that of the base build. |
| `cache` | Whether the pull request's build received a cache: its `state`, its `imports[]`, each with its `type` (`local`, `registry`, `gha`, `s3`, `azblob` or `unknown`), how many failed (`failedImports`), whether the build was asked not to use the cache (`noCache`, or `noCacheStages` for some stages), and how long at least one import or export was running (`importMillis`, `exportMillis`). |
| `platforms[]` | For each platform that both builds have: `platform`, how many steps hit (`hits`), and `misses[]` in Dockerfile order. |
| `platforms[].misses[]` | The `step`, its `cause`, the miss it `follows`, the `changes[]` that Ichnos found, how many more were found and left out (`omittedChanges`), the `possible[]` causes when the cause is `unknown`, and how long the step ran (`millis`). |
| `platforms[].misses[].changes[]` | The `kind` of change, the `name` of the variable for `environment` or the path of the file for `file`, and the `step` that changed, which can come before the step that missed. |
| `notCompared[]` | Each `platform` that was not compared, and the `reason`. |

- A `step` has its Dockerfile `text`, after redaction, and its `lines` (`start` and `end`, from 1). They are from the pull request's Dockerfile, except in a `removed` change, where they are from the base build's.
- `follows` is an index in `misses`, from 0, of the first miss that the step descends from. It is -1 unless the cause is `earlier-miss`. The step can also descend from a later miss in the list, which the report does not record, so the time of the steps that follow a miss is not always what fixing that miss alone saves.
- `millis` is 0 when the record does not say how long a step ran, or when it ran for less than a millisecond. Steps can run at the same time, and platforms can share a step, which is then a miss of each, so a sum can be longer than the build.
- `importMillis` and `exportMillis` leave out each import or export that the record gives no start for, or no later end. They are 0 when that leaves none, as when the build had none, and when the time is less than a millisecond. So 0 does not show that the build had no import or export.
- `notCompared` is sorted by `platform`. Redaction can leave several platforms with one name: those with the same `reason` too are listed once.
- A step that BuildKit reported nothing about is neither a hit nor a miss.
- `COPY --link` is two steps, a copy and a link, with the same text and lines. One can hit when the other misses.
- A line that only loads a source, such as `FROM`, is never in `misses` or counted in `hits`. A builder that is kept between builds can report such a line as cached, which does not show that any step used the cache.
- `hits` counts the steps that used the cache, and the steps that BuildKit did not need because everything that reads them used it.
- `changes` holds at most 20 changes for each miss, those that explain it first, and about 10,000 for the whole report, but at least one for each miss that has any. `omittedChanges` counts the rest, and is 0 when `changes` is complete.
- Ichnos stops looking when a step has more than 1,000 inputs before it, or when the whole comparison reaches 10 million inputs, 10 million environment variables or 20 million checks of a [changed file](#changed-files). `possible` then holds `not-examined`, and `omittedChanges` does not count what was not looked at. This is the only value that `possible` can hold when the cause is not `unknown`: the cause is still certain, and `changes` may be missing some.
- `text` is one line: continued lines are joined, and comments between them and the body of a here-document are left out. `lines` counts them all.
- `text` holds at most 500 bytes and `name` at most 200, and both hold less when a report has tens of thousands of misses. Each of `noCacheStages` holds at most 200. A shortened one ends in `…`.

## Values

`status`:

| Value | Meaning |
|---|---|
| `compared` | The builds were compared. |
| `base-no-steps`, `pr-no-steps` | Ichnos read no step definitions from the record of that build. `baseProvenance` or `prProvenance` says why: a failed build has none, and an older provenance format is not supported. |
| `fingerprint-versions-differ` | Different versions of Ichnos made the two snapshots. |
| `no-common-platform` | No platform of one build could be paired with one of the other. `notCompared` says why. |

`notCompared[].reason`:

| Value | Meaning |
|---|---|
| `only-in-base`, `only-in-pr` | Only that build's record has steps for the platform. |
| `name-withheld` | Redaction changed the platform's name, or a name in the other build that may be this platform's. The two cannot be matched, even when both builds have the platform. |

`gitDiff`:

| Value | Meaning |
|---|---|
| `compared` | Git listed the files that differ between the two commits. |
| `not-requested` | `--repo` was not given. |
| `base-no-commit`, `pr-no-commit` | The record of that build names no commit, as when its context is not in a Git repository. |
| `base-dirty`, `pr-dirty` | That build ran with changes that were not committed. buildx records this only when `BUILDX_GIT_CHECK_DIRTY` is set. |
| `base-not-found`, `pr-not-found` | The repository does not hold that build's commit, as a shallow clone may not. |
| `too-large` | More than 100,000 files differ, their list is longer than 64 MiB, a path in it is longer than 4,096 bytes, or Git took more than a minute. |

`cache.state`:

| Value | Meaning |
|---|---|
| `used` | At least one step used the cache. A source that the builder kept does not count, and neither does the image of a `# syntax=` line. Without step definitions, the record does not tell these apart, so any cached step counts. |
| `no-import` | No step did, and the record shows no import. An empty local cache looks the same. |
| `all-imports-failed` | No step did, and every import reported an error. |
| `not-used` | No step did, although an import worked. |

`cause`:

| Value | Meaning |
|---|---|
| `input-changed` | An input of the step changed, or one of a step before it, and no step of the base build can have the same cache key. `changes` says which. With a `--no-cache-filter` that may cover the step, the cause is `unknown` instead, because undoing the change may not bring the hit back. |
| `earlier-miss` | The step descends from another miss, whatever caused that one. `follows` names the first such miss. The step can have `changes` of its own. |
| `no-cache` | The build was asked not to use the cache. BuildKit then does not look for a `RUN`, `COPY` or `ADD` step at all, so this is the cause even when `changes` lists something. It still looks for other steps, such as `WORKDIR`. |
| `evicted` | The step was in the cache, but its result could not be loaded. |
| `no-cache-import` | Nothing about the step changed, and the build imported no cache. |
| `cache-import-failed` | Nothing about the step changed, and every cache import failed. |
| `cache-not-used` | Nothing about the step changed. A cache was imported, and no step used it. |
| `incomplete-cache` | Nothing about the step changed, and the cache did not hold it. |
| `unknown` | The records hold too little to tell. `possible` lists what is left, and `changes` can list what differs but is not certain to be the cause. |

`changes[].kind`:

| Value | Meaning |
|---|---|
| `instruction` | The line has other text. When only the directory that it copies from or the source path of a mount differs, that alone does not make the step miss, because BuildKit looks at the content there. |
| `added`, `removed` | Only one of the builds ran the line. The Dockerfiles can still both have it: a build of another target leaves stages out, and BuildKit runs a line that two stages share once, until something before it changes in one of them. |
| `moved` | The line is in another place. |
| `base-image` | A `FROM` line loads another image, which can happen when the line itself is the same. On a `COPY`, `ADD` or `RUN` line, an image that it copies from or mounts by name is another one. |
| `environment` | An environment variable was added, removed or given another value. |
| `remote-source` | The line reads another file from a URL, another URL or another Git repository, or a Git repository in only one of the builds. Another commit of the same repository is not a change, because it does not show that a file that the line reads changed. |
| `file` | A file that the line copies or mounts from a local build context differs between the commits of the two builds. `name` is its path from the root of the repository. |
| `other-field` | Another field of the line changed, such as the user, a mount, the body of a here-document or the values of its variables, or a path to copy from that holds a variable. A snapshot does not say which. |

`possible[]`:

| Value | Meaning |
|---|---|
| `source-content` | A file that the step, or a step before it, copies or mounts may have changed, or the step reads another path in the same source, stage or image, and the content there may differ. |
| `generated-file` | In place of `source-content`: Git shows no change at the paths that the step, or a step before it, reads from a build context. What Git does not show there may have changed, such as a generated file, or a file that a symbolic link leads to. |
| `ignore-patterns` | The `.dockerignore` patterns changed, which may change what the step, or a step before it, copies. |
| `remote-source` | The content of a remote `ADD` or a Git source may have changed, or the step reads another path in it or reads it with other options, such as `--keep-git-dir`. A step before this one may be the one that reads it. |
| `no-cache` | The build ran with `--no-cache`, which may cover the step. |
| `no-cache-filter` | A `--no-cache-filter` may cover the step. |
| `withheld-input` | The build record does not identify an input of the step, or of a step before it, such as an image that `--build-context` names without a digest. Or redaction removed that input, or hides whether a line before the step changed. |
| `not-examined` | Something may have changed that `changes` does not name: a limit stopped the comparison, or something before the step differs and the records do not say what, or whether it matters. |
| `incomplete-cache` | The cache may not have held the step. |

## Changed Files

With `--repo DIR`, Ichnos runs `git` in DIR to list the files that differ between the commits in the two records. It then names those that each `COPY`, `ADD` or `RUN --mount` line reads from a local build context, after the `.dockerignore` patterns that BuildKit applied. It fetches nothing, checks nothing out and changes nothing in the repository.

- It takes each build to be of the commit that its record names, and its files to be those of that commit. It cannot check either, so a record is only as reliable as the build that wrote it. A file that was changed before the build and not committed can make it wrong, unless the record says so.
- Git must hold both commits. On GitHub, a `pull_request` workflow builds a merge commit that GitHub made, which a clone does not have until it is fetched by its ID. When a commit is missing, Ichnos writes the `git fetch` command for it to stderr. It takes `origin` to be the repository that was built, so in a clone of a fork, name the other remote instead. In a clone that leaves out trees, as `--filter=tree:0` makes, the command is not enough: use a clone with trees.
- It names no file for a line with `--exclude` or `--parents`, a source path that a [snapshot](snapshot.md) leaves out, a context whose directory the record does not give or that has a `.dockerignore` pattern of more than 4,096 bytes, or a Git context. The same goes for a source that is a symbolic link, and for a submodule.
- It stops after 20 million checks of a path against a pattern, where a long path or pattern counts as several. A line that it did not get to names no file, and `possible` holds `not-examined`.
- When another line of the base build has the same definition apart from its source directory, as `COPY a/f .` and `COPY b/f .` have, the file is listed and the cause is `unknown`. The same goes for a file that may only have moved, as when `COPY */go.mod .` matches `a/go.mod` in one build and `b/go.mod` in the other.
- When a `.gitattributes` file changed too, a listed file proves nothing, because Git may have written the same file from both commits. Git can also do so without that, when a commit changes only the line endings of a file that Git converts, or only how a filter stores it. Ichnos does not see that.

## What a Report Cannot Say

- Two build records do not hold the content of the files that a build copied. Without [`--repo`](#changed-files), when a `COPY` misses and its definition is the same in both builds, the cause is `unknown`, unless something else explains the miss, such as an earlier miss, `--no-cache` or a change before the step.
- BuildKit finds a file that a step copies or mounts by its content. So when only the place that it comes from differs, such as another base image of the stage that a `COPY --from` reads, the change is listed and the cause is `unknown`.
- The same goes for a line that is new, moved or changed when the base build has another step that may have the same cache key, such as `COPY a/f .` for a new `COPY b/f .` in the same place: the two files can be equal.
- When a line reads the build context in one build and another local context in the other, no change is listed. The cause is `unknown`, with `source-content` in `possible`.
- When a credential is in only one of the builds, redaction can make a line look different in them. A line that may be the same one has no change, and `withheld-input` is in `possible`. When a step has a withheld input and its line has other text, the change is listed and the cause is `unknown`.
- When a step used the cache and is not in the base build, another build filled the cache, such as an earlier push of the same pull request. If the base build has the same line elsewhere, an `added` line after that step does not prove the miss, and the cause is `unknown`.
- When a step's environment gained or lost a variable, the report names the variable, and cannot say whether another field of the same step changed too.

## Untrusted Text

`step.text`, each `platform`, `noCacheStages` and a change's `name` come from build records or the repository, which the author of a pull request controls. Anything that shows them must escape them for where they go.

## Versions

`schemaVersion` changes with any change to the JSON shape: a field added, removed, renamed or retyped, or a new enum value. A script should check that `schemaVersion` is one that it knows, because before v1.0 a minor release may change this format. There is no JSON Schema for the report yet, so a report has no `$schema` field.
