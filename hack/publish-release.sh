#!/usr/bin/env bash
# Publishes the draft release of a tag, after it checks that the draft holds
# exactly the files in dist, and checks the published release again.
#
# Usage: TAG_OBJECT=OBJECT hack/publish-release.sh
#
# TAG_OBJECT is the tag object that was verified. The release workflow runs this
# from the repository root, and GitHub Actions sets the other variables.
set -euo pipefail

: "${TAG_OBJECT:?}" "${GITHUB_REF:?}" "${GITHUB_REF_NAME:?}" "${GITHUB_REPOSITORY:?}" "${RUNNER_TEMP:?}"

fail() {
  echo "::error::$1"
  exit 1
}

built=$RUNNER_TEMP/built
(cd dist && sha256sum checksums.txt checksums.txt.sigstore.json | cat checksums.txt - | sort) > "$built"
list='.assets[] | "\(.digest | ltrimstr("sha256:"))  \(.name)"'

draft=$(gh release view "$GITHUB_REF_NAME" --json assets --jq "$list") || fail "The draft could not be read."
sort <<< "$draft" | diff "$built" - || fail "The draft's assets are not the ones this run built."
[[ $(git ls-remote origin "$GITHUB_REF" | cut -f 1) == "$TAG_OBJECT" ]] ||
  fail "The tag moved after it was verified."

by_hand="Do not delete the release or run this again before you check it as RELEASES.md says."
# gh ignores --verify-tag without --tag.
gh release edit "$GITHUB_REF_NAME" --tag "$GITHUB_REF_NAME" --draft=false --verify-tag ||
  fail "GitHub did not confirm that it published the release. $by_hand"

complete='(.immutable | type == "boolean") and (.assets | type == "array" and length > 0) and
  all(.assets[]; (.name | type == "string") and (.digest | type == "string"))'
published=
for delay in 0 5 15 30; do
  sleep "$delay"
  release=$(gh api "repos/$GITHUB_REPOSITORY/releases/tags/$GITHUB_REF_NAME") &&
    jq -e "$complete" <<< "$release" > /dev/null &&
    published=$(jq -r "$list" <<< "$release") && break
done
[[ -n $published ]] || fail "The published release could not be read. $by_hand"

# Assets can change until the release is published, and never after.
sort <<< "$published" | diff "$built" - ||
  fail "The published assets are not the ones this run built. Delete the release and tag the next version."
jq -e .immutable <<< "$release" > /dev/null ||
  fail "The release can still be changed. Delete it, enable release immutability and run this again."
