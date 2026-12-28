## Build cache report

### Platform `linux/amd64`

**The first cache miss is line 2:** `WORKDIR /a`

**Why:** Nothing about this step changed, and the cache did not hold it.

**What to do:** Check that the base build exports its cache with `mode=max`: the default, `mode=min`, keeps only the steps whose layers are in the final image. An inline cache is always `mode=min`: use a separate registry cache instead.

**What it cost:** This step ran for 10ms.

Cache hits: 3. Cache misses: 1.

The pull request's build ran with `--no-cache`.
