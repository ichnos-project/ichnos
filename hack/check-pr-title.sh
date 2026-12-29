#!/usr/bin/env bash
# Checks that a pull request title is a Conventional Commits header, because
# the squash merge turns it into the commit message on main.
#
# Usage: hack/check-pr-title.sh TITLE [AUTHOR]
#
# AUTHOR is the GitHub login of the author. The length limit does not apply to
# Dependabot, which has no setting for the length of its titles.
set -euo pipefail

title=${1?usage: hack/check-pr-title.sh TITLE [AUTHOR]}
author=${2-}
types='feat|fix|docs|style|refactor|perf|test|build|ci|chore|revert'
pattern="^($types)(\([a-z0-9][a-z0-9-]*\))?!?: [a-z0-9](.*[^.[:space:]])?$"

if [[ ! $title =~ $pattern ]]; then
  echo "The title is not type(scope): summary. Use one of the types $types; start the summary with a lowercase letter or a digit, and end it without a period or a space." >&2
  exit 1
fi

if [[ $author != "dependabot[bot]" ]] && ((${#title} > 72)); then
  echo "The title is ${#title} characters long. The limit is 72." >&2
  exit 1
fi
