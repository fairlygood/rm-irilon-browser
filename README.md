# Irilon - A Gemini Protocol Browser for reMarkable Tablets

A lightweight browser for the Gemini and Gopher protocols, designed for reMarkable
tablets.

![Screenshot](docs/screenshot.png)

## Features

- Gemini and Gopher browsing
- Bookmarks with folders, history and offline page cache
- Feeds (Gemini feed, headings, tinylog) with an in-app reader
- Lagrange sync (bookmarks, identities and feed read state)
- Client certificates
- Inline images

## Sync

Bookmarks, identities and feed read state can be synced both ways with a Lagrange sync server:

1. Export your sync identity from Lagrange and copy it to `~/.config/irilon/sync-identity.pem`.
2. In Settings → Sync, enter the `gemini://` server URL and enable sync.

Confirm the server certificate fingerprint on first use.

## Requirements

- A reMarkable tablet with [AppLoad](https://github.com/asivery/rm-appload) (and
  [xovi](https://github.com/asivery/xovi)). Paper Pro / Move / Pure (aarch64) is tested;
  reMarkable 1 / 2 (armv7) builds are included but untested.

## Install

Copy `manifest.json`, `icon.png`, `resources.rcc` and `backend/entry` into
`/home/root/xovi/exthome/appload/irilon/` on the tablet, then **Reload** in the AppLoad menu.

## Building

```sh
./build.sh            # dist-pc/irilon (PC harness)
./build.sh arm64      # dist-arm64/irilon (Paper Pro, Move, Pure)
./build.sh armv7      # dist-armv7/irilon (reMarkable 1 / 2)
./release.sh <ver>    # both zips + sha512
./run-pc.sh           # run in the PC harness
```

## Credits

Icons by [Lucide](https://lucide.dev).

## Licence

MIT — see `LICENSE`.
