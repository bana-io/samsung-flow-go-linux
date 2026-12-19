# `samsung-flow-go-linux`

Samsung Flow ported to Linux written in Go using **GTK 4 + Libadwaita** (`samsung-flow`) and a standalone headless background daemon (`samsung-flowd`).

## Screenshots

![00-devices-tab-not-connected.png](./docs/screenshots/00-devices-tab-not-connected.png)
![01-devices-tab-connecting.png](./docs/screenshots/01-devices-tab-connecting.png)
![03-devices-tab-connected.png](./docs/screenshots/03-devices-tab-connected.png)
![04-devices-tab-disconnected-but-registered.png](./docs/screenshots/04-devices-tab-disconnected-but-registered.png)
![05-notifications-tab.png](./docs/screenshots/05-notifications-tab.png)
![06-flow-tab.png](./docs/screenshots/06-flow-tab.png)
![07-settings-tab.png](./docs/screenshots/07-settings-tab.png)

## Features

- **Discovery & Transports**:
  - **Wi-Fi / LAN**: Encrypted UDP broadcast/reply (`45919` / `45920`) and mDNS (`_samsungflowauth._tcp.local`, `_samsungflownoti._tcp.local`).
  - **Bluetooth RFCOMM**: Native Linux `AF_BLUETOOTH` / `BTPROTO_RFCOMM` sockets + headless BlueZ D-Bus discovery (`org.bluez`).
- **Pairing & Cryptographic Session (`4.9.1902.0` `v15` + Legacy `<v15`)**:
  - NIST P-256 ECDH SPKI exchange with `v15` `SecureSecretUsage` nonce commitment, 6-digit passkey verification, and `AuthCDF` 48-byte `sessionKey` wrapping/unwrapping.
  - Encrypted post-auth `FlowMessage` session (`AES-128-CBC/PKCS7`, 15s `0xFFFE` keepalives, 45s watchdog, and 65s auto-reconnection).
- **Flow History / Shared Stream**:
  - Bidirectional Text, URL (with OpenGraph title/description previews), single-file, multi-file, and folder transfers (`AES-128-CTR` dynamic-IV dual-socket streaming with `.part` resume offsets), plus drag-and-drop onto the GTK 4 window and `samsung-flow share` CLI.
- **Notifications, Calls, Alarms & Inline Replies**:
  - Real-time phone notification mirroring, icon hash caching & badge compositing, Linux `org.freedesktop.Notifications` desktop banners, split-view conversation threads with inline replies, per-app mute, incoming call alerts, and alarm dismiss/snooze.
- **Bidirectional Clipboard Sync**:
  - Syncs text, PNG images, and HTML fragments over a dedicated `CLIPBOARD` `AES-128-CTR` socket with loop suppression (`GdkClipboard` + Wayland `wl-copy` / X11 `xclip`).

## System Dependencies (Linux)

Build and runtime require standard C development headers for `gtk4`, `libadwaita-1`, `sqlite3`, and `gio-2.0`:

- **Fedora / RHEL**: `sudo dnf install gcc pkgconf-pkg-config gtk4-devel libadwaita-devel sqlite-devel`
- **Ubuntu / Debian**: `sudo apt install build-essential pkg-config libgtk-4-dev libadwaita-1-dev libsqlite3-dev`
- **Arch Linux**: `sudo pacman -S base-devel pkgconf gtk4 libadwaita sqlite`

## Build, Test & Run

```bash
make all          # Runs gofmt check, go vet, race-enabled tests, and builds binaries into ./bin/
./bin/samsung-flowd &
./bin/samsung-flow
```

**NOTE:**

1. Launching `./bin/samsung-flow` automatically starts `samsung-flowd` in the background if it is not already listening on `$XDG_RUNTIME_DIR/samsung-flow/daemon.sock`.
2. When developing you should use a flow like `make all; pkill samsung-flowd; ./bin/samsung-flow`.

### CLI Usage

```bash
./bin/samsung-flow status
./bin/samsung-flow share ./photo.jpg ./Documents/ReportFolder
./bin/samsung-flow share "https://www.samsung.com/my/apps/samsung-flow"
./bin/samsung-flow connect
./bin/samsung-flow disconnect
```

### Optional `systemd --user` Background Service

```bash
install -Dm755 bin/samsung-flowd ~/.local/bin/samsung-flowd
install -Dm755 bin/samsung-flow ~/.local/bin/samsung-flow
install -Dm644 packaging/systemd/samsung-flowd.service ~/.config/systemd/user/samsung-flowd.service
install -Dm644 packaging/desktop/io.bana.SamsungFlow.desktop ~/.local/share/applications/io.bana.SamsungFlow.desktop
systemctl --user daemon-reload
systemctl --user enable --now samsung-flowd.service
```

## Porting Documentation

Detailed architecture and wire-protocol notes for each porting iteration are recorded in [`./docs/porting/`](./docs/porting/):

- [`01.md`](./docs/porting/01.md) — Cryptographic primitives, UDP/mDNS discovery, and `v15`/legacy ECDH authentication
- [`02.md`](./docs/porting/02.md) — SQLite store, encrypted `FlowMessage` session channel, reconnector, and Bluetooth RFCOMM
- [`03.md`](./docs/porting/03.md) — Flow History file/folder/text/URL sharing, notifications/calls/alarms/replies, and clipboard sync
- [`04.md`](./docs/porting/04.md) — `samsung-flowd` background daemon, Unix IPC, and systemd user unit
- [`05.md`](./docs/porting/05.md) — GTK 4 + Libadwaita desktop UI, CGo wrapper, CLI share target, and desktop integration

## License

[`./LICENSE`](./LICENSE)

## AI

I got a lot of help from Google's Gemini Carbon and Neon models. They managed to get this working in less than 3 hours.
