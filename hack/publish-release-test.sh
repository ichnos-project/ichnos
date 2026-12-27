#!/usr/bin/env bash
# Tests hack/publish-release.sh with stand-ins for gh, git and sleep, so it
# reaches no network and publishes nothing.
set -euo pipefail

hack=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/bin" "$work/repo/dist"
cd "$work/repo"

echo archive > dist/ichnos.tar.gz
(cd dist && sha256sum ichnos.tar.gz > checksums.txt)
echo signature > dist/checksums.txt.sigstore.json
(cd dist && sha256sum ./*) | sed 's|\./||' |
  jq -Rn '{immutable: true, assets: [inputs | split("  ") | {name: .[1], digest: "sha256:\(.[0])"}]}' > "$work/good.json"

cat > "$work/bin/gh" <<'EOF'
#!/usr/bin/env bash
echo "gh $*" >> "$WORK/log"
case "$1 $2" in
  "release view")
    [[ $CASE != draft-unreadable ]] || exit 1
    filter=.
    [[ $CASE != draft-differs ]] || filter='.assets[0].digest = "sha256:00"'
    jq "$filter" "$WORK/good.json" | jq -r "${@: -1}"
    ;;
  "release edit") [[ $CASE != edit-fails ]] ;;
  "api "*)
    case $CASE in
      never-readable) echo '{"message": "Bad gateway"}'; exit 1 ;;
      readable-later)
        (($(grep -c '^gh api' "$WORK/log") > 2)) || { echo '{"message": "Not Found"}'; exit 1; }
        cat "$WORK/good.json"
        ;;
      empty-reply) ;;
      empty-object) echo '{}' ;;
      not-json) echo '<html>' ;;
      no-assets) jq '.assets = []' "$WORK/good.json" ;;
      no-digest) jq '.assets[0].digest = null' "$WORK/good.json" ;;
      no-immutable) jq 'del(.immutable)' "$WORK/good.json" ;;
      asset-differs) jq '.assets[0].digest = "sha256:00"' "$WORK/good.json" ;;
      asset-added) jq '.assets += [{name: "x", digest: "sha256:00"}]' "$WORK/good.json" ;;
      mutable) jq '.immutable = false' "$WORK/good.json" ;;
      *) cat "$WORK/good.json" ;;
    esac
    ;;
  *) exit 2 ;;
esac
EOF
cat > "$work/bin/git" <<'EOF'
#!/usr/bin/env bash
object=verified
[[ $CASE != tag-moved ]] || object=other
printf '%s\trefs/tags/v0.1.0\n' "$object"
EOF
cat > "$work/bin/sleep" <<'EOF'
#!/usr/bin/env bash
EOF
chmod +x "$work/bin/"*

failures=0

# check CASE EDITS READS ERROR runs the script and compares how often it asked
# GitHub to publish, how often it read the published release, and its error,
# where an empty ERROR means that it must succeed.
check() {
  local status=0 want=0 edits reads error
  [[ -z $4 ]] || want=1
  : > "$work/log"
  env PATH="$work/bin:$PATH" CASE="$1" WORK="$work" RUNNER_TEMP="$work" TAG_OBJECT=verified \
    GITHUB_REF=refs/tags/v0.1.0 GITHUB_REF_NAME=v0.1.0 GITHUB_REPOSITORY=o/r \
    "$hack/publish-release.sh" > "$work/out" 2>&1 || status=$?
  edits=$(grep -c '^gh release edit v0.1.0 --tag v0.1.0 --draft=false --verify-tag$' "$work/log" || true)
  reads=$(grep -c '^gh api repos/o/r/releases/tags/v0.1.0$' "$work/log" || true)
  error=$(sed -n 's/^::error:://p' "$work/out")
  if [[ $edits != "$2" || $reads != "$3" || $error != "$4" || $status != "$want" ]]; then
    echo "$1: exit $status, $edits edits, $reads reads, error \"$error\"; want exit $want, $2 edits, $3 reads, error \"$4\""
    failures=$((failures + 1))
  fi
}

by_hand="Do not delete the release or run this again before you check it as RELEASES.md says."
unreadable="The published release could not be read. $by_hand"
differs="The published assets are not the ones this run built. Delete the release and tag the next version."

check published 1 1 ""
check readable-later 1 3 ""
check draft-unreadable 0 0 "The draft could not be read."
check draft-differs 0 0 "The draft's assets are not the ones this run built."
check tag-moved 0 0 "The tag moved after it was verified."
check edit-fails 1 0 "GitHub did not confirm that it published the release. $by_hand"
for case in never-readable empty-reply empty-object not-json no-assets no-digest no-immutable; do
  check "$case" 1 4 "$unreadable"
done
check asset-differs 1 1 "$differs"
check asset-added 1 1 "$differs"
check mutable 1 1 "The release can still be changed. Delete it, enable release immutability and run this again."

[[ $failures -eq 0 ]] || exit 1
echo "publish-release: all cases pass"
