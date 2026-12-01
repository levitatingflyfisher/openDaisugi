#!/usr/bin/env bash
# A git pre-push hook: a push to master, or of a tag, is the steward's alone.
#
# On this floor one session, the steward, pushes the public repository, after
# the security review and a green round. An agent that pushes master from
# habit, or from a tool that pushes for it, is stopped here instead. The
# steward's push line sets OPENDAISUGI_STEWARD_PUSH=1 for that one command:
#
#   OPENDAISUGI_STEWARD_PUSH=1 git push origin master
#
# Every other branch pushes as before. Deleting master or a tag counts as a
# push to it. What it is not: a lock. It has two ways past: any program that
# reads this file can set the variable, and `git push --no-verify` skips every
# pre-push hook. So it stops a push made by habit, not one made on purpose.
#
# Install it in one clone (nothing installs it for you):
#   ln -s ../../scripts/pre-push-guard.sh .git/hooks/pre-push
# In a worktree, the hook is the main clone's. Remove the link to undo.
#
# git runs it with the remote's name and address as arguments and one line per
# ref on stdin: <local ref> <local sha> <remote ref> <remote sha>.
#
# The steward's push of master or a tag also runs the leak check, with no
# excuse for a missing terms file: a machine that cannot check does not push.
# The check reads the clone's files, so the pushed commit must be the one
# checked out, with no change to a tracked file.
set -euo pipefail

ZERO=0000000000000000000000000000000000000000
refused=()
pushed=()
while read -r _local_ref local_sha remote_ref _remote_sha; do
  case "$remote_ref" in
    refs/heads/master | refs/tags/*)
      refused+=("${remote_ref#refs/*/}")
      [ "$local_sha" = "$ZERO" ] || pushed+=("$local_sha")
      ;;
  esac
done

if [ "${OPENDAISUGI_STEWARD_PUSH:-}" = 1 ]; then
  [ "${#pushed[@]}" -gt 0 ] || exit 0
  stop() {
    echo "pre-push: not pushed. $1" >&2
    exit 1
  }
  root=$(git rev-parse --show-toplevel 2>/dev/null) || stop "this is not a clone with files to check."
  head=$(git rev-parse --verify -q HEAD) || stop "nothing is checked out."
  for sha in "${pushed[@]}"; do
    [ "$(git rev-parse --verify -q "$sha^{commit}")" = "$head" ] ||
      stop "check out the commit you push, so the leak check reads its files."
  done
  git diff --quiet HEAD -- || stop "a tracked file has changes; the leak check would read them."
  [ -f "$root/scripts/scrub_public_check.py" ] || stop "this clone has no leak check."
  python3 "$root/scripts/scrub_public_check.py" >&2 || stop "the leak check did not pass."
  exit 0
fi

if [ "${#refused[@]}" -gt 0 ]; then
  echo "pre-push: not pushed. ${refused[*]} is pushed by the steward, after the security review." >&2
  echo "pre-push: push a branch of your own and send the steward its head." >&2
  exit 1
fi
exit 0
