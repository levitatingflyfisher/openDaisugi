# Isometric Canopy

Isometric Canopy is a zero-dependency 2.5D isometric workspace map, Kyoto garden skin, and terminal shadow for `openDaisugi`, `PandoR2 Memory`, and `Willow Multiplayer`.

It runs on Python 3.12+ using only the standard library and maps any folder of git repositories into an interactive isometric village with live branch/dirty badges, multi-harness session discovery, Pando tree drill-down, and optional Steward dispatch.

## Quick start (any machine)

```bash
python3 isometric-canopy/canopy_daemon.py --root ~/code --port 8096
```

Open `http://127.0.0.1:8096/` in your browser.

- Point `--root` at any directory of projects (defaults to the current working directory).
- Switch visual skins inside the UI (`/skin kyoto` or the skin picker) or switch lenses (`/lens kanban`, `/lens pando`, `/lens tree`).
- Run with Warden off for exploration (`--warden off`, default) or enforce Z3 checks (`--warden enforce`).

## Terminal shadow (optional)

Sync focus bidirectionally between your terminal and the browser map:

```bash
python3 isometric-canopy/coppice_shadow.py --root ~/code --list
python3 isometric-canopy/coppice_shadow.py --root ~/code
```

## Sparse checkout (Isometric Canopy only)

If you only want `isometric-canopy` without the rest of the repository:

```bash
git clone --filter=blob:none --sparse https://github.com/levitatingflyfisher/openDaisugi.git
cd openDaisugi
git sparse-checkout set isometric-canopy
python3 isometric-canopy/canopy_daemon.py --root ~/code --port 8096
```
