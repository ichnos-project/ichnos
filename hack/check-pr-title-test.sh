#!/usr/bin/env bash
# Tests hack/check-pr-title.sh against titles it must accept and reject.
set -euo pipefail

hack=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
failures=0

valid=(
  "feat(audit): add the git-dir-in-context rule"
  "fix: handle an empty build record"
  "feat(config)!: rename baseline.sources"
  "ci(deps): bump the github-actions group with 2 updates"
  "revert: feat(audit): add the git-dir-in-context rule"
  "docs(proposals): describe 2 baseline providers"
  "fix: x"
)
invalid=(
  ""
  "Add the rule"
  "feat: Add the rule"
  "feat: add the rule."
  "feat(Audit): add the rule"
  "feature(audit): add the rule"
  "feat(audit) add the rule"
  "feat(audit):add the rule"
  "feat: add the rule "
  "fix: X"
  "fix: ."
  "feat(audit): add a rule that explains every cache miss in one long title!"
)

for title in "${valid[@]}"; do
  if ! "$hack/check-pr-title.sh" "$title" 2>/dev/null; then
    echo "rejected, but must be accepted: \"$title\""
    failures=$((failures + 1))
  fi
done

for title in "${invalid[@]}"; do
  if "$hack/check-pr-title.sh" "$title" 2>/dev/null; then
    echo "accepted, but must be rejected: \"$title\""
    failures=$((failures + 1))
  fi
done

long="build(deps): bump github.com/spf13/pflag from 1.0.9 to 1.1.0 in the go-modules group across 1 directory"
if ! "$hack/check-pr-title.sh" "$long" 'dependabot[bot]' 2>/dev/null; then
  echo "rejected from Dependabot, but must be accepted: \"$long\""
  failures=$((failures + 1))
fi
if "$hack/check-pr-title.sh" "Bump pflag" 'dependabot[bot]' 2>/dev/null; then
  echo "accepted from Dependabot, but must be rejected: \"Bump pflag\""
  failures=$((failures + 1))
fi
for author in "" dependabot d someone; do
  if "$hack/check-pr-title.sh" "$long" "$author" 2>/dev/null; then
    echo "accepted from \"$author\", but must be rejected: \"$long\""
    failures=$((failures + 1))
  fi
done

[[ $failures -eq 0 ]] || exit 1
echo "check-pr-title: all cases pass"
