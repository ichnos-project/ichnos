## Build cache report

### Platform `linux/amd64`

**The first cache miss is line 3:** `COPY go.mod go.sum ./`

**Why:** The build imported a cache, and no step used it.

**What to do:** Check that `--cache-from` names the cache that the base build exports, for the same platform. If it does, check that the base build exports it with `mode=max`: the default, `mode=min`, keeps only the steps whose layers are in the final image. An inline cache is always `mode=min`: use a separate registry cache instead.

**What it cost:** This step ran for 900ms.

Steps that used the cache: 0. Steps that missed it: 1.
