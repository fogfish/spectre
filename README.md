# Spectre

Spectrogram analysis, sound extraction and restoration of audio files and YouTube videos, in the browser and for AI agents.

- **Spectrogram** with FFT size, window, channel, frequency scale, color map and level range; waveform, spectrum slice and level of each band over time
- **Bands**: split into named bands, octaves or third octaves; mute or solo any of them, or any range you select, while listening
- **Findings**: clipping, clicks, dropouts, silence, mains hum, steady tones, vehicles (engines, propellers, rotors, horns, aircraft flying over, passing by), unusual sounds, band limits and stereo faults are detected and highlighted
- **Birds**: species named by their voices with [BirdNET](https://birdnet.cornell.edu), on your computer
- **Extraction**: view levels above noise or only narrow lines, find similar sounds, amplify, isolate or play only a box or lasso of time and frequency, learn and reduce noise
- **Restoration**: repair clicks, clipping and dropouts, remove hum, reduce reverberation, heal disturbances; listen to the result, the original or only what was removed
- **Authenticity**: traces of cuts, copied passages and earlier MP3, AAC or Vorbis coding
- **Music**: tempo, keys and their changes, chords, notes of a single voice, sections with loudness, key and tempo, comparison with a reference
- **Agents**: the same library and tools over MCP
- **Navigation**: zoom in time and frequency, overview, view history, loops, playback speed, markers, measurements of a selection
- **Export**: filtered WAV (24 bit or 32 bit float) or MP3 (320 kbit/s), PNG of the view, CSV of findings

## Start

Requires Go 1.24 or later and ffmpeg (`brew install go ffmpeg`).

```sh
make setup   # once, only for YouTube: installs yt-dlp
make run     # opens http://127.0.0.1:7373
```

YouTube also needs Node.js or deno on `PATH`. If YouTube downloads stop working, run `make setup` again to update yt-dlp. Download only videos you have the right to use.

Open a file with the button or drop it on the page. Press `?` for mouse and keyboard help.

## Find birds

```sh
make setup-birds   # once: installs BirdNET, about 500 MB, needs Python 3.11 or later
```

Press **Find birds** in the **Findings** tab. It takes about 2 minutes per hour of sound and uses the **Sensitivity** set there. Species are hints: the model does not know where and when you recorded, so check that the bird lives there.

No sound leaves your computer. The BirdNET 3.0 model is made by the K. Lisa Yang Center for Conservation Bioacoustics at the Cornell Lab of Ornithology and Chemnitz University of Technology, and is licensed under Apache 2.0 with an [acceptable use policy](https://github.com/birdnet-team/model-converter/blob/main/ACCEPTABLE_USE.md).

## Extract and restore

1. Press **Above noise** to see what stands out of the background. Select a sound and press **Find similar**. Press **Lines** to see faint engines, aircraft and hum under wind and steps: it compares each frequency with its neighbours at the same moment. Set **FFT** to 16384 for low sounds.
2. In the **Repair** tab select a moment with noise only, press **Learn from selection**, then add steps. Repair clicks and clipping before reducing noise.
3. Press **Process**. It makes a new version; the original never changes.
4. Set **Signal** to *Removed*. If you hear speech or music there, a step was too strong.

The **Info** tab lists every step with its outcome, and SHA-256 digests of the source file and the samples. Noise reduction can create sounds that resemble speech: compare with the original before you conclude anything.

**Reduce reverb** is made for speech. It also weakens sustained notes, so avoid it for music.

To hear a sound alone, select it with a box or press **Lasso** (A) and draw around it, then press **Play area** (S). **Save** stores the same sound, as WAV or MP3: choose the format next to **Export audio** in the **Bands** tab.

**Check for edits** in the **Findings** tab looks for cuts, copies and earlier lossy coding. Read its notes: they say what could not be checked. Finding nothing does not prove that a recording is genuine.

## Use with an AI agent

While spectre is running it answers the Model Context Protocol at `http://127.0.0.1:7373/mcp`. For Claude Code:

```sh
claude mcp add --transport http spectre http://127.0.0.1:7373/mcp
```

| Tool | Purpose |
|---|---|
| `import_audio`, `list_recordings`, `describe` | library, findings and history |
| `list_findings`, `scan_features` | detected features by kind, time, frequency and severity; detection with another sensitivity |
| `find_birds` | species of birds heard |
| `measure_spectrum`, `analyze_music`, `render_picture` | numbers, musical description, images |
| `find_similar`, `compare` | search, and differences from a reference |
| `check_authenticity` | traces of editing and coding |
| `process` | extract and restore, as a new version |

An agent can read any audio file that you can read. It can not delete recordings.

## Good to know

- Long FFT windows separate close frequencies, short ones separate close moments. Use 8192 for hum, 512 for clicks.
- Findings are hints. Raise the sensitivity to find more, and check them by ear.
- A **vehicle** finding is a hint: other motors, alarms and chords of music can sound alike. Press **Scan again** to look for vehicles in recordings imported earlier.
- Decoded audio takes about 1.4 GB per hour of stereo, and every version as much again. Delete recordings in the interface to free the space. They are kept in the user cache directory; choose another with `-data`.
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
| `internal/birds` | species of birds, with BirdNET |
| `internal/restore` | edits: gain, noise, repairs |
| `internal/forensic` | traces of splices, copies and codecs |
| `internal/music` | tempo, harmony, notes, form, comparison |
| `internal/picture` | images for agents |
| `internal/server` | library, jobs, HTTP API, MCP |
| `web/static` | browser application |
| `docs/adr` | [design decisions](docs/adr/README.md) |
