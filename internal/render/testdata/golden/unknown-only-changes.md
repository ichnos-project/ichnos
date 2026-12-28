## Build cache report

### Platform `linux/amd64`

**The first cache miss is line 5:** `COPY . .`

**Why:** We cannot tell from the build records.

**What else differs:** Ichnos found these changes, and they do not prove what caused this miss:

- The text of this line is not the same as in the base build.

**What it cost:** This step ran for 120ms.

Cache hits: 3. Cache misses: 1.
