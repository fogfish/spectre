# Spectre

Spectrogram analysis of audio files and YouTube videos in the browser.

- **Spectrogram** with FFT size, window, channel, frequency scale, color map and level range; waveform, spectrum slice and level of each band over time
- **Bands**: split into named bands, octaves or third octaves; mute or solo any of them, or any range you select, while listening
- **Findings**: clipping, clicks, dropouts, silence, mains hum, steady tones, unusual sounds, band limits and stereo faults are detected and highlighted
- **Navigation**: zoom in time and frequency, overview, view history, loops, playback speed, markers, measurements of a selection
- **Export**: filtered 24 bit WAV, PNG of the view, CSV of findings

## Start

Requires Go 1.24 or later and ffmpeg (`brew install go ffmpeg`).

```sh
make setup   # once, only for YouTube: installs yt-dlp
make run     # opens http://127.0.0.1:7373
```

YouTube also needs Node.js or deno on `PATH`. If YouTube downloads stop working, run `make setup` again to update yt-dlp. Download only videos you have the right to use.

Open a file with the button or drop it on the page. Press `?` for mouse and keyboard help.

## Good to know

- Long FFT windows separate close frequencies, short ones separate close moments. Use 8192 for hum, 512 for clicks.
- Findings are hints. Raise the sensitivity to find more, and check them by ear.
- Decoded audio takes about 1.4 GB per hour of stereo. Delete recordings in the interface to free the space. They are kept in the user cache directory; choose another with `-data`.
- The tool has no authentication: keep it on the local address.

## Development

```sh
make test
./bin/spectre -dev web/static   # serve the interface from disk
```

| Path | Content |
|---|---|
| `cmd/spectre` | command line |
| `internal/dsp` | FFT, windows, FIR filters |
| `internal/media` | ffmpeg, yt-dlp, sample access |
| `internal/analysis` | spectrogram, waveform, detectors |
| `internal/server` | library, jobs, HTTP API |
| `web/static` | browser application |
| `docs/adr` | [design decisions](docs/adr/README.md) |
