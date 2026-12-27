## Build cache report

### Platform `linux/amd64`

**The first cache miss is line 6:** `RUN go build ./...`

**Why:** This line is in another place than in the base build.

**What to do:** If you meant to change the Dockerfile here, there is nothing to fix. Lines that change often cost less when they come after the slow ones.

**What it cost:** This step ran for 41.3s.

Steps that used the cache: 3. Steps that missed it: 1.
