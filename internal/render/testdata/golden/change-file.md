## Build cache report

### Platform `linux/amd64`

**The first cache miss is line 6:** `RUN go build ./...`

**Why:** The file `src/main.go` is not the same in the commits of the two builds, and line 5 (`COPY . .`) reads it.

**What to do:** If you meant to change the files, there is nothing to fix. If the image does not need them, list them in `.dockerignore` or copy fewer files.

**What it cost:** This step ran for 41.3s.

Cache hits: 3. Cache misses: 1.
