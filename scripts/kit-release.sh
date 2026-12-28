#!/usr/bin/env bash
# The kit's release scope, for generate-release-candidate.yml and release.yml. Run it at the repository root.
#
#   bash scripts/kit-release.sh candidate    prints rc-kit-v<version>-<short hash> when a candidate is due; otherwise
#                                            prints nothing and says why on stderr
#   bash scripts/kit-release.sh notes <tag>  prints the notes of release <tag>: the kit's commits since the last vX.Y.Z
#
# Only the paths that ship in a vX.Y.Z release count: the Swift package, the Worker and its deploy, the sample Worker,
# the Python runner and its menu bar app (both install from the release tag), and the build, lint and test setup that
# tests them (the lint-kit and test-unit-kit path filters). rex-runner/ is internal tooling installed from main: its
# commits neither bump the kit's version nor appear in its notes. git-cliff gets the next version from the
# conventional commits that change those paths since the newest vX.Y.Z tag (cliff.toml: feat: minor, fix or perf:
# patch, a breaking change: major; nothing else releases), skipping reverted commits and their reverts; nothing is cut
# while those paths match that tag. jai/prhub's release/next-candidate.sh does the same per component.
# GIT_CLIFF overrides the git-cliff command (default: npx --yes git-cliff@2.14.2).
set -euo pipefail

paths=(Sources Tests Demo scripts worker sample-worker runner deploy Package.swift Package.resolved Makefile mise.toml
  requirements-test.txt pytest.ini ruff.toml .swiftformat .swiftlint .swiftlint.yml .apple-lint.json apple-lint-baseline.json
  .oxfmtrc.json cliff.toml .github)
excluded=(.github/workflows/rex-runner.yml)

mode=${1:-}
read -ra cliff <<<"${GIT_CLIFF:-npx --yes git-cliff@2.14.2}"
config="$(dirname "$0")/../cliff.toml"
pattern='^v[0-9]+[.][0-9]+[.][0-9]+$'

# A path names a file or, with everything under it, a folder: git-cliff matches globs against file paths.
scope=()
pathspec=()
for path in "${paths[@]}"; do
  scope+=(--include-path "$path" --include-path "$path/**")
  pathspec+=("$path")
done
for path in "${excluded[@]}"; do
  scope+=(--exclude-path "$path" --exclude-path "$path/**")
  pathspec+=(":(exclude)$path")
done

last=$(git tag --list 'v*' --sort=-v:refname | awk -v p="$pattern" '$0 ~ p && !found { print; found = 1 }')

# Each revert since the last release cancels the commit it reverts, so that a later commit on a kit path does not
# bring a reverted change's bump (or its line in the notes) back. A revert is a commit whose subject starts with
# "revert" or "Reapply" (git's subject for a revert of a revert); the commits it reverts are the commits since the last
# release that its message names as git revert does ("This reverts commit <hash>."), or in parentheses in its subject.
# Newest first, a revert counts only while nothing newer reverts it: reverting a revert brings the change back.
range=HEAD
if [ -n "$last" ]; then range="$last..HEAD"; fi
since=$(git rev-list "$range")
# A function, not inline in $(...): macOS's /bin/bash 3.2 (lint-kit's runner) cannot parse a case pattern there.
revert_edges() {
  git log --format='%H %s' "$range" | while read -r sha subject; do
    case $subject in
      [Rr]evert* | Reapply*)
        tokens=$({
          git log -1 --format=%B "$sha" | grep -oE '[Rr]everts? (commit )?[0-9a-f]{7,40}\b'
          grep -oE '\([0-9a-f]{7,40}\)' <<<"$subject"
        } | grep -oE '[0-9a-f]{7,40}' || true)
        for token in $tokens; do
          reverted=$(git rev-parse -q --verify "$token^{commit}" 2>/dev/null) || continue
          if grep -qx "$reverted" <<<"$since"; then echo "$sha $reverted"; fi
        done
        ;;
    esac
  done
}
edges=$(revert_edges)
skip=()
while read -r sha; do
  skip+=(--skip-commit "$sha")
done < <(awk 'NF == 2 && !($1 in cancelled) { cancelled[$2] = 1; skip[$1] = 1; skip[$2] = 1 }
  END { for (s in skip) print s }' <<<"$edges")

case $mode in
  candidate)
    # Content, not commits: a change and its revert leave the kit as it was released.
    if [ -n "$last" ] && git diff --quiet "$last" HEAD -- "${pathspec[@]}"; then
      echo "nothing cut: the kit is unchanged since $last" >&2
      exit 0
    fi
    # --unreleased: bump from the newest release tag. Without it, git-cliff drops a release whose commits are all
    # skipped types and, with nothing to bump, prints the release before it.
    next=$("${cliff[@]}" --config "$config" --unreleased --bumped-version --tag-pattern "$pattern" "${scope[@]}" \
      ${skip[@]+"${skip[@]}"})
    if [ "$next" = "$last" ]; then
      echo "nothing cut: no feat, fix, perf or breaking change in the kit since $last" >&2
      exit 0
    fi
    rc="rc-kit-${next}-$(git rev-parse --short HEAD)"
    if git rev-parse -q --verify "refs/tags/$rc" >/dev/null; then
      echo "nothing cut: $rc was tested before; a fix on main makes the next one" >&2
      exit 0
    fi
    echo "$rc"
    ;;
  notes)
    tag=${2:?usage: kit-release.sh notes <tag>}
    "${cliff[@]}" --config "$config" --unreleased --tag "$tag" --strip all --tag-pattern "$pattern" "${scope[@]}" \
      ${skip[@]+"${skip[@]}"}
    ;;
  *)
    echo "usage: kit-release.sh candidate | notes <tag>" >&2
    exit 2
    ;;
esac
