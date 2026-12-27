## Build cache report

### Platform `linux/amd64`

**The first cache miss is line 3:** `COPY go.mod go.sum ./`

**Why:** The build record shows no cache import, and no step used a cache.

**What to do:** Set `--cache-from` to the place where the base build exports its cache. If it is set to a local directory, check that the directory is not empty.

**What it cost:** This step ran for 900ms.

Steps that used the cache: 0. Steps that missed it: 1.
