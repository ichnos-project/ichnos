## Build cache report

### Platform `linux/amd64`

**The first cache miss is line 5:** `COPY . .`

**Why:** We cannot tell from the build records. Here is what is left to check:

- The cache may not have held this step. Every cache import of this build failed. Check that the cache in `--cache-from` exists, and that this build is signed in and allowed to read it.

**What it cost:** This step ran for 120ms.

Steps that used the cache: 0. Steps that missed it: 1.

Cache imports that failed: 2 of 2. Cache import time: 850ms.
