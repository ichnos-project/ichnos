## Build cache report

### Platform `linux/amd64`

**The first cache miss is line 5:** `COPY . .`

**Why:** We cannot tell from the build records. Here is what is left to check:

- The content that this step, or a step before it, gets from a URL or a Git repository may have changed. Check whether that address always gives the same content.
- The cache may not have held this step. Check that the base build exports its cache with `mode=max`: the default, `mode=min`, keeps only the steps whose layers are in the final image. An inline cache is always `mode=min`: use a separate registry cache instead.

**What else differs:** The build records show these changes, and do not prove that they caused this miss:

- Another setting of this line changed, such as its user or a mount. Ichnos cannot say which.

**What it cost:** This step ran for 120ms.

Steps that used the cache: 3. Steps that missed it: 1.
