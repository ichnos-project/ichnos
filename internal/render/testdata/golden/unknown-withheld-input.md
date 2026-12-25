## Build cache report

### Platform `linux/amd64`

**The first cache miss is line 5:** `COPY . .`

**Why:** We cannot tell from the build records. Here is what is left to check:

- An input of this step may have changed. Ichnos left it out of the report because it may hold a credential, so compare the step's settings yourself.

**What it cost:** This step ran for 120ms.

Steps that used the cache: 3. Steps that missed it: 1.
