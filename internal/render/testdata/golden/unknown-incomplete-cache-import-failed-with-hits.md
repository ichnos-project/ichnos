## Build cache report

### Platform `linux/amd64`

**The first cache miss is line 5:** `COPY . .`

**Why:** We cannot tell from the build records. Here is what is left to check:

- The cache may not have held this step. At least one cache import of this build failed. Check that the cache in `--cache-from` exists, and that this build is signed in and allowed to read it.

**What it cost:** This step ran for 120ms.

Steps that used the cache: 3. Steps that missed it: 1.

Cache imports that failed: 1 of 1.
