## Build cache report

### Platform `linux/amd64`

**The first cache miss is line 5:** `COPY . .`

**Why:** We cannot tell from the build records. Here is what is left to check:

- The content that this step, or a step before it, gets from a URL or a Git repository may have changed. Check whether that address always gives the same content.

**What it cost:** This step ran for 120ms.

Steps that used the cache: 3. Steps that missed it: 1.
