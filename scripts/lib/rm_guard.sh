# rm_guard.sh: the one way openDaisugi's shell scripts remove a tree.
#
#   . "$REPO_ROOT/scripts/lib/rm_guard.sh"
#   guarded_rm_rf PATH...                 # each PATH passes the checks below
#   guarded_rm_rf --under BASE PATH...    # and each sits strictly under BASE
#   guarded_rm_rf --checkout-ok PATH...   # a clone the script made itself
#
# A path is refused, and nothing at all is removed, when it is empty,
# relative, holds a . or .. segment, is / or a top-level directory, is $HOME
# or one of its parents, or is a git checkout (it holds .git) unless the
# caller says --checkout-ok. Doubled slashes are read as one. A variable that
# a sourced script or the environment set to the wrong place stops here
# instead of reaching rm. Exit status 2 on a refusal.

_rm_guard_refuse() { # PATH WHY
  printf 'guarded_rm_rf: refusing %s: %s\n' "${1:-<empty>}" "$2" >&2
  return 2
}

_rm_guard_check() { # BASE CHECKOUT_OK PATH
  local base=$1 checkout_ok=$2 p=$3
  case $p in
    "") _rm_guard_refuse "$p" "an empty path"; return ;;
    /*) ;;
    *) _rm_guard_refuse "$p" "a relative path"; return ;;
  esac
  while [[ $p == *//* ]]; do p=${p//\/\//\/}; done
  case $p in
    */./* | */. | */../* | */..) _rm_guard_refuse "$p" "a . or .. segment"; return ;;
  esac
  p=${p%/}
  case $p in
    "" | /*/*) ;;
    *) _rm_guard_refuse "${p:-/}" "the root or a top-level directory"; return ;;
  esac
  [ -n "$p" ] || { _rm_guard_refuse / "the root"; return; }
  if [ -n "${HOME:-}" ]; then
    case "${HOME%/}/" in
      "$p"/*) _rm_guard_refuse "$p" "\$HOME or a parent of it"; return ;;
    esac
  fi
  if [ -z "$checkout_ok" ] && [ -e "$p/.git" ]; then
    _rm_guard_refuse "$p" "a git checkout"
    return
  fi
  if [ -n "$base" ]; then
    case ${base%/} in
      /?*) ;;
      *) _rm_guard_refuse "$p" "its base ${base:-<empty>} is not an absolute directory"; return ;;
    esac
    case $p in
      "${base%/}"/?*) ;;
      *) _rm_guard_refuse "$p" "it is not under $base"; return ;;
    esac
  fi
  return 0
}

guarded_rm_rf() { # [--under BASE] [--checkout-ok] PATH...
  local base="" checkout_ok="" p
  while :; do
    case ${1:-} in
      --under)
        [ $# -ge 2 ] || { _rm_guard_refuse "" "--under needs a base"; return; }
        base=$2
        shift 2
        ;;
      --checkout-ok)
        checkout_ok=1
        shift
        ;;
      *) break ;;
    esac
  done
  [ $# -gt 0 ] || { _rm_guard_refuse "" "no path given"; return; }
  for p in "$@"; do
    _rm_guard_check "$base" "$checkout_ok" "$p" || return 2
  done
  rm -rf -- "$@"
}
