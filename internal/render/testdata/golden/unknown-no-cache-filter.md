## Build cache report

### Platform `linux/amd64`

**The first cache miss is line 5:** `COPY . .`

**Why:** We cannot tell from the build records. Here is what is left to check:

- The build was asked not to use the cache for some stages, and this step may be in one of them: `builder`, `test`.

**What it cost:** This step ran for 120ms.

Steps that used the cache: 3. Steps that missed it: 1.

The pull request's build ran with `--no-cache-filter` for these stages: `builder`, `test`.
