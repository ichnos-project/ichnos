## Build cache report

### Platform `linux/amd64`

**The first cache miss is line 5:** `COPY . .`

**Why:** We cannot tell from the build records. Here is what is left to check:

- The cache may not have held this step. The build record shows no cache import, so the builder's own cache may have dropped the step. An import of an empty local cache leaves no trace in a record: if this build has one, check that the base build filled it.

**What it cost:** This step ran for 120ms.

Steps that used the cache: 3. Steps that missed it: 1.
