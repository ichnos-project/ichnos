## Build cache report

### Platform `linux/amd64`

**The first cache miss is line 5:** `COPY . .`

**Why:** We cannot tell from the build records. Here is what is left to check:

- The files that this step, or a step before it, copies or mounts may have changed. Compare them with the base branch.
- The cache may not have held this step. At least one cache import of this build failed. Check that the cache in `--cache-from` exists, and that this build is signed in and allowed to read it.

**What it cost:** This step ran for 120ms. 2 later steps that build on it missed too, with 1h 3m of step time. Of those, these also have a change of their own: line 6.

Steps that used the cache: 2. Steps that missed it: 5.

<details>
<summary>Misses that do not follow from the first one: 2</summary>

- **Lines 10 to 12:** `RUN apk add curl && rm -rf /tmp`. The base image of line 9 (`FROM alpine`) is not the same as in the base build. This step ran for 5.0s. 1 later step that builds on it missed too. If you meant to update the base image, there is nothing to fix. If you did not, compare the image with the one on the base branch. If the line names it only by tag, the tag may have moved: pin the image by digest.

</details>

### Platform `linux/arm64`

**No step missed the cache.** Steps that used it: 7.

Platforms not compared, because only the base build has steps for them: `linux/s390x`.

Cache imports that failed: 1 of 2. Cache import time: 2.3s. Cache export time: 1m 1s.
