## Build cache report

### Platform `linux/amd64`

**The first cache miss is line 6:** `RUN go build ./...`

**Why:** Nothing about this step changed, and the cache did not hold it.

**What to do:** The build record shows no cache import, so the builder's own cache may have dropped the step. An import of an empty local cache leaves no trace in a record: if this build has one, check that the base build filled it.

**What it cost:** This step ran for 41.3s.

Steps that used the cache: 3. Steps that missed it: 1.
