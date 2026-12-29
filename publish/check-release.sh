#!/usr/bin/env bash
# Stops a run that is out of date. Running a job again still carries the original
# event. Since then the release may have been withdrawn, or published again on
# another commit, and this run would take the version for good.
#
# Input: TAG, the release's tag, and GH_TOKEN, which may read the repository.
set -euo pipefail

fail() {
  echo "::error::$1"
  exit 1
}

full=$(gh api "repos/$GITHUB_REPOSITORY/releases/tags/$TAG" --jq '(.draft or .prerelease) | not') ||
  fail "$TAG has no release any more, or GitHub didn't say. The job needs contents: read."
[[ $full == true ]] || fail "$TAG is no longer a full release, so this run doesn't publish it."

# Also when the tag is an annotated one, this is its commit.
released=$(gh api "repos/$GITHUB_REPOSITORY/commits/refs/tags/$TAG" --jq .sha) ||
  fail "GitHub didn't say which commit $TAG is on."
[[ $released == "$GITHUB_SHA" ]] ||
  fail "$TAG is on another commit now, $released, so this run doesn't publish it."
