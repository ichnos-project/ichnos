## Build cache report

### Platform `linux/amd64`

**The first cache miss is line 5:** `COPY . .`

**Why:** We cannot tell from the build records. Here is what is left to check:

- The `.dockerignore` patterns changed, which may change the files that this step, or a step before it, copies. Check what the new patterns let in or leave out.

**What it cost:** This step ran for 120ms.

Steps that used the cache: 3. Steps that missed it: 1.
