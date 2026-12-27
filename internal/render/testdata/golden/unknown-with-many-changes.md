## Build cache report

### Platform `linux/amd64`

**The first cache miss is line 5:** `COPY . .`

**Why:** We cannot tell from the build records. Here is what is left to check:

- The files that this step, or a step before it, copies or mounts may have changed. Compare them with the base branch.

**What else differs:** The build records show these changes, and do not prove that they caused this miss:

- The variable `A` was added, removed or given another value, which changes this line.
- The variable `B` was added, removed or given another value, which changes this line.
- The variable `C` was added, removed or given another value, which changes this line.
- The variable `D` was added, removed or given another value, which changes this line.
- The variable `E` was added, removed or given another value, which changes this line.
- Changes that are only in the JSON report: 2.
- If a variable is new or gone, another setting of its step may have changed too.

**What it cost:** This step ran for 120ms.

Steps that used the cache: 3. Steps that missed it: 1.
