## Build cache report

### Platform `linux/amd64`

**The first cache miss is line 5:** `COPY . .`

**Why:** We cannot tell from the build records. Here is what is left to check:

- The cache may not have held this step. The build was asked not to use the cache, which may cover this step. Remove `--no-cache`, or the `no-cache` setting of your build action, to use the cache again.

**What it cost:** This step ran for 120ms.

Steps that used the cache: 0. Steps that missed it: 1.

The pull request's build ran with `--no-cache`.
