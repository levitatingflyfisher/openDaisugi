# Coppice Canopy Android APK + Gemini 4 Live Voice Mode Plan

## 1. Objective

Deliver a dedicated, local-first **Coppice Canopy Android APK** (targeting both handheld Android phones and Meta Quest 3 / Horizon OS headsets) with an optional **Gemini 4 Live Voice Mode** that lets the operator stroll through the Canopy garden, talk directly to the active starter pack or custom `SOUL.md` residents (such as Planner, Builder, Lab Scientist, or Ops Steward), and approve Warden asks hands-free while keeping a zero-cloud local voice fallback active at all times.

## 2. Android & Quest APK Shell Architecture

### Packaging Strategy
- **Primary wrapper:** Trusted Web Activity (TWA) / minimal Android WebView shell (Kotlin, ~350 LOC, zero bloated cross-platform runtimes) loading the existing Coppice unified web UI (`https://<tailnet-host>:8443/?view=canopy&vr=1`) directly from the owner's machine over Tailscale HTTPS.
- **Offline boot & pairing:**
  1. First launch opens a native camera QR scanner (`CameraX` + ZXing) to scan the `coppice web token --qr` code, saving the bearer token in Android `EncryptedSharedPreferences` (Keystore-backed AES-256-GCM) and exchanging it for an HttpOnly session cookie on `/api/login`.
  2. Supports both **Tailscale HTTPS** (automatic MagicDNS TLS certs via `coppice web serve --tls tailscale`) and **Local CA HTTPS** (pinning the user's `coppice` root CA inside Android `network_security_config.xml` for air-gapped LAN use).
- **Quest VR / Horizon OS Ergonomics:**
  - Launches in landscape spatial window mode (`android:resizeableActivity="true"`, `1440x900` logical density, arm's-length 18px base typography).
  - Enforces `>= 48px` hit targets across every toolbar control, skin toggle, zoom button, legend pill, and Steward Transmission Drawer card so hand-tracking pinch and controller raycast selection never miss.
  - Exposes a one-tap **VR Comfort** toggle (`?vr=1` or persisted in `localStorage`) that enlarges Canopy HUD text, pads touch/gaze hit boxes to `>= 52px`, and pins the slide-over Steward Transmission Drawer cleanly on the right edge without blocking the garden center.

## 3. Gemini 4 Live Voice Mode Architecture

### Dual-Path Voice Pipeline (Cloud Live + Local Private Fallback)
```text
[Android / Quest Mic (16 kHz PCM16, AEC + NS)]
       |
       +---> Mode A (Optional): Gemini 4 Live Bidirectional WebSocket / WebRTC
       |        - Full-duplex barge-in speech-to-speech (~250-400 ms turn latency)
       |        - Grounded on bounded Coppice state snapshot + Willow room summaries
       |        - Tool calls NEVER execute directly: routed through Coppice /api/ask
       |          and the external fail-closed Warden (explicit voice + tap confirm
       |          required for permanent-tier actions)
       |
       +---> Mode B (Default Local / Offline): Coppice Local Voice Bridge
                - Streams audio to `daisugi voice serve` over Tailscale
                - Local STT (Whisper / Moonshine / Sherpa-ONNX)
                - Steward / Consultant reply (Sprig FreeHand or local Ollama/llama-server)
                - Local TTS (Kokoro-82M / Piper) returned as Opus/WAV stream
```

### Security & Safety Invariants
1. **Fail-closed Warden boundary:** Voice transcripts can propose actions or inspect status, never bypass `DaisugiWarden`. Permanent-tier approvals still require explicit confirmation (`Approve command` tap or typed pane name).
2. **Zero secret leakage:** Ephemeral Gemini 4 Live session tokens are minted server-side by Coppice (never embedded in the APK). OpenRouter OAuth PKCE (`S256`) provisions scoped keys directly into local config without clipboard or shell-history exposure.
3. **Explicit mic indicator & push-to-talk:** Default mode is push-to-talk (or hardware volume/controller trigger) with an unmistakable live audio badge in the Steward Transmission Drawer; wake-word listening stays strictly opt-in and runs locally on-device.

## 4. Phased Delivery Milestones

1. **Phase 1 (Shipped in Wave 5):**
   - `>= 48px` Canopy Quest VR controls, VR Comfort arm's-length typography mode, and slide-over Residents Drawer with 3 public hi-bit pixel starter packs (`software-factory`, `research-lab`, `craft-studio`) plus runtime `~/.opendaisugi/personas/` overlay support.
   - `GET /api/backends/discover` parallel 40 ms loopback runtime probes + CLI discovery + OpenRouter PKCE / Gemini 4 Live Voice settings notes.
2. **Phase 2 (Android/Quest APK Wrapper):**
   - Minimal Gradle Kotlin shell under `clients/android-canopy/` with QR pairing, Tailscale/local-CA TLS trust, foreground audio service for push-to-talk, and Quest Horizon OS manifest flags.
   - Verified on local Android emulator (`android-emulator` skill) and sideloaded on Quest via `adb install`.
3. **Phase 3 (Gemini 4 Live WebSocket Relay in Coppice):**
   - Add `/api/voice/live` authenticated WebSocket endpoint in `coppice/internal/web/` that bridges PCM16/Opus frames to Gemini 4 Live when configured, with automatic failover to local Whisper + Kokoro when offline or when privacy mode is toggled on.
   - Inject live Steward & consultant transcripts straight into the Canopy Transmission Drawer with matching hi-bit pixel portrait transitions.
