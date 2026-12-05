[![Latest release](https://img.shields.io/github/v/release/DanielR1c/PaxxMaker-Connect?label=Release)](https://github.com/DanielR1c/PaxxMaker-Connect/releases/latest)
[![Platform](https://img.shields.io/badge/Platform-macOS%2013%2B%20%7C%20Windows%2010%2B%20%7C%20Linux-blue)](#requirements)

# PaxxMaker-Connect

**Slice your models on your computer, right from [PaxxMaker](https://github.com/DanielR1c/Paxxmaker-iOS-App) on your iPhone or iPad.**


PaxxMaker-Connect is a small macOS, Windows and Linux helper application that connects the iPhone/iPad app PaxxMaker with OrcaSlicer and Snapmaker Orca installed on your computer.

The model is positioned, rotated, scaled and painted on the mobile device – including mixed colours, colour gradients and painted supports. PaxxMaker-Connect runs the slicer headlessly in the background and sends the generated G-code back to the app, which can then send it to the printer. Finished 3MF projects from Snapmaker Orca or OrcaSlicer can be opened and sliced as they are, with the filaments that are really loaded in your heads.

**No cloud, no account.** Communication stays entirely on the local network. The pairing code is stored only on the computer and on the paired device.

PaxxMaker-Connect does not modify OrcaSlicer or Snapmaker Orca. It only reads their profiles and uses their command-line interfaces. A running Mac, Windows or Linux PC with the slicer installed is required on the same network.


## Features

- Local service on port `8765`
- Network discovery via Bonjour/mDNS (`_paxxconnect._tcp`)
- Pairing with a six-character code or QR code
- Pairing code persists across restarts
- Reads printer, process and filament profiles from OrcaSlicer (and Snapmaker Orca, if installed)
- Resolves `inherits` chains into complete JSON profiles
- Runs the slicer headlessly
- Reports staged progress and provides print time, weight, cost, layer count and height
- Reads the effective support settings from the G-code footer
- Takes slice settings from the app as CLI overrides — the quick settings (layer height, walls, infill, supports, brim, skirt, spiral vase, print order, seam) and any other OrcaSlicer setting the app sends
- Applies nozzle and bed temperatures per toolhead as set in the app
- Passes painted supports (enforce / block) on to the slicer
- Colour mixing: translates the app's mixed colours and gradients for OrcaSlicer 2.5 and Snapmaker Orca (Full Spectrum)
- Opens finished 3MF projects: replaces the filaments with what is loaded in the heads and switches projects made for other printers to the U1
- Supports the Snapmaker U1 with one or multiple toolheads
- Cleans up after itself: models after 3 days without use, jobs after 24 hours, always below 2 GB

### Snapmaker U1 support

For multi-toolhead prints, four filament profiles are supplied in toolhead order. The slicer handles tool changes and the purge tower. The tower position is provided by the app; if none is set, PaxxMaker-Connect places it in a free corner of the plate.

Projects with more colours than heads (e.g. eight colours on four plates) are mapped to the U1's four heads per plate. If a plate needs a colour that has no head, slicing stops with a clear message instead of printing it on the wrong head.

## Requirements

- OrcaSlicer installed – version 2.5 recommended (needed for colour gradients, fine sub-layers, statistics and repair)
- For 3MF projects: Snapmaker Orca 2.4.1 or newer (its command line can slice from this version on)
- The PaxxMaker iOS/iPadOS app
- Computer and iPhone/iPad on the same network
- A supported printer with a suitable network connection

Colour mixing works with OrcaSlicer 2.5 or Snapmaker Orca. If the slicer on your computer cannot do what the plate needs, the app tells you instead of slicing something else.

### macOS

- macOS 13 Ventura or newer
- Swift 5.9 / SwiftUI build

### Windows

- Windows 10 or Windows 11, 64-bit
- A single executable with no additional runtime, approximately 9 MB

### Linux

- 64-bit (x86_64) Linux with systemd
- A single static executable; works with OrcaSlicer and Snapmaker Orca AppImages

## Installation

### macOS

1. Open the release DMG: `PaxxMaker-Connect-....dmg`.
2. Drag the app to `Applications` and launch it manually.
3. On the first launch, allow the app under System Settings → Privacy & Security → Open Anyway because the app is not notarized.
4. Allow incoming connections and local network access when macOS asks.

The macOS build runs as a menu bar app with a cube icon. Double-clicking the app opens the pairing window again. Autostart is managed through `SMAppService`.

### Windows

1. Extract `PaxxMaker-Connect-....zip` completely. Do not run the app from inside the ZIP.
2. Double-click `PaxxMaker-Connect Install.cmd`.
3. The app is copied to `%LocalAppData%\Programs\PaxxMaker-Connect` and a Start Menu entry is created.
4. Optionally enable the firewall rule and autostart.
5. On the first launch, confirm the SmartScreen prompt with More info → Run anyway because the file is not signed.
6. Allow access for private networks when Windows Firewall asks.

To uninstall, run `PaxxMaker-Connect Deinstall.cmd`.

The Windows build runs in the system tray. Its local pairing page is available at [http://127.0.0.1:8765/](http://127.0.0.1:8765/), showing the code, QR code, slicer status, recent jobs and logs.

### Linux

1. Extract `PaxxMaker-Connect-Linux-....tar.gz`.
2. In a terminal, run `./"PaxxMaker-Connect Install.sh"`.
3. The program is copied to `~/.local/bin` and a menu entry is created; optionally start at login (systemd user service), at boot on a headless machine, and a `ufw` rule.

To uninstall, run `./"PaxxMaker-Connect Deinstall.sh"`. Details: [PaxxMaker-Connect-Linux/README.md](PaxxMaker-Connect-Linux/README.md).

### Updating

Install the new version over the previous one. The pairing with your phone is kept.

## Pairing with PaxxMaker

1. In PaxxMaker, open Slicer → Connect via QR code and scan the QR code.
2. Alternatively, choose Connect manually, select the Mac/PC from the network list or enter its IP address.
3. Enter the six-character pairing code.

## Project status

PaxxMaker-Connect is used daily with a Snapmaker U1 and a Creality Ender 3 S1.

The current builds are not signed or notarized, so the one-time Gatekeeper or SmartScreen confirmation is required on first launch.

## Contributing

Bug reports and improvements are welcome. Please include the following in an issue:

- Operating system and version
- PaxxMaker-Connect version
- OrcaSlicer and/or Snapmaker Orca version
- Printer model
- Error message shown by the app
- For slicing errors, the `(OrcaSlicer …)` number at the end of the message

PaxxMaker and PaxxMaker-Connect are independent hobby projects and are not affiliated with Snapmaker or the OrcaSlicer project. All mentioned trademarks belong to their respective owners.



[![ko-fi](https://ko-fi.com/img/githubbutton_sm.svg)](https://ko-fi.com/paxxmaker)
