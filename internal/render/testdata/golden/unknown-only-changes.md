## Build cache report

### Platform `linux/amd64`

**The first cache miss is line 5:** `COPY . .`

**Why:** We cannot tell from the build records.

**What else differs:** The build records show these changes, and do not prove that they caused this miss:

- The text of this line is not the same as in the base build.

**What it cost:** This step ran for 120ms.

Steps that used the cache: 3. Steps that missed it: 1.
