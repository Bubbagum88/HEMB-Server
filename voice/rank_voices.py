#!/usr/bin/env python3
"""Rank the speakers of a many-speaker Piper model by voice pitch, to find the highest women's voices.

    python rank_voices.py --model-dir piper/vits-piper-en_US-libritts_r-medium --lexicon piper/lexicon-en-us.txt \
        --top 16 --samples out/ --list piper-speakers.txt

Every speaker says the same sentence; the median pitch (F0) of its voiced frames is measured by
autocorrelation. The highest --top go into --list (as "libritts_r=12,40,...") and get a sample WAV.
"""

import argparse
import json
import wave
from pathlib import Path

import numpy as np
import sherpa_onnx

import tts_text

TEXT = "Hi! I'm Awexa, your home assistant. It's seventy two degrees and sunny."


def median_f0(a: np.ndarray, rate: int) -> float:
    frame, hop = int(0.04 * rate), int(0.01 * rate)
    lo, hi = int(rate / 450), int(rate / 70)  # 70-450 Hz
    f0s = []
    for start in range(0, len(a) - frame, hop):
        x = a[start : start + frame]
        if np.sqrt(np.mean(x * x)) < 0.02:
            continue
        x = x - x.mean()
        ac = np.correlate(x, x, "full")[frame - 1 :]
        if ac[0] <= 0:
            continue
        lag = lo + int(np.argmax(ac[lo:hi]))
        if ac[lag] / ac[0] > 0.45:  # clearly periodic: voiced
            f0s.append(rate / lag)
    return float(np.median(f0s)) if len(f0s) > 10 else 0.0


def main() -> None:
    p = argparse.ArgumentParser()
    p.add_argument("--model-dir", required=True)
    p.add_argument("--lexicon", required=True)
    p.add_argument("--top", type=int, default=16)
    p.add_argument("--samples", default="")
    p.add_argument("--list", default="")
    args = p.parse_args()

    d = Path(args.model_dir)
    onnx = next(d.glob("*.onnx"))
    cfg = json.loads(next(d.glob("*.onnx.json")).read_text())
    speakers = cfg["speaker_id_map"]
    model = d.name.split("-")[3]
    tts = sherpa_onnx.OfflineTts(sherpa_onnx.OfflineTtsConfig(
        model=sherpa_onnx.OfflineTtsModelConfig(
            vits=sherpa_onnx.OfflineTtsVitsModelConfig(model=str(onnx), tokens=str(d / "tokens.txt"), lexicon=""),
            num_threads=4, provider="cpu"),
        max_num_sentences=1))
    phon = tts_text.Phonemizer([args.lexicon], style="espeak")
    ipa, _ = phon.phonemes(tts_text.prepare(TEXT))
    results = []
    for name, sid in sorted(speakers.items(), key=lambda kv: kv[1]):
        gc = sherpa_onnx.GenerationConfig()
        gc.sid = sid
        gc.phoneme_codepoints = [[ord(c) for c in ipa]]
        audio = tts.generate(TEXT, gc)
        a = np.asarray(audio.samples, dtype=np.float32)
        results.append((median_f0(a, audio.sample_rate), sid, name, a, audio.sample_rate))
    results.sort(key=lambda r: -r[0])
    print(f"{len(results)} speakers; highest median pitch:")
    for f0, sid, name, _, _ in results[: args.top + 8]:
        print(f"  speaker {sid:4d} (LibriTTS {name:>5}): {f0:5.0f} Hz")
    top = results[: args.top]
    if args.list:
        Path(args.list).write_text(f"{model}=" + ",".join(str(r[1]) for r in top) + "\n")
    if args.samples:
        out = Path(args.samples)
        out.mkdir(parents=True, exist_ok=True)
        for rank, (f0, sid, _, a, rate) in enumerate(top, 1):
            pcm = (np.clip(a / max(1e-6, np.abs(a).max()) * 0.9, -1, 1) * 32767).astype("<i2").tobytes()
            with wave.open(str(out / f"sample-{rank:02d}-piper_{model}_{sid}-{f0:.0f}Hz.wav"), "wb") as w:
                w.setnchannels(1)
                w.setsampwidth(2)
                w.setframerate(rate)
                w.writeframes(pcm)


if __name__ == "__main__":
    main()
