## Build cache report

### Platform `linux/amd64`

**The first cache miss is line 3:** `COPY go.mod go.sum ./`

**Why:** The step was in the cache, but BuildKit could not load its result.

**What to do:** Run the build again. If this keeps happening, check whether the cache storage deletes entries, by size or by age.

Steps that used the cache: 3. Steps that missed it: 2.

<details>
<summary>Misses that do not follow from the first one: 1</summary>

- **Line 5:** `COPY . .`. We cannot tell from the build records. Here is what is left to check: The files that this step, or a step before it, copies or mounts may have changed. Compare them with the base branch. The build records show these changes, and do not prove that they caused this miss: Another setting of this line changed, such as its user or a mount. Ichnos cannot say which. This step ran for 120ms.

</details>
