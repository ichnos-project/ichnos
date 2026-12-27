## Build cache report

### Platform `linux/amd64`

**The first cache miss is line 6:** `RUN go build ./...`

**Why:** Something about this line changed that this version of Ichnos does not know.

**What to do:** Compare this step's settings with the base build, starting with `USER`, `WORKDIR` and `RUN --mount`.

**What it cost:** This step ran for 41.3s.

Steps that used the cache: 3. Steps that missed it: 1.
