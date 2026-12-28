## Build cache report

### Platform `linux/amd64`

**The first cache miss is line 6:** `RUN go build ./...`

**Why:** The step was in the cache, but BuildKit could not load its result.

**What to do:** Run the build again. If this keeps happening, check whether the cache storage deletes entries, by size or by age.

**What it cost:** This step ran for 41.3s.

Cache hits: 3. Cache misses: 1.
