## Build cache report

### Platform `linux/amd64`

**The first cache miss is line 3:** `COPY go.mod go.sum ./`

**Why:** The build was asked not to use the cache.

**What to do:** Remove `--no-cache`, or the `no-cache` setting of your build action, to use the cache again.

**What it cost:** This step ran for 900ms.

Steps that used the cache: 3. Steps that missed it: 1.

The pull request's build ran with `--no-cache`.
