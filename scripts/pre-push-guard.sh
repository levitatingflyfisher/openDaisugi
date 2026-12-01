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
set -euo pipefail

if [ "${OPENDAISUGI_STEWARD_PUSH:-}" = 1 ]; then
  exit 0
fi

refused=()
while read -r _local_ref _local_sha remote_ref _remote_sha; do
  case "$remote_ref" in
    refs/heads/master | refs/tags/*) refused+=("${remote_ref#refs/*/}") ;;
  esac
done

if [ "${#refused[@]}" -gt 0 ]; then
  echo "pre-push: not pushed. ${refused[*]} is pushed by the steward, after the security review." >&2
  echo "pre-push: push a branch of your own and send the steward its head." >&2
  exit 1
fi
exit 0
