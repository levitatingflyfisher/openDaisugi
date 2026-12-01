# Canopy app

The phone and Linux desktop app for a Canopy daemon. It has four tabs: Inbox,
Chat, Floor and Connect. It starts in an offline demo, so you can look around
before you connect it to anything.

## Connect to your daemon

Open **Connect**, turn off the demo, and enter the daemon's host, port and
pairing token. Plain http is the default, and no certificate is needed.

The app looks up the host and checks the address it is about to use:

- **Localhost, your LAN and your tailnet** connect straight away.
- **Any other address** gets one question first, because your token and chat
  would travel unencrypted. Nothing is sent until you choose "Connect anyway".
  The app remembers that answer for that host and port.

A name such as `box.example.ts.net` connects without the question only when it
resolves to a tailnet address. If you serve the daemon over https, turn on "Use HTTPS" or
type `https://` before the host.

The app doesn't follow a redirect to another scheme, host or port.

## Develop

```sh
flutter pub get
flutter analyze
flutter test
```

`packaging/install-canopy.sh` installs the Linux launcher.
