#!/usr/bin/env bash
# install-canopy.sh: User-space Linux Desktop installer for openDaisugi Canopy.
# Installs:
#   - ~/.local/bin/canopy-desktop           (desktop launcher connecting to canopy_daemon)
#   - ~/.local/share/applications/opendaisugi-canopy.desktop
#   - ~/.local/share/icons/hicolor/scalable/apps/opendaisugi-canopy.svg
#   - ~/.config/opendaisugi/canopy-desktop.env
#
# Supports --dry-run, --prefix, --host, --port, --token, --uninstall, and isolated $HOME installs.

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
. "${REPO_ROOT}/scripts/lib/rm_guard.sh"

DRY_RUN=0
UNINSTALL=0
FORCE_CONFIG=0
HOST="127.0.0.1"
PORT="8096"
TOKEN=""
SCHEME="http"
PREFIX="${HOME}/.local"
XDG_DATA_DIR="${XDG_DATA_HOME:-${HOME}/.local/share}"
XDG_CONFIG_DIR="${XDG_CONFIG_HOME:-${HOME}/.config}"
DAEMON_DIR="${REPO_ROOT}/isometric-canopy"
FLUTTER_BUNDLE="${REPO_ROOT}/apps/canopy-app/build/linux/x64/release/bundle"

usage() {
  cat <<'EOF'
Usage: install-canopy.sh [OPTIONS]

Install the openDaisugi Canopy Linux Desktop launcher and .desktop entry.

Options:
  --dry-run             Show every install step without modifying files
  --uninstall           Remove installed Canopy desktop files
  --prefix DIR          Install prefix for bin/lib (default: $HOME/.local)
  --host HOST           Default canopy_daemon host or Tailscale MagicDNS (default: 127.0.0.1)
  --port PORT           Default canopy_daemon port (default: 8096)
  --https               Use https:// instead of http://
  --token TOKEN         Optional Bearer token written to canopy-desktop.env
  --daemon-dir DIR      Path to isometric-canopy directory
  --force-config        Overwrite existing canopy-desktop.env
  -h, --help            Show this help message
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --dry-run)
      DRY_RUN=1
      shift
      ;;
    --uninstall)
      UNINSTALL=1
      shift
      ;;
    --force-config)
      FORCE_CONFIG=1
      shift
      ;;
    --prefix)
      PREFIX="$2"
      shift 2
      ;;
    --host)
      HOST="$2"
      shift 2
      ;;
    --port)
      PORT="$2"
      shift 2
      ;;
    --https)
      SCHEME="https"
      shift
      ;;
    --token)
      TOKEN="$2"
      shift 2
      ;;
    --daemon-dir)
      DAEMON_DIR="$2"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "Unknown option: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

BIN_DIR="${PREFIX}/bin"
LIB_DIR="${PREFIX}/lib/canopy-app"
APP_DIR="${XDG_DATA_DIR}/applications"
ICON_DIR="${XDG_DATA_DIR}/icons/hicolor/scalable/apps"
CONF_DIR="${XDG_CONFIG_DIR}/opendaisugi"

LAUNCHER_PATH="${BIN_DIR}/canopy-desktop"
DESKTOP_PATH="${APP_DIR}/opendaisugi-canopy.desktop"
ICON_PATH="${ICON_DIR}/opendaisugi-canopy.svg"
ENV_PATH="${CONF_DIR}/canopy-desktop.env"

log() {
  printf '[install-canopy] %s\n' "$*"
}

if [[ "${UNINSTALL}" -eq 1 ]]; then
  if [[ "${DRY_RUN}" -eq 1 ]]; then
    log "[dry-run] Would remove: ${LAUNCHER_PATH}"
    log "[dry-run] Would remove: ${DESKTOP_PATH}"
    log "[dry-run] Would remove: ${ICON_PATH}"
    log "[dry-run] Would remove: ${LIB_DIR}"
    exit 0
  fi
  rm -f "${LAUNCHER_PATH}" "${DESKTOP_PATH}" "${ICON_PATH}"
  guarded_rm_rf "${LIB_DIR}"
  log "Removed Canopy desktop launcher and .desktop entry (config kept at ${ENV_PATH})."
  exit 0
fi

if [[ "${DRY_RUN}" -eq 1 ]]; then
  log "[dry-run] Target launcher: ${LAUNCHER_PATH}"
  log "[dry-run] Target .desktop: ${DESKTOP_PATH}"
  log "[dry-run] Target SVG icon: ${ICON_PATH}"
  log "[dry-run] Target env file: ${ENV_PATH} (${SCHEME}://${HOST}:${PORT})"
  if [[ -x "${FLUTTER_BUNDLE}/canopy_app" ]]; then
    log "[dry-run] Would copy native Linux Flutter bundle from ${FLUTTER_BUNDLE} to ${LIB_DIR}"
  else
    log "[dry-run] Native Flutter Linux bundle not prebuilt; launcher will use Chromium/Brave --app desktop window or xdg-open."
  fi
  log "[dry-run] No files written. Complete."
  exit 0
fi

mkdir -p "${BIN_DIR}" "${APP_DIR}" "${ICON_DIR}" "${CONF_DIR}"

if [[ -x "${FLUTTER_BUNDLE}/canopy_app" ]]; then
  guarded_rm_rf "${LIB_DIR}"
  mkdir -p "${LIB_DIR}"
  cp -a "${FLUTTER_BUNDLE}/." "${LIB_DIR}/"
  log "Installed native Flutter Linux desktop bundle to ${LIB_DIR}"
fi

cat > "${ICON_PATH}" <<'EOF'
<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 128 128" role="img" aria-label="Canopy">
  <rect width="128" height="128" rx="24" fill="#FAF7F2"/>
  <rect x="6" y="6" width="116" height="116" rx="19" fill="none" stroke="#E2DBD0" stroke-width="3"/>
  <path d="M64 24 L98 54 L84 54 L104 76 L76 76 L76 102 L52 102 L52 76 L24 76 L44 54 L30 54 Z" fill="#285943"/>
  <circle cx="64" cy="48" r="5" fill="#FAF7F2"/>
</svg>
EOF

cat > "${LAUNCHER_PATH}" <<EOF
#!/usr/bin/env bash
# canopy-desktop: Desktop client launcher for openDaisugi canopy_daemon.
set -euo pipefail

CONF_FILE="\${XDG_CONFIG_HOME:-\${HOME}/.config}/opendaisugi/canopy-desktop.env"
if [[ -f "\${CONF_FILE}" ]]; then
  # shellcheck disable=SC1090
  source "\${CONF_FILE}"
fi

CANOPY_SCHEME="\${CANOPY_SCHEME:-${SCHEME}}"
CANOPY_HOST="\${CANOPY_HOST:-${HOST}}"
CANOPY_PORT="\${CANOPY_PORT:-${PORT}}"
CANOPY_TOKEN="\${CANOPY_TOKEN:-}"
CANOPY_DAEMON_DIR="\${CANOPY_DAEMON_DIR:-${DAEMON_DIR}}"
NATIVE_BIN="${LIB_DIR}/canopy_app"

CHECK_ONLY=0
DRY_RUN=0
SANDBOX=0

while [[ \$# -gt 0 ]]; do
  case "\$1" in
    --check)
      CHECK_ONLY=1
      shift
      ;;
    --dry-run)
      DRY_RUN=1
      shift
      ;;
    --sandbox)
      SANDBOX=1
      shift
      ;;
    --host)
      CANOPY_HOST="\$2"
      shift 2
      ;;
    --port)
      CANOPY_PORT="\$2"
      shift 2
      ;;
    --https)
      CANOPY_SCHEME="https"
      shift
      ;;
    --token)
      CANOPY_TOKEN="\$2"
      shift 2
      ;;
    -h|--help)
      echo "Usage: canopy-desktop [--check] [--dry-run] [--sandbox] [--host HOST] [--port PORT] [--https] [--token TOKEN]"
      exit 0
      ;;
    *)
      shift
      ;;
  esac
done

BASE_URL="\${CANOPY_SCHEME}://\${CANOPY_HOST}:\${CANOPY_PORT}"
STATE_URL="\${BASE_URL}/api/v1/state"
STATE_DIR="\${XDG_STATE_HOME:-\${HOME}/.local/state}/opendaisugi"
TOKEN_FILE="\${STATE_DIR}/canopy-desktop.token"
# The token of the sandbox daemon that this launcher started earlier.
if [[ -z "\${CANOPY_TOKEN}" && -f "\${TOKEN_FILE}" ]] && [[ "\${CANOPY_HOST}" == "127.0.0.1" || "\${CANOPY_HOST}" == "localhost" ]]; then
  CANOPY_TOKEN="\$(<"\${TOKEN_FILE}")"
fi

probe_daemon() {
  if command -v curl >/dev/null 2>&1; then
    # On stdin: any user of the machine can read a command's arguments.
    printf 'Authorization: Bearer %s\\n' "\${CANOPY_TOKEN}" | curl -fsS --max-time 2 -H @- "\${STATE_URL}" >/dev/null 2>&1
    return \$?
  fi
  return 1
}

if [[ "\${CHECK_ONLY}" -eq 1 ]]; then
  echo "canopy-desktop config: \${BASE_URL}"
  if [[ -x "\${NATIVE_BIN}" ]]; then
    echo "client: native-flutter (\${NATIVE_BIN})"
  else
    echo "client: desktop-web-app (chromium/brave --app or xdg-open)"
  fi
  if probe_daemon; then
    echo "daemon: reachable (\${STATE_URL})"
  else
    echo "daemon: not running at \${STATE_URL} (use --sandbox or start canopy_daemon.py)"
  fi
  exit 0
fi

if [[ "\${SANDBOX}" -eq 1 && ( "\${CANOPY_HOST}" == "127.0.0.1" || "\${CANOPY_HOST}" == "localhost" ) ]]; then
  if ! probe_daemon && [[ -f "\${CANOPY_DAEMON_DIR}/canopy_daemon.py" ]]; then
    if [[ "\${DRY_RUN}" -eq 1 ]]; then
      echo "[dry-run] Would start: python3 \${CANOPY_DAEMON_DIR}/canopy_daemon.py --dry-run --port \${CANOPY_PORT}"
    else
      (umask 077; mkdir -p "\${STATE_DIR}")
      if [[ -z "\${CANOPY_TOKEN}" ]]; then
        CANOPY_TOKEN="\$(python3 -I -c 'import secrets; print(secrets.token_urlsafe(24))')"
        (umask 077; printf '%s\\n' "\${CANOPY_TOKEN}" >"\${TOKEN_FILE}")
      fi
      (
        umask 077
        rm -f "\${STATE_DIR}/canopy-daemon.log"
        CANOPY_TOKEN="\${CANOPY_TOKEN}" nohup python3 "\${CANOPY_DAEMON_DIR}/canopy_daemon.py" --dry-run --port "\${CANOPY_PORT}" >"\${STATE_DIR}/canopy-daemon.log" 2>&1 &
      )
      for _ in 1 2 3 4 5 6 7 8 9 10; do
        probe_daemon && break
        sleep 0.5
      done
    fi
  fi
fi

if [[ -x "\${NATIVE_BIN}" ]]; then
  if [[ "\${DRY_RUN}" -eq 1 ]]; then
    echo "[dry-run] Would exec: \${NATIVE_BIN}"
    exit 0
  fi
  # The app reads these over its saved connection.
  export CANOPY_SCHEME CANOPY_HOST CANOPY_PORT CANOPY_TOKEN
  exec "\${NATIVE_BIN}"
fi

APP_URL="\${BASE_URL}/"
if [[ "\${DRY_RUN}" -eq 0 && -n "\${CANOPY_TOKEN}" ]] && probe_daemon; then
  # A private page that goes to the daemon's start link, which keeps the token
  # out of the browser's arguments. A token the daemon refuses is not passed
  # on: it would replace a good one that the page already has.
  (umask 077; mkdir -p "\${STATE_DIR}"; rm -f "\${STATE_DIR}/canopy-open.html")
  CANOPY_TOKEN="\${CANOPY_TOKEN}" BASE_URL="\${BASE_URL}" python3 -I - "\${STATE_DIR}/canopy-open.html" <<'PAGE'
import html, os, sys, urllib.parse
url = os.environ["BASE_URL"] + "/#token=" + urllib.parse.quote(os.environ["CANOPY_TOKEN"], safe="")
with os.fdopen(os.open(sys.argv[1], os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600), "w") as page:
    page.write(f'<!doctype html><title>Canopy</title><meta http-equiv="refresh" content="0;url={html.escape(url)}">')
PAGE
  APP_URL="file://\${STATE_DIR}/canopy-open.html"
fi
for browser in chromium chromium-browser google-chrome brave brave-browser; do
  if command -v "\${browser}" >/dev/null 2>&1; then
    if [[ "\${DRY_RUN}" -eq 1 ]]; then
      echo "[dry-run] Would exec: \${browser} --app=\${APP_URL} --class=opendaisugi-canopy"
      exit 0
    fi
    exec "\${browser}" "--app=\${APP_URL}" --class=opendaisugi-canopy
  fi
done

if [[ "\${DRY_RUN}" -eq 1 ]]; then
  echo "[dry-run] Would exec: xdg-open \${APP_URL}"
  exit 0
fi
exec xdg-open "\${APP_URL}"
EOF
chmod 0755 "${LAUNCHER_PATH}"

if [[ ! -f "${ENV_PATH}" || "${FORCE_CONFIG}" -eq 1 ]]; then
  cat > "${ENV_PATH}" <<EOF
# openDaisugi Canopy Linux Desktop client settings
CANOPY_SCHEME="${SCHEME}"
CANOPY_HOST="${HOST}"
CANOPY_PORT="${PORT}"
CANOPY_TOKEN="${TOKEN}"
CANOPY_DAEMON_DIR="${DAEMON_DIR}"
EOF
  chmod 0600 "${ENV_PATH}"
fi

cat > "${DESKTOP_PATH}" <<EOF
[Desktop Entry]
Type=Application
Version=1.0
Name=Canopy
GenericName=openDaisugi Workshop Client
Comment=Priority stream, multimodal Gemini chat, and AAA Kyoto-Workshop Floor for canopy_daemon
Exec=${LAUNCHER_PATH}
Icon=opendaisugi-canopy
Terminal=false
Categories=Development;
StartupNotify=true
StartupWMClass=opendaisugi-canopy
EOF

if command -v update-desktop-database >/dev/null 2>&1; then
  update-desktop-database "${APP_DIR}" >/dev/null 2>&1 || true
fi

log "Installed Canopy desktop launcher: ${LAUNCHER_PATH}"
log "Installed desktop entry:          ${DESKTOP_PATH}"
log "Installed SVG icon:               ${ICON_PATH}"
log "Configured daemon endpoint:       ${SCHEME}://${HOST}:${PORT} (${ENV_PATH})"
log "Run '${LAUNCHER_PATH} --check' to verify connection status."
