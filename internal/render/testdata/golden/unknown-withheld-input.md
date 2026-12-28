## Build cache report

### Platform `linux/amd64`

**The first cache miss is line 5:** `COPY . .`

**Why:** We cannot tell from the build records. Here is what is left to check:

- An input of this step, or of a step before it, may have changed. The build record does not identify it, or Ichnos left it out because it may hold a credential, so compare the settings of these steps yourself.

**What it cost:** This step ran for 120ms.

Cache hits: 3. Cache misses: 1.
