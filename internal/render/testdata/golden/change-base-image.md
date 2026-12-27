## Build cache report

### Platform `linux/amd64`

**The first cache miss is line 6:** `RUN go build ./...`

**Why:** The base image of line 1 (`FROM golang:1.27`) is not the same as in the base build.

**What to do:** If you meant to update the base image, there is nothing to fix. If you did not, compare the image with the one on the base branch. If the line names it only by tag, the tag may have moved: pin the image by digest.

**What it cost:** This step ran for 41.3s.

Steps that used the cache: 3. Steps that missed it: 1.
