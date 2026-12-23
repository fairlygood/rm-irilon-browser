# Irilon - A Gemini Protocol Browser for reMarkable Tablets

A lightweight browser for the Gemini protocol, designed for reMarkable tablets.

![Screenshot](docs/screenshot.png)

## Features

- Basic bookmarks support
- Client certificates
- Inline images

## Requirements

- A reMarkable tablet with [AppLoad](https://github.com/asivery/rm-appload) (and
  [xovi](https://github.com/asivery/xovi)). Paper Pro / Move / Pure (aarch64) and
  reMarkable 1 / 2 (armv7) builds are included.
- Settings and certificates are kept under `~/.config/irilon/` on the device.

## Install

Copy `manifest.json`, `icon.png`, `resources.rcc` and `backend/entry` into
`/home/root/xovi/exthome/appload/irilon/` on the tablet, then **Reload** in the AppLoad menu.
`./release.sh <version>` builds both architecture zips.

## Building

```sh
./build.sh            # dist-pc/irilon (PC harness, appload-run)
./build.sh arm64      # dist-arm64/irilon (Paper Pro, Move, Pure)
./build.sh armv7      # dist-armv7/irilon (reMarkable 1 / 2)
./release.sh <ver>    # both zips + sha512
./run-pc.sh           # run in the PC harness
```

## Credits

Icons by [Lucide](https://lucide.dev).

## Licence

MIT — see `LICENSE`.
