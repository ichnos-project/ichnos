## Build cache report

### Platform `linux/amd64`

**The first cache miss is line 5:** `COPY . .`

**Why:** We cannot tell from the build records. Here is what is left to check:

- The files that this step, or a step before it, copies or mounts may have changed. Compare them with the base branch.
- The cache may not have held this step. Check that the base build exports its cache with `mode=max`: the default, `mode=min`, keeps only the steps whose layers are in the final image. An inline cache is always `mode=min`: use a separate registry cache instead.

**What it cost:** This step ran for 120ms.

Cache hits: 3. Cache misses: 1.

Changed files are not named: the commit of the pull request's build is not in the repository that `--repo` names. A shallow clone may not have it: fetch the full history, as `fetch-depth: 0` does for `actions/checkout`. A merge commit that GitHub made for a pull request has to be fetched by its ID.
