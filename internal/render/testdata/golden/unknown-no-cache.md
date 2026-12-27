## Build cache report

### Platform `linux/amd64`

**The first cache miss is line 1:** `FROM golang:1.27`

**Why:** We cannot tell from the build records. Here is what is left to check:

- The build was asked not to use the cache, which may cover this step. Remove `--no-cache`, or the `no-cache` setting of your build action, to use the cache again.
- The cache may not have held this step. Check that the base build exports its cache with `mode=max`: the default, `mode=min`, keeps only the steps whose layers are in the final image. An inline cache is always `mode=min`: use a separate registry cache instead.

**What it cost:** This step ran for 120ms.

Steps that used the cache: 0. Steps that missed it: 1.

The pull request's build ran with `--no-cache`.
