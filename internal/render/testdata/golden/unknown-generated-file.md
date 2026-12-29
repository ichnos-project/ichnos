## Build cache report

### Platform `linux/amd64`

**The first cache miss is line 5:** `COPY . .`

**Why:** We cannot tell from the build records. Here is what is left to check:

- Git shows no change at the paths that this step, or a step before it, copies or mounts from the build context. A file there that is not in Git, such as a generated one, may have changed, or one that a symbolic link leads to.
- The cache may not have held this step. Check that the base build exports its cache with `mode=max`: the default, `mode=min`, keeps only the steps whose layers are in the final image. An inline cache is always `mode=min`: use a separate registry cache instead.

**What it cost:** This step ran for 120ms.

Cache hits: 3. Cache misses: 1.
