# Hermes Agent on Xiaomi Xring O3 Tablet & YingtianBridge for macOS

[简体中文](README.md) · [Architecture & Implementation (ZH)](ARCHITECTURE_AND_IMPLEMENTATION.md) · [Bridge Guide (ZH)](YingtianBridge/README.md) · [Overview Notes (ZH)](SHOWCASE.md)

This repository open-sources a personal two-end setup combining an always-on, non-root Android tablet agent with a controlled macOS gateway for local code repositories and MCP tools. You can use it as an end-to-end reference or extract individual parts.

## What This Project Does

1. **Always-on tablet automation without taking over your main screen:** Runs `Hermes Agent` continuously on a locked-bootloader, non-root Xiaomi Pad 9 Pro Max (Xring O3). It spins up a separate `2272×3408` off-screen virtual display to operate Android apps in the background while you keep using the physical screen for video, calls, or typing without focus conflicts. It reads trimmed accessibility trees (~68% smaller payload), falls back to local on-device OCR for mini-program canvases or chat images, keeps the system alive under a dimmed wake-lock, automatically rediscovers randomized loopback Wireless Debugging ports after reboots or network changes, unlocks the PIN pad by computing view offsets, halts immediately on `FLAG_SECURE` payment/password screens, and compiles native C / Java helpers on the tablet (`clang`, `javac + d8`) when hitting OS quirks (such as dynamically swapping `Alt` and `⌘` on a physical keyboard only while a remote-desktop app is in the foreground).
2. **Remote read access to Mac codebases and local business context over mobile hotspots:** Connects the tablet to an office or home Mac through an encrypted tunnel to browse and search explicitly allowlisted project subdirectories (supporting deterministic pagination across 50,000-entry folders and `2 MiB` chunked file reads), alongside optional read-only queries against a local PostgreSQL role-memory index, a single pinned WeChat conversation, and an enterprise SCM server—without opening public ports on the Mac or copying host CLI credentials to the tablet.
3. **Tablet proposes changes, an isolated desktop model reviews, and a human approves with biometrics:** The tablet has no MCP verb to write files directly or run arbitrary shell commands on the Mac. Code or tool mutations must be submitted as proposals (patches), checked by an isolated review model context on the desktop, and explicitly confirmed once by the owner via Mac Touch ID (or a hardware-backed Android Keystore P-256 biometric signature on the tablet), with a baseline `SHA-256` compare-and-swap (CAS) check before writing to disk.

## Prerequisites & Setup Gap Check

Running the entire stack touches specific hardware, self-hosted WireGuard routing, and pre-existing desktop services. **It is not a self-contained script that runs end-to-end right after `git clone`.** Check the table below first to see how closely it matches your own setup:

| Requirement | What is needed and why | What still works without it |
| --- | --- | --- |
| **1. Android Tablet**<br>*(Required for tablet side)* | Tested on a retail Xiaomi Pad 9 Pro Max (Xring O3 / HyperOS 4 / Android 17, non-root) with `Termux`, the system `WireGuard` app, one-time `127.0.0.1` Wireless Debugging pairing, and an LLM API key configured for `Hermes Agent`. | Other Android devices can adapt the scripts, though `SystemUI` lock-screen view trees, hidden `DisplayManager` reflection signatures, and vendor background freezers will need adjustment. |
| **2. WireGuard Relay Server**<br>*(Required for cellular / WAN access)* | A Linux VPS with a public UDP port running standard `WireGuard`, where you have root access to register the Mac peer public key, add a `/32` (or `/128`) route, and enforce a single-port firewall forward rule that preserves the tablet's virtual source IP (no MASQUERADE NAT). No code from this repo runs on the server. | If you **only want the on-tablet agent, virtual display, and keyboard proxy** ([`pad_snapshot/`](pad_snapshot/)), you need neither a server nor a Mac. If your tablet and Mac already share a direct private WireGuard mesh, no extra relay is needed. |
| **3. Apple Silicon Mac**<br>*(Required for `YingtianBridge`)* | A Mac running `macOS 14+` with Xcode (Swift 6.3+), Go 1.26+, and Python 3 to build `YingtianBridge.app` and host the code directories you choose to expose. Enabling isolated analysis and patch review also requires a dedicated LLM API key or local Codex CLI. | Without a Mac, `YingtianBridge/` is unused, while [`pad_snapshot/`](pad_snapshot/) still runs standalone on the tablet. |
| **4. Pre-existing Local MCPs & Data Sources**<br>*(Optional, per binding)* | **This repo does not bundle a WeChat database extractor, a role-memory indexer, or an ERP backend.** Its "read-only quick bindings" only wrap services **already installed and working on your Mac**: ① *Role Memory* expects a local PostgreSQL database matching the `agent_memory` schema; ② *WeChat Read-Only* expects a compatible local read-only WeChat stdio MCP binary; ③ *SCM Read-Only* expects an enterprise SCM HTTPS `/mcp` endpoint supporting OAuth 2.0 PKCE. | **Not required for core project bridging:** leave MCP bindings empty and you still get full remote codebase browsing, search, Git status/diff, isolated multi-file analysis, and the proposal → independent review → Touch ID / biometric write workflow. |

---

The monorepo is split into two parts:
- **[pad_snapshot/](pad_snapshot/)**: Tablet-side runtime scripts, the UI automation and perception controller (`pad_ctl.py`), and device-compiled daemons written in Java (`VDisplay.java` → `vd.jar`) and C (`kb_proxy.c`) to work around Android 17 and HyperOS restrictions without root.
- **[YingtianBridge/](YingtianBridge/)**: The macOS control app (SwiftUI), the unprivileged Go core (`wireguard-go` + `gvisor/netstack` + mTLS 1.3 + `openat` file sandbox + proposal/review state machine), the tablet-side stdio MCP adapter (Python), and the isolated `Pad Chat` Android client extension (Kotlin).

![System Architecture](玄戒O3_平板自进化Agent架构图.png)

*Vector diagram (Chinese labels): [玄戒O3_平板自进化Agent架构图.svg](玄戒O3_平板自进化Agent架构图.svg)*

## Key Capabilities

- **Two-domain execution without root:** `Hermes Agent`, the `:9119` web dashboard, and local `RapidOCR` run inside Termux user space. Privileged screen, virtual display, wake-lock, and `/dev/uinput` helpers run under `shell (UID 2000)` over a `127.0.0.1` wireless debugging TLS loopback connection.
- **Background `2272×3408` virtual display:** `VDisplay.java` uses pure reflection (compiled directly on the tablet with `javac` + `d8`, without an Android SDK `android.jar`) to create an off-screen virtual display (`HermesVD`), dump per-display accessibility trees on a dedicated `HandlerThread`, and capture frames via `ImageReader` (since Android 17 `screencap -d` rejects virtual display IDs). The physical screen stays free for normal use while the agent operates apps in the background.
- **Compact tree reading with local OCR fallback:** `pad_ctl.py` strips empty layout containers from accessibility dumps, reducing a typical complex screen from ~`21 KB` to ~`6.8 KB`. When encountering mini-program canvases or chat image bubbles without accessibility nodes, it crops the target bounds and runs `ONNX Runtime + RapidOCR` locally on the 10-core Arm C1 CPU. Screens flagged with `FLAG_SECURE` (payment or password entry) halt automation immediately and return `HUMAN_REQUIRED`.
- **On-device compilation and anti-freeze recovery:** Termux ships with `clang`, `javac`, and `d8`, allowing native helpers to be written and rebuilt directly on the tablet. `boot-hermes.sh` scans `127.0.0.1` with 256 concurrent TLS `ClientHello` probes to rediscover randomized wireless debugging ports after reboots or network switches (~15 s), while `TermuxService` wake-locks and `netpolicy`/`deviceidle` allowlists prevent Xiaomi's `Aurogon` (`BpfNetMaps`) freezer from dropping background loopback and tunnel packets.
- **Foreground-aware physical keyboard proxy:** `pin_shortcut.sh` listens for screen-on `MiuiKeyboardManager` log events to stop HyperOS from hijacking `Win` and `Alt+Tab`. `kb_proxy.c` grabs the physical keyboard via `EVIOCGRAB`, clones it through `/dev/uinput`, and swaps `Alt ↔ Meta (Win)` only while a remote-desktop client (`com.netease.uuremote`) is the foreground activity—leaving macOS modifier settings untouched.
- **Embedded-WireGuard + mTLS 1.3 macOS gateway (`YingtianBridge`):** The tablet uses its system WireGuard client through an existing minimal-ACL relay node (single virtual IP and TCP port forwarding, no TLS termination) into a userspace `wireguard-go + gvisor/netstack` listener embedded inside the macOS app process. No macOS system VPN profile is installed, no routing tables or DNS settings are modified, and no public ports are opened on the Mac. Measured round-trip over a 5G phone hotspot is ~`220 ms` for mTLS handshake and ~`110–190 ms` for file/tool reads.
- **Scoped sandbox, read-only quick bindings, and human-confirmed writes:**
  - **Project files:** Subdirectory allowlists enforced via `openat + O_NOFOLLOW` and pinned directory inodes to block symlink traversal; `Fstatat`-based deterministic directory pagination up to `50,000` entries (`draft_*` sorted last) and `2 MiB` chunked UTF-8 reads.
  - **Read-only quick bindings:** Expose local role memory (direct Go PostgreSQL `READ ONLY` transactions with secret filtering and 4-file `stat` caching), single-chat WeChat search (macOS `sandbox-exec` denying network and disk writes, server-enforced `talker` lock, and a 60s warm process pool), and read-only SCM queries (independent OAuth 2.0 PKCE grant with in-memory token rotation and per-call TLS keep-alive)—without copying host CLI credentials.
  - **Proposal → isolated review → biometric confirmation:** The MCP transport exposes no direct file-write, policy-change, or self-approval verbs. Mutations are submitted as proposals, reviewed by a separate isolated model context (up to 4 authorized files / `256 KiB`), and executed only after the owner confirms via Mac Touch ID or a hardware-backed Android Keystore P-256 biometric signature, followed by a baseline `SHA-256` compare-and-swap (CAS) write and read-back verification.

## Repository Layout

```text
.
├── README.md                                 # Chinese documentation
├── README.en.md                              # English documentation
├── ARCHITECTURE_AND_IMPLEMENTATION.md        # Detailed internals and Android 17 / HyperOS notes (ZH)
├── SHOWCASE.md                               # Architecture walkthrough and use-case notes (ZH)
├── 玄戒O3_平板自进化Agent架构图.svg / .png     # Dual-end system architecture diagram
├── LICENSE                                   # Apache-2.0 License
│
├── pad_snapshot/                             # Tablet scripts, native daemon sources, redacted configs
│   ├── boot-hermes.sh                        # Zero-arg loopback TLS port discovery & daemon bootstrap
│   ├── bashrc / AGENTS.md                    # Termux environment setup & device operating rules
│   ├── config/                               # Redacted Hermes config and device memory samples
│   ├── patches/ChatPage.tsx.patch            # Web dashboard CJK IME (keyCode=229) & input bar patch
│   └── skills/pad-control/
│       ├── SKILL.md                          # Screen control skill specification
│       ├── references/                       # Technical notes on loopback daemons, virtual display, keyboard
│       └── scripts/
│           ├── pad_ctl.py                    # Loopback discovery, compact UI tree, OCR, dark mode, PIN unlock
│           ├── VDisplay.java / vd.jar        # Reflection-only virtual display, per-display dump & frame capture
│           ├── kb_proxy.c                    # EVIOCGRAB + uinput foreground-aware keyboard modifier proxy
│           └── pin_shortcut.sh               # Event-driven HyperOS shortcut-interception guard
│
└── YingtianBridge/                           # macOS gateway, Go core, and tablet bridge adapters (v1.1)
    ├── README.md                             # Bridge setup, pairing, authorization, and build instructions
    ├── cmd/bridge/                           # Go core subprocess (managed over anonymous stdio pipes)
    ├── cmd/role-search/                      # Offline single-role JSON snapshot read-only MCP server
    ├── internal/tunnel/                      # Userspace WireGuard + paired tablet virtual IP enforcement
    ├── internal/transport/                   # Mutual TLS 1.3 server, MCP router, /device P-256 signature verifier
    ├── internal/core/                        # openat file sandbox, 50k-entry pagination, review & CAS state machine
    ├── internal/downstream/                  # Seatbelt WeChat read-only sandbox + warm pool, PKCE OAuth SCM client
    ├── internal/rolememory/                  # Direct local PostgreSQL READ ONLY role-memory reader & stat cache
    ├── mac/                                  # macOS 14+ SwiftUI menu bar app, directory/MCP allowlists, review UI
    ├── pad/hermes/                           # Single tablet MCP entrypoint (bridge_stdio.py) & 6-class diagnostics
    ├── pad/native/                           # Standalone-package Pad Chat debug client (C' dual-sidecar & signing)
    ├── scripts/                              # Verification suite (check.sh) & atomic pad deployer (pad-deploy.sh)
    └── docs/                                 # Deployment runbooks, data boundaries, v1.1 contract & acceptance matrix
```

## Common Tablet Commands

One-time setup on the tablet: pair Wireless Debugging against `127.0.0.1` inside Termux, grant Termux notification permission (for its foreground wake-lock), and set battery usage for Termux to unrestricted.

```bash
# Rediscover randomized 127.0.0.1 TLS adbd port and start gateways + hardware daemons
~/boot-hermes.sh

# Dump compact UI tree from the physical screen (add --display vd for the virtual display)
/data/data/com.termux/files/usr/bin/python3 ~/.hermes/skills/pad-control/scripts/pad_ctl.py inspect --compact --brief

# Create a 2272x3408 background virtual display, launch an intent on it, inspect, and tear down
/data/data/com.termux/files/usr/bin/python3 ~/.hermes/skills/pad-control/scripts/pad_ctl.py vd
/data/data/com.termux/files/usr/bin/python3 ~/.hermes/skills/pad-control/scripts/pad_ctl.py intent --display vd --uri "https://example.com"
/data/data/com.termux/files/usr/bin/python3 ~/.hermes/skills/pad-control/scripts/pad_ctl.py inspect --display vd --compact --brief
/data/data/com.termux/files/usr/bin/python3 ~/.hermes/skills/pad-control/scripts/pad_ctl.py vd-off

# Dim screen to minimum backlight while holding a bright wake-lock / restore brightness
/data/data/com.termux/files/usr/bin/python3 ~/.hermes/skills/pad-control/scripts/pad_ctl.py dark
/data/data/com.termux/files/usr/bin/python3 ~/.hermes/skills/pad-control/scripts/pad_ctl.py undark

# Rebuild the C keyboard proxy and Java virtual display helper locally on the tablet
cd ~/.hermes/skills/pad-control/scripts
clang -O2 -o kb_proxy kb_proxy.c
javac -Xlint:-options --release 8 VDisplay.java
d8 --output vd.jar --min-api 29 VDisplay.class 'VDisplay$Callable.class'
```

Optional lock-screen PIN unlock reads `~/.hermes/secrets/pad_pin` (`0600`, created locally by the device owner and never printed or passed via CLI arguments), computes numpad coordinates by accumulating relative parent offsets from `dumpsys activity service com.android.systemui`, and aborts immediately (`HUMAN_REQUIRED`) if a single attempt does not clear the keyguard.

## Building & Testing `YingtianBridge`

Requirements on macOS: Apple Silicon Mac running macOS 14+, Xcode / Swift 6.3+, Go 1.26+, and Python 3. Rebuilding the optional Android debug APK additionally requires JDK 17, Gradle 8.11+, and the Android SDK.

```bash
cd YingtianBridge

# Run Go race-detector tests across all packages
# (Set YTB_TEST_POSTGRES_BIN=/path/to/postgres/bin to include live temporary PostgreSQL read-only tests)
go test -race -count=1 ./...

# Run macOS SwiftUI unit tests and Python adapter / deployment tests
(cd mac && swift test --scratch-path ../build/swift)
python3 -I -B scripts/test_bridge_stdio.py
python3 -I -B scripts/test_pad_deploy.py
python3 -I -B scripts/check_handoff.py

# Build the ad-hoc signed macOS application bundle into YingtianBridge/build/
bash mac/build.sh
```

In daily operation, normal tablet chat stays on loopback `:8787` with zero remote MCP tools loaded; only the isolated `ytb-lab` profile on `:8788` loads `bridge_stdio.py` (`C'` isolation). Remote access in `YingtianBridge.app` defaults to off on launch and resets after applying any policy change.

## Scope & Limitations

- **Hardware and OS specificity:** The tablet automation layer was built and tested on a single Xiaomi Pad 9 Pro Max running HyperOS 4 (Android 17). `SystemUI` bouncer view hierarchies, hidden `DisplayManager` method signatures, and vendor background freezers vary across OEMs and Android releases; inspect read-only dumps before running on other devices.
- **Process and sandbox boundaries:** While `ytb-lab` (`:8788`) uses a separate port, token, and Hermes profile from daily chat (`:8787`), both run under the same Termux Android UID. On macOS, `YingtianBridge.app` is ad-hoc signed (not Developer ID notarized) and does not run inside the macOS App Sandbox; directory confinement is enforced in Go via `openat + O_NOFOLLOW`, and stdio downstream tools are confined with `sandbox-exec`.
- **No secrets or server installers:** This repository contains source code, tests, and redacted configuration templates only. Pairing certificates, WireGuard keys, signing keystores, and production policies are excluded. The WireGuard relay only performs L3 forwarding between the paired virtual IPs on a single TCP port and runs none of the code in this repository.
- **Intended use:** Accessibility tree inspection, `/dev/uinput` injection, and cross-network project bridging are intended solely for use by device owners on their own hardware and explicitly authorized workspaces.

## License

Licensed under the [Apache License 2.0](LICENSE).
