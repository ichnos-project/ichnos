## Build cache report

### Platform `linux/amd64`

**The first cache miss is line 5:** `COPY . .`

**Why:** We cannot tell from the build records. Here is what is left to check:

- The files that this step, or a step before it, copies or mounts may have changed. Compare them with the base branch.
- The cache may not have held this step. Check that the base build exports its cache with `mode=max`: the default, `mode=min`, keeps only the steps whose layers are in the final image. An inline cache is always `mode=min`: use a separate registry cache instead.

**What it cost:** This step ran for 120ms.

Cache hits: 3. Cache misses: 1.

Changed files are not named: the pull request's build ran with changes that were not committed, so its commit does not say what it copied.
