## Build cache report

### Platform `linux/amd64`

**The first cache miss is line 5:** `COPY . .`

**Why:** We cannot tell from the build records. Here is what is left to check:

- Something before this step may have changed that Ichnos could not name, or did not look for because the builds are too large. Compare the Dockerfile up to this step with the base branch.

**What else differs:** The build records show these changes, and do not prove that they caused this miss:

- Another setting of this line changed, such as its user or a mount. Ichnos cannot say which.
- Changes that Ichnos found and left out of both reports: 12.

**What it cost:** This step ran for 120ms.

Steps that used the cache: 3. Steps that missed it: 1.
