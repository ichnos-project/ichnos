## Build cache report

### Platform `linux/amd64`

**The first cache miss is line 6:** `RUN go build ./...`

**Why:** Another setting of this line changed, such as its user or a mount. Ichnos cannot say which.

**What to do:** Compare this step's settings with the base build, starting with `USER`, `WORKDIR` and `RUN --mount`.

**What it cost:** This step ran for 41.3s.

Steps that used the cache: 3. Steps that missed it: 1.
