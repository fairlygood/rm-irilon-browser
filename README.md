# Irilon - A Gemini Protocol Browser for reMarkable Tablets

A lightweight browser for the Gemini protocol (and Gopher), designed for reMarkable
tablets.

![Screenshot](docs/screenshot.png)

## Features

- Browse Gemini and Gopher/Gophers pages: gemtext rendering, menus, text files, inline
  images and prompt-based search.
- Bookmarks and back/forward history; the last page is restored on launch, and visited
  pages are cached so back/forward and restore work offline.
- Client certificates (ECDSA), with trust-on-first-use server certificate pinning: the
  first fingerprint seen for a host is remembered, and a changed certificate needs
  confirmation. A per-page info dialog shows the URL, host and pinned fingerprint.
- E-ink friendly: swipe to scroll (with fast refresh while moving and a clean repaint
  afterwards), side-edge taps to page, blue links.

## Requirements

- A reMarkable tablet with [AppLoad](https://github.com/asivery/rm-appload) (and
  [xovi](https://github.com/asivery/xovi)). Paper Pro / Move / Pure (aarch64) and
  reMarkable 1 / 2 (armv7) builds are included.
- Settings and certificates are kept under `~/.config/irilon/` on the device; cached
  pages and images under `~/.cache/irilon/`.

## Install

Copy `manifest.json`, `icon.png`, `resources.rcc` and `backend/entry` into
`/home/root/xovi/exthome/appload/irilon/` on the tablet, then **Reload** in the AppLoad menu.
`./release.sh <version>` builds both architecture zips.

## Notes

- Gopher is plaintext by design; `gophers://` uses TLS without certificate validation.
- HTTP/HTTPS links need a proxy configured in Settings; plain Gemini and Gopher do not.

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
