## Build cache report

### Platform `linux/amd64`

**The first cache miss is line 6:** `RUN go build ./...`

**Why:** The address that line 4 (`ADD https://example.com/tool.tgz /opt/`) loads from, or the content there, is not the same as in the base build.

**What to do:** If you meant to load the new content, there is nothing to fix. If you did not, use an address that names a fixed version or commit.

**What it cost:** This step ran for 41.3s.

Steps that used the cache: 3. Steps that missed it: 1.
