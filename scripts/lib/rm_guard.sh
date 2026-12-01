# rm_guard.sh: the one way openDaisugi's shell scripts remove a tree.
#
#   . "$REPO_ROOT/scripts/lib/rm_guard.sh"
#   guarded_rm_rf PATH...                 # each PATH passes the checks below
#   guarded_rm_rf --under BASE PATH...    # and each sits strictly under BASE
#   guarded_rm_rf --owned PATH...         # and each is new, empty or claimed
#   guarded_rm_rf --checkout-ok PATH...   # a clone the script made itself
#   guard_owned DIR                       # 0 when DIR is new, empty or claimed
#   guard_claim DIR...                    # make DIR and mark it as this script's
#
# A path is refused, and nothing at all is removed, when it is empty or
# relative, holds a . or .. segment, or, once symlinks are resolved, is the
# root, a top-level directory, $HOME or one of its parents, or holds a .git
# within three levels (a checkout, or a folder of checkouts) unless the caller
# says --checkout-ok. Doubled slashes are read as one.
#
# A path that comes from the environment or an argument also takes --owned: it
# is removed only when it does not exist, is empty, or holds the marker that
# guard_claim wrote when the script made it. A shared scratch or code folder
# named by mistake has no marker, so it stops here. Exit status 2 on a refusal.

RM_GUARD_MARKER=.rm-guard-owner

_rm_guard_refuse() { # PATH WHY
  printf 'guarded_rm_rf: refusing %s: %s\n' "${1:-<empty>}" "$2" >&2
  return 2
}

_rm_guard_check() { # BASE CHECKOUT_OK OWNED PATH
  local base=$1 checkout_ok=$2 owned=$3 p=$4 real home
  case $p in
    "") _rm_guard_refuse "$p" "an empty path"; return ;;
    /*) ;;
    *) _rm_guard_refuse "$p" "a relative path"; return ;;
  esac
  case $p in
    */./* | */. | */../* | */..) _rm_guard_refuse "$p" "a . or .. segment"; return ;;
  esac
  real=$(realpath -m -- "$p") || { _rm_guard_refuse "$p" "it cannot be resolved"; return; }
  case $real in
    /*/*) ;;
    *) _rm_guard_refuse "$p" "it is the root or a top-level directory ($real)"; return ;;
  esac
  if [ -n "${HOME:-}" ]; then
    home=$(realpath -m -- "$HOME")
    case "${home%/}/" in
      "$real"/*) _rm_guard_refuse "$p" "it is \$HOME or a parent of it ($real)"; return ;;
    esac
  fi
  if [ -z "$checkout_ok" ] && [ -d "$real" ] &&
    [ -n "$(find "$real" -maxdepth 3 -name .git -print -quit 2>/dev/null)" ]; then
    _rm_guard_refuse "$p" "it is or holds a git checkout"
    return
  fi
  if [ -n "$owned" ] && [ -e "$real" ] && [ ! -e "$real/$RM_GUARD_MARKER" ] &&
    [ -n "$(find "$real" -mindepth 1 -maxdepth 1 -print -quit 2>/dev/null)" ]; then
    _rm_guard_refuse "$p" "it holds files no openDaisugi script marked as its own; remove it yourself or name an empty folder"
    return
  fi
  if [ -n "$base" ]; then
    case $base in
      /?*) ;;
      *) _rm_guard_refuse "$p" "its base ${base:-<empty>} is not an absolute directory"; return ;;
    esac
    case $real in
      "$(realpath -m -- "$base")"/?*) ;;
      *) _rm_guard_refuse "$p" "it is not under $base"; return ;;
    esac
  fi
  return 0
}

guarded_rm_rf() { # [--under BASE] [--owned] [--checkout-ok] PATH...
  local base="" checkout_ok="" owned="" p
  while :; do
    case ${1:-} in
      --under)
        [ $# -ge 2 ] || { _rm_guard_refuse "" "--under needs a base"; return; }
        base=$2
        shift 2
        ;;
      --owned)
        owned=1
        shift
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
    _rm_guard_check "$base" "$checkout_ok" "$owned" "$p" || return 2
  done
  rm -rf -- "$@"
}

guard_owned() { # DIR: 0 when DIR is new, empty or claimed (it may hold the script's own clones)
  _rm_guard_check "" 1 1 "$1"
}

guard_claim() { # DIR...: make each and mark it, so a later --owned run may remove it
  local d
  for d in "$@"; do
    mkdir -p -- "$d" || return
    printf 'made by %s; guarded_rm_rf --owned may remove this folder\n' "${0##*/}" >"$d/$RM_GUARD_MARKER" || return
  done
}
