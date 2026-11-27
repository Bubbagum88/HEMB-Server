# echo-stt

Speech to text for the rooted Echo Dot (hassmic, ESPHome satellite), running
on the N5050 laptop next to the Home Assistant VM.

## How it fits together

```
Echo --ESPHome--> HA VM (192.168.122.93) --Wyoming, TCP 10300--> bridge.py (laptop)
                                                                   └ Parakeet via sherpa-onnx (in process)
```

`bridge.py` is a Wyoming speech-to-text server. For each request it:

1. collects the audio and trims the silence off both ends;
2. transcribes it with NVIDIA Parakeet through sherpa-onnx (model kept loaded);
3. fixes known mishearings ("set up for 10 minutes" → "set a timer for 10 minutes",
   plus your own in `/etc/echo-stt-fixes.txt`);
4. returns the text. One request at a time; a waiting request is dropped when a
   newer one arrives.

Engines (`ENGINE=` in `/etc/echo-stt.conf`):

| Engine | Model | Memory | Speed (3 s command, N5050) |
|---|---|---|---|
| `parakeet110m` (default) | Parakeet TDT-CTC 110M, English | ~300-400 MB | well under a second |
| `parakeet` | Parakeet TDT 0.6B v3 | ~1 GB | ~1.5 s |

Port 10300 is reachable from the VM (ufw allows `virbr0`) and not from Wi-Fi.

## Build

GitHub Actions (`.github/workflows/echo-stt.yml`) downloads the sherpa-onnx and
wyoming wheels for the laptop's Python (`PYTHON_VERSION`), runs the bridge with
Parakeet 110M under `qemu-x86_64 -cpu SandyBridge` (the N5050's CPU: AVX, no
AVX2/FMA) and checks the transcript of `jfk.wav`. Artifact: `echo-stt-N` (kept for one day; run the workflow again
for a new one).

## As a container (HEMB)

`voice/Dockerfile` packs the same bridge as `ghcr.io/bubbagum88/echo-stt` (built, tested and published by
`.github/workflows/voice.yml`). HEMB installs it as the `echo-stt` component; by hand:

```bash
docker run -d --name echo-stt -p 10300:10300 -v echo-stt:/data \
  -e ENGINE=parakeet110m -e TTS_ENGINES=piper -e TTS_VOICE=piper_hfc_female ghcr.io/bubbagum88/echo-stt
```

`docker-entrypoint.py` fetches the models the settings need into `/data/models` on first start (only the
standard library, so the image has no system packages), keeps fixes, phrases and the lexicon in `/data/config`,
and starts `bridge.py`. Settings: `ENGINE` (`parakeet110m`, `parakeet`), `TTS_ENGINES` (`piper`, `kokoro`,
`kokoro,piper`, `off`), `TTS_VOICE`, `PIPER_VOICES` (sherpa-onnx's Piper set, default `en_US-hfc_female-medium`),
`PIPER_EXTRA` (`name=URL-of-onnx`), `TTS_SPEED`, `TTS_PITCH`, `THREADS`, `TTS_THREADS`, `LANGUAGE`.

## Install on the N5050

```bash
scp echo-stt-N.tar.gz isaac@192.168.1.222:~      # from the PC
tar xzf echo-stt-N.tar.gz && cd echo-stt         # on the laptop
sudo ./install.sh                                # Parakeet 110M
# sudo ENGINE=parakeet ./install.sh              # Parakeet 0.6B (needs ~1 GB free; FORCE=1 to skip the check)
```

It creates an `echo-stt` system user, installs into `/opt/echo-stt`, downloads
the model, checks sherpa-onnx loads on this CPU, removes the old whisper.cpp
service if present, enables `echo-stt-bridge` at boot, and transcribes
`jfk.wav` as a test. Run it again to update or switch engines.

Logs: `journalctl -u echo-stt-bridge -f`. Each request logs how much audio came
in, how much speech was left after trimming, the time taken and the text.
