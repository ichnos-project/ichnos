## Build cache report

### Platform `linux/amd64`

**The first cache miss is line 5:** `COPY . .`

**Why:** We cannot tell from the build records. Here is what is left to check:

- A `--no-cache-filter` may cover this step. Check which stages it names.

**What it cost:** This step ran for 120ms.

Steps that used the cache: 3. Steps that missed it: 1.
