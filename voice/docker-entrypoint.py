#!/usr/bin/env python3
"""Starts the speech bridge in a container (HEMB's echo-stt component). Settings come from the environment:

  ENGINE        parakeet110m (default; fast, about 400 MB) or parakeet (0.6B v3; most accurate, about 1 GB)
  TTS_ENGINES   piper (default), kokoro, kokoro,piper, or off (speech-to-text only)
  TTS_VOICE     the default voice: piper_<name> (piper_hfc_female) or a Kokoro speaker (af_heart)
  PIPER_VOICES  Piper voices to fetch from sherpa-onnx's set, separated by spaces (default en_US-hfc_female-medium)
  PIPER_EXTRA   more Piper voices as name=URL-of-onnx (Hugging Face), separated by spaces
  TTS_SPEED, TTS_PITCH, THREADS, TTS_THREADS, LANGUAGE

Models are fetched into /data/models the first time they're needed (so switching engines is a restart, and the
image stays small); mishearing fixes, phrases and the lexicon live in /data/config, the voice cache in /data/cache.
Only the standard library is used for fetching, so the image needs no system packages.
"""
import os
import shutil
import subprocess
import sys
import tarfile
import tempfile
import urllib.request
from pathlib import Path

ASR = "https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models"
TTSM = "https://github.com/k2-fsa/sherpa-onnx/releases/download/tts-models"
APP = Path(__file__).resolve().parent  # bridge.py and the rest sit beside this file (/app in the image)
ENGINES = {
    "parakeet110m": (f"{ASR}/sherpa-onnx-nemo-parakeet_tdt_ctc_110m-en-36000-int8.tar.bz2", "parakeet-110m", "tokens.txt"),
    "parakeet": (f"{ASR}/sherpa-onnx-nemo-parakeet-tdt-0.6b-v3-int8.tar.bz2", "parakeet-v3", "encoder.int8.onnx"),
}


def env(name: str, default: str) -> str:
    return os.environ.get(name, "").strip() or default


def download(url: str, dest: Path) -> None:
    for attempt in range(3):
        try:
            with urllib.request.urlopen(url, timeout=60) as r, open(dest, "wb") as f:
                shutil.copyfileobj(r, f, 1 << 20)
            return
        except OSError as e:
            if attempt == 2:
                raise SystemExit(f"could not fetch {url}: {e}")


def fetch(models: Path, url: str, folder: str, marker: str) -> None:
    """Unpacks a sherpa-onnx model archive into models/folder, unless it's already there."""
    target = models / folder
    if (target / marker).is_file():
        return
    print(f"fetching {folder} (first start only)", flush=True)
    with tempfile.TemporaryDirectory(dir=models.parent) as tmp:
        arc = Path(tmp) / "m.tar.bz2"
        download(url, arc)
        with tarfile.open(arc, "r:bz2") as t:
            t.extractall(tmp, filter="data")
        found = sorted(Path(tmp).glob(f"*/{marker}")) + sorted(Path(tmp).glob(f"*/*/{marker}"))
        if not found:
            raise SystemExit(f"unexpected archive layout for {folder}")
        shutil.rmtree(target, ignore_errors=True)
        target.parent.mkdir(parents=True, exist_ok=True)
        shutil.move(str(found[0].parent), target)


def main() -> None:
    data = Path(env("DATA_DIR", "/data"))
    models, conf, cache = data / "models", data / "config", data / "cache"
    for d in (models, conf, cache):
        d.mkdir(parents=True, exist_ok=True)

    engine = env("ENGINE", "parakeet110m")
    if engine not in ENGINES:
        raise SystemExit("ENGINE must be parakeet110m or parakeet")
    fetch(models, *ENGINES[engine])

    tts_engines = env("TTS_ENGINES", "piper")
    tts = "off" if tts_engines == "off" else "on"
    if tts == "off":
        tts_engines = "piper"
    wanted = {e.strip() for e in tts_engines.split(",")}
    if tts == "on" and "piper" in wanted:
        piper = models / "piper"
        piper.mkdir(exist_ok=True)
        if not (piper / "lexicon-en-us.txt").is_file():
            download(f"{TTSM}/lexicon-en-us.txt", piper / "lexicon-en-us.txt")
        for v in env("PIPER_VOICES", "en_US-hfc_female-medium").split():
            fetch(models, f"{TTSM}/vits-piper-{v}.tar.bz2", f"piper/vits-piper-{v}", "tokens.txt")
        for cv in env("PIPER_EXTRA", "").split():
            name, _, url = cv.partition("=")
            d = piper / f"vits-piper-en_US-{name}-medium"
            if (d / "tokens.txt").is_file() or not url:
                continue
            print(f"fetching Piper voice {name}", flush=True)
            d.mkdir(parents=True, exist_ok=True)
            try:
                download(url, d / f"{name}.onnx")
                download(url + ".json", d / f"{name}.onnx.json")
                subprocess.run([sys.executable, str(APP / "piper_import.py"), str(d)], check=True)
            except (SystemExit, subprocess.CalledProcessError) as e:
                print(f"could not add {name} ({e}); skipped", flush=True)
                shutil.rmtree(d, ignore_errors=True)
    if tts == "on" and "kokoro" in wanted:
        fetch(models, f"{TTSM}/kokoro-int8-multi-lang-v1_0.tar.bz2", "kokoro", "voices.bin")

    for name, text in (("fixes.txt", "# One mishearing per line: wrong => right\n"), ("phrases.txt", ""),
                       ("lexicon.txt", "# Extra words for Kokoro: word, then its phonemes\n")):
        if not (conf / name).exists():
            (conf / name).write_text(text)
    if not (conf / "tts-phrases.txt").exists():
        shutil.copy(APP / "tts-phrases.txt", conf / "tts-phrases.txt")

    args = [sys.executable, str(APP / "bridge.py"), "--uri", "tcp://0.0.0.0:10300",
            "--engine", engine, "--language", env("LANGUAGE", "en"), "--threads", env("THREADS", "2"),
            "--parakeet-dir", str(models / "parakeet-v3"), "--parakeet110m-dir", str(models / "parakeet-110m"),
            "--fixes", str(conf / "fixes.txt"), "--phrases", str(conf / "phrases.txt"),
            "--tts", tts, "--tts-engines", tts_engines, "--tts-voice", env("TTS_VOICE", "piper_hfc_female"),
            "--tts-speed", env("TTS_SPEED", "1.0"), "--tts-pitch", env("TTS_PITCH", "0"),
            "--tts-threads", env("TTS_THREADS", "2"),
            "--piper-dir", str(models / "piper"), "--kokoro-dir", str(models / "kokoro"),
            "--tts-lexicon", str(conf / "lexicon.txt"), "--tts-phrases", str(conf / "tts-phrases.txt"),
            "--tts-cache", str(cache / "tts")]
    os.execv(sys.executable, args)


if __name__ == "__main__":
    main()
