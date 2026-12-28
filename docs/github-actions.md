# Using Ichnos with GitHub Actions

## Compare Two Builds by Hand

On GitHub.com, `docker/build-push-action` v6.0.0 or later uploads the build record of each build as an artifact, whose name ends in `.dockerbuild`, unless the workflow [turns that off](https://docs.docker.com/build/ci/github-actions/build-summary/#disable-build-record-upload), which needs v6.3.0 or later. List the artifacts of a workflow run with the [GitHub CLI](https://cli.github.com/), where the run ID is the number after `/runs/` in the address of the run:

```sh
gh api repos/OWNER/REPO/actions/runs/RUN_ID/artifacts --paginate --jq '.artifacts[] | "\(.id) \(.name)"'
```

Download the record of the base branch's build, then the one of the pull request's build, and compare them:

```sh
gh api repos/OWNER/REPO/actions/artifacts/BASE_ARTIFACT_ID/zip > main.dockerbuild
gh api repos/OWNER/REPO/actions/artifacts/PR_ARTIFACT_ID/zip > pr.dockerbuild
ichnos compare main.dockerbuild pr.dockerbuild
```

The address ends in `/zip`, but the file is the record itself, because the action uploads it unzipped. `gh run download` [cannot download such a file yet](https://github.com/cli/cli/issues/13012). The links at the bottom of the run's page in a browser work too.

A run that builds several images has a record for each, so compare two records of the same image. A record's file name does not say which image it is, but the log of the job that built it has the name, after `Build record written to`.

## Planned Setup

> [!IMPORTANT]
> The rest of this page describes the GitHub Action, which is planned for v0.2 and may change.

Ichnos will run in two workflows, the pattern GitHub recommends for commenting safely on pull requests from forks:

- the **build** workflow runs pull request code, so it gets a read-only token;
- the **comment** workflow has permission to comment, so it never checks out or runs pull request code.

### Build Workflow

Pin every action to a full commit SHA, with its version in a comment.

> [!WARNING]
> `docker/build-push-action` uploads a build record by default. The record can hold build argument values and signed URLs, and anyone who can read the repository can download it. Pass credentials as [BuildKit secrets](https://docs.docker.com/build/ci/github-actions/secrets/), never as build arguments.

```yaml
# .github/workflows/build.yml: runs pull request code, so it gets no write access
name: build
on:
  pull_request:
  push:
    branches: [main]
permissions: {}
jobs:
  image:
    runs-on: ubuntu-latest
    permissions:
      contents: read
    steps:
      - uses: actions/checkout@<full-commit-sha> # vX.Y.Z
        with:
          persist-credentials: false
      - uses: docker/setup-buildx-action@<full-commit-sha> # vX.Y.Z
      - uses: docker/build-push-action@<full-commit-sha> # vX.Y.Z
        with:
          context: .
          cache-from: type=gha
          cache-to: ${{ github.event_name == 'push' && 'type=gha,mode=max' || '' }}
      - uses: ichnos-project/ichnos-action/check@<full-commit-sha> # vX.Y.Z
        # On pushes to main this saves the baseline; on pull requests it writes report.json.
```

### Comment Workflow

```yaml
# .github/workflows/ichnos-comment.yml: never checks out or runs pull request code
name: ichnos-comment
on:
  workflow_run:
    workflows: [build]
    types: [completed]
permissions: {}
jobs:
  comment:
    if: github.event.workflow_run.event == 'pull_request'
    runs-on: ubuntu-latest
    permissions:
      actions: read
      pull-requests: write
    steps:
      - uses: ichnos-project/ichnos-action/comment@<full-commit-sha> # vX.Y.Z
        # Checks report.json against its schema, then updates a single comment.
```

### Why Two Workflows?

A workflow that runs pull request code must not hold a token that can write to the repository, because the pull request author controls that code. The comment workflow runs from the default branch with permission to comment, and only reads `report.json`, which it checks against the report schema before using it. Only builds of `main` save baselines, so a pull request cannot replace the build it is compared against.
