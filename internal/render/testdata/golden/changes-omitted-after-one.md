## Build cache report

### Platform `linux/amd64`

**The first cache miss is line 6:** `RUN go build ./...`

**Why:** The variable `A` was added, removed or given another value, which changes this line. Changes that Ichnos found and left out of both reports: 3. If a variable is new or gone, another setting of its step may have changed too.

**What to do:** If the value changes on every build, as a build number or a date does, set the variable as late in the Dockerfile as you can.

Steps that used the cache: 3. Steps that missed it: 1.
