#!/usr/bin/env python3
"""Wyoming speech-to-text server for the Echo Dot, tuned for the N5050 laptop.

Home Assistant talks Wyoming to this bridge (TCP 10300). For each request the
bridge collects the audio, trims the silence off both ends, transcribes it with
NVIDIA Parakeet through sherpa-onnx (inside this process), and fixes known
mishearings before sending the text back:

  parakeet110m (default)  Parakeet TDT-CTC 110M: fast, ~300-400 MB.
  parakeet                Parakeet TDT 0.6B v3: most accurate, ~1 GB, slower.

Only one request is transcribed at a time. When a newer request arrives while
an older one is still waiting its turn, the older one is dropped (it gets an
empty transcript), so a stuck long recording cannot make the next question
wait behind it.

Text-to-speech (v17, --tts on): the same server also speaks, with Kokoro-82M
through sherpa-onnx. Replies are cleaned of markdown, numbers become words, and
the bridge makes the phonemes itself (tts_text.py) so words the lexicon lacks
(Awexa's "hewwo") are still said. It makes one sentence at a time and sends each
as soon as it is ready, so the Echo starts talking after the first sentence; it
takes Home Assistant's streamed text (an AI agent's reply as it is written).
Sentences it has said before come from a cache on disk.
"""

import argparse
import asyncio
import hashlib
import logging
import math
import os
import re
import threading
from difflib import SequenceMatcher, get_close_matches
import time
from array import array
from functools import partial
from pathlib import Path

from wyoming.asr import Transcribe, Transcript
from wyoming.audio import AudioChunk, AudioChunkConverter, AudioStart, AudioStop
from wyoming.event import Event
from wyoming.info import AsrModel, AsrProgram, Attribution, Describe, Info
from wyoming.server import AsyncEventHandler, AsyncServer

try:  # text-to-speech events (wyoming >= 1.7 for streaming)
    from wyoming.info import TtsProgram, TtsVoice, TtsVoiceSpeaker
    from wyoming.tts import Synthesize, SynthesizeChunk, SynthesizeStart, SynthesizeStop, SynthesizeStopped
except ImportError:  # pragma: no cover
    TtsProgram = None

_LOGGER = logging.getLogger("echo-stt")

RATE, WIDTH, CHANNELS = 16000, 2, 1
BYTES_PER_SECOND = RATE * WIDTH * CHANNELS


# --------------------------------------------------------------------------- audio


def trim_silence(
    pcm: bytes,
    frame_ms: int = 30,
    pad_before: float = 0.3,
    pad_after: float = 0.4,
    min_level: float = 150.0,
) -> bytes:
    """Cut the quiet parts off both ends of 16 kHz 16-bit mono audio.

    A frame counts as speech when its loudness (RMS) is well above the
    recording's own background level (its quietest tenth) and above a small
    absolute floor. Everything from the first to the last speech frame is kept,
    plus a little padding. If nothing qualifies the audio is returned as is, so
    a quiet speaker is never cut to nothing.
    """
    samples = array("h")
    samples.frombytes(pcm[: len(pcm) - len(pcm) % 2])
    frame = RATE * frame_ms // 1000
    count = len(samples) // frame
    if count < 4:
        return pcm
    levels = []
    for i in range(count):
        chunk = samples[i * frame : (i + 1) * frame]
        levels.append(math.sqrt(sum(s * s for s in chunk) / frame))
    ordered = sorted(levels)
    background = ordered[count // 10]
    peak = ordered[-1]
    threshold = max(min_level, background * 3.0, peak * 0.08)
    voiced = [i for i, level in enumerate(levels) if level >= threshold]
    if not voiced:
        return pcm
    first = max(0, voiced[0] * frame - int(pad_before * RATE))
    last = min(len(samples), (voiced[-1] + 1) * frame + int(pad_after * RATE))
    return samples[first:last].tobytes()


# --------------------------------------------------------------------------- corrections

# Known mishearings of smart-speaker phrases, fixed before Home Assistant sees
# the text. The speech models take no hint prompt, so "set a timer" can come out as
# "set up for". Add your own in /etc/echo-stt-fixes.txt, one per line:
#     wrong words => right words        (a Python regex, case is ignored)
_NUMBER = r"(?:\d|an? |half|one|two|three|four|five|six|seven|eight|nine|ten|eleven|twelve|fifteen|twenty|thirty|forty|fifty|sixty|ninety)"
DEFAULT_FIXES = [
    # leftovers of the wake word and filler at the start ("So, tell me a joke", "Alexa, ...") keep a command
    # from matching Home Assistant's sentences, which then hands it to the AI agent
    (r"^\W*(?:(?:so|um+|uh+|er+|hmm+|okay|ok|hey|well|oh|brian|alexa|awexa|alexis|echo)\b[\s,.!?-]*)+(?=\w)", ""),
    (r"[\s,]+please\W*$", ""),
    (r"\bwhats\b", "what's"),
    (r"^(?:set|said|sit|sat|send) (?:up|a time|at time|up a|a tie|uh|of|it) (?:for|to) (?=" + _NUMBER + ")", "set a timer for "),
    (r"^(?:set|start) (?:up|a) timer\b", "set a timer"),
    (r"^(?:set|said|sit) (?:alarm|an alarm|a larm)\b", "set an alarm"),
    (r"\bcancel (?:the|my) time\b", r"cancel the timer"),
    (r"\b(?:how much|how long) time is (?:left|lift) on (?:the|my) time\b", "how much time is left on the timer"),
    (r"\bwhat(?:'s| is) the (?:whether|wetter|leather)\b", "what's the weather"),
]


def load_fixes(path: str) -> list:
    rules = list(DEFAULT_FIXES)
    file = Path(path)
    if file.is_file():
        for number, line in enumerate(file.read_text().splitlines(), 1):
            line = line.strip()
            if not line or line.startswith("#"):
                continue
            if "=>" not in line:
                _LOGGER.warning("%s line %d has no '=>', skipped", path, number)
                continue
            wrong, right = (part.strip() for part in line.split("=>", 1))
            rules.append((wrong, right))
    compiled = []
    for wrong, right in rules:
        try:
            compiled.append((re.compile(wrong, re.IGNORECASE), right))
        except re.error as err:
            _LOGGER.warning("bad fix %r skipped: %s", wrong, err)
    return compiled


def apply_fixes(text: str, fixes: list) -> str:
    for pattern, right in fixes:
        text = pattern.sub(right, text)
    return text


# --------------------------------------------------------------------------- fuzzy snapping

# Start-of-command phrases Home Assistant's built-in commands understand. A
# transcript whose first words are close to one of these (but not exact) has
# them replaced; the rest of the sentence is kept. Add your own command starts
# in /etc/echo-stt-phrases.txt, and device/room names (one per line, under a
# "[names]" line) so "turn on the kitchen like" snaps to "kitchen light".
DEFAULT_PHRASES = [
    "set a timer for", "cancel the timer", "cancel my timer", "pause the timer",
    "resume the timer", "how much time is left on the timer", "how much time is left",
    "turn on the", "turn off the", "turn on", "turn off",
    "what's the weather", "what is the weather", "what's the temperature",
    "what time is it", "what's the date", "what day is it",
    "pause the music", "resume the music", "stop the music", "next track", "previous track",
    "volume up", "volume down", "set the volume to",
    "add", "remove",
]


def _words(text: str) -> list:
    return re.sub(r"[^\w' ]+", " ", text.lower()).split()


class Snapper:
    def __init__(self, path: str, threshold: float, margin: float = 0.04) -> None:
        self.threshold = threshold
        self.margin = margin
        phrases, names = list(DEFAULT_PHRASES), []
        file = Path(path)
        if file.is_file():
            target = phrases
            for line in file.read_text().splitlines():
                line = line.strip().lower()
                if not line or line.startswith("#"):
                    continue
                if line == "[names]":
                    target = names
                    continue
                if line == "[phrases]":
                    target = phrases
                    continue
                target.append(line)
        self.phrases = sorted({" ".join(_words(p)) for p in phrases if _words(p)}, key=len, reverse=True)
        self.names = sorted({" ".join(_words(n)) for n in names if _words(n)})

    def snap(self, text: str) -> str:
        if self.threshold <= 0:
            return text
        words = _words(text)
        if not words:
            return text
        joined = " ".join(words)
        # Already starts with a real command: leave the start alone.
        if any(joined == p or joined.startswith(p + " ") for p in self.phrases if " " in p):
            return self.snap_name(words, text)
        scored = []
        for phrase in self.phrases:
            if " " not in phrase:
                continue  # single words ("add") are too easy to match wrongly
            size = len(phrase.split())
            best = (0.0, 0)
            for take in (size - 1, size, size + 1):
                if take < 1 or take > len(words):
                    continue
                ratio = SequenceMatcher(None, " ".join(words[:take]), phrase).ratio()
                best = max(best, (ratio, take))
            scored.append((best[0], phrase, best[1]))
        scored.sort(reverse=True)
        if not scored or scored[0][0] < self.threshold:
            return self.snap_name(words, text)
        if len(scored) > 1 and scored[0][0] - scored[1][0] < self.margin and scored[1][1] != scored[0][1]:
            if not (scored[0][1].startswith(scored[1][1]) or scored[1][1].startswith(scored[0][1])):
                return self.snap_name(words, text)  # two different commands about equally close
        _, phrase, take = scored[0]
        return self.snap_name(phrase.split() + words[take:], text)

    def snap_name(self, words: list, original: str) -> str:
        """Snap the words after 'turn on/off (the)' to the closest known name."""
        if self.names:
            for lead in (["turn", "on", "the"], ["turn", "off", "the"], ["turn", "on"], ["turn", "off"]):
                if words[: len(lead)] == lead and len(words) > len(lead):
                    rest = " ".join(words[len(lead):])
                    if rest not in self.names:
                        match = get_close_matches(rest, self.names, n=1, cutoff=0.8)
                        if match:
                            words = lead + match[0].split()
                    break
        new = " ".join(words)
        return original if new == " ".join(_words(original)) else new


# --------------------------------------------------------------------------- engines


class ParakeetEngine:
    """NVIDIA Parakeet TDT 0.6B v3 (int8) via sherpa-onnx: the most accurate option here, ~1 GB."""

    program = "parakeet"
    description = "Parakeet TDT 0.6B v3 via sherpa-onnx, on the N5050"
    url = "https://huggingface.co/nvidia/parakeet-tdt-0.6b-v3"

    def __init__(self, args: argparse.Namespace) -> None:
        import sherpa_onnx

        folder = Path(args.parakeet_dir)
        names = ("encoder.int8.onnx", "decoder.int8.onnx", "joiner.int8.onnx", "tokens.txt")
        for name in names:
            if not (folder / name).is_file():
                raise SystemExit(f"Parakeet model file missing: {folder / name}")
        start = time.monotonic()
        self.recognizer = sherpa_onnx.OfflineRecognizer.from_transducer(
            encoder=str(folder / names[0]),
            decoder=str(folder / names[1]),
            joiner=str(folder / names[2]),
            tokens=str(folder / names[3]),
            num_threads=args.threads,
            model_type="nemo_transducer",
        )
        _LOGGER.info("Parakeet model %s loaded in %.1f s", folder.name, time.monotonic() - start)

    def transcribe(self, pcm: bytes, seconds: float, language: str) -> tuple[str, str]:
        samples = array("h")
        samples.frombytes(pcm)
        stream = self.recognizer.create_stream()
        stream.accept_waveform(RATE, [s / 32768.0 for s in samples])
        self.recognizer.decode_stream(stream)
        return stream.result.text.strip(), ""


class Parakeet110mEngine:
    """NVIDIA Parakeet TDT-CTC 110M (int8, CTC head) via sherpa-onnx: nearly the 0.6B's accuracy at a fifth the size."""

    program = "parakeet110m"
    description = "Parakeet TDT-CTC 110M via sherpa-onnx, on the N5050"
    url = "https://huggingface.co/nvidia/parakeet-tdt_ctc-110m"

    def __init__(self, args: argparse.Namespace) -> None:
        import sherpa_onnx

        folder = Path(args.parakeet110m_dir)
        if not (folder / "tokens.txt").is_file():   # some archives hold one more folder level
            inner = [d for d in folder.glob("*/") if (d / "tokens.txt").is_file()]
            if inner:
                folder = inner[0]
        model = folder / "model.int8.onnx"
        if not model.is_file():
            model = folder / "model.onnx"
        for path in (model, folder / "tokens.txt"):
            if not path.is_file():
                raise SystemExit(f"Parakeet 110M model file missing: {path}")
        start = time.monotonic()
        self.recognizer = sherpa_onnx.OfflineRecognizer.from_nemo_ctc(
            model=str(model), tokens=str(folder / "tokens.txt"), num_threads=args.threads
        )
        _LOGGER.info("Parakeet 110M model %s loaded in %.1f s", folder.name, time.monotonic() - start)

    def transcribe(self, pcm: bytes, seconds: float, language: str) -> tuple[str, str]:
        samples = array("h")
        samples.frombytes(pcm)
        stream = self.recognizer.create_stream()
        stream.accept_waveform(RATE, [s / 32768.0 for s in samples])
        self.recognizer.decode_stream(stream)
        return stream.result.text.strip(), ""


# --------------------------------------------------------------------------- text to speech

# Kokoro v1.0's English speakers, by speaker id (the model's id2speaker): a = American, b = British, f/m = voice
KOKORO_SPEAKERS = (
    "af_alloy af_aoede af_bella af_heart af_jessica af_kore af_nicole af_nova af_river af_sarah af_sky "
    "am_adam am_echo am_eric am_fenrir am_liam am_michael am_onyx am_puck am_santa "
    "bf_alice bf_emma bf_isabella bf_lily bm_daniel bm_fable bm_george bm_lewis"
).split()


def find_model_folder(folder: Path, marker: str) -> Path:
    if not (folder / marker).is_file():  # some archives hold one more folder level
        inner = [d for d in folder.glob("*/") if (d / marker).is_file()]
        if inner:
            return inner[0]
    return folder


class Voice:
    """One voice Home Assistant can pick: which engine makes it and how."""

    def __init__(self, name: str, engine, key, description: str, language: str) -> None:
        self.name, self.engine, self.key, self.description, self.language = name, engine, key, description, language


class Speaker:
    """What Kokoro and Piper share: the text pipeline, the cache, one sentence at a time across both,
    live requests before the background cache, and the learned speed for the playback buffer."""

    lock = threading.Lock()  # the CPU makes one piece at a time, whichever engine
    newest = 0  # number of the newest reply: an older one still being made stops
    live = 0
    live_lock = threading.Lock()
    last_live = 0.0

    def __init__(self, args: argparse.Namespace, label: str) -> None:
        import sherpa_onnx
        import tts_text

        self.sherpa = sherpa_onnx
        self.text = tts_text
        self.label = label
        self.speed = args.tts_speed
        self.silence = args.tts_silence
        self.threads = args.tts_threads
        self.sec_per_char = 0.15
        self.cache_dir = Path(args.tts_cache) if args.tts_cache else None
        self.cache_bytes = int(args.tts_cache_mb * 1024 * 1024)
        if self.cache_dir:
            try:
                self.cache_dir.mkdir(parents=True, exist_ok=True)
            except OSError as err:
                _LOGGER.warning("tts cache off: %s", err)
                self.cache_dir = None
        try:
            self.use_phonemes = hasattr(sherpa_onnx.GenerationConfig(), "phoneme_codepoints")
        except AttributeError:
            self.use_phonemes = False

    # ---- what each engine provides
    def rate(self, key) -> int: ...
    def _engine_for(self, key): ...  # (OfflineTts, sid)
    variant = ""

    # ---- shared
    def pieces(self, text: str) -> list[str]:
        """Sentences; very short ones joined to the next (each piece has a fixed cost); a long first
        piece cut at its first comma so the voice starts sooner."""
        out: list[str] = []
        for p in self.text.sentences(self.text.prepare(text)):
            if out and (len(out[-1].split()) < 4 or len(p.split()) < 3) and len(out[-1]) + len(p) < 140:
                out[-1] = out[-1] + " " + p
            else:
                out.append(p)
        if out and len(out[0]) > 70:
            cut = out[0].find(", ", 20, 70)
            if cut > 0:
                out[0:1] = [out[0][: cut + 1], out[0][cut + 2 :]]
        return out

    @classmethod
    def begin_live(cls) -> None:
        with cls.live_lock:
            cls.live += 1

    @classmethod
    def end_live(cls) -> None:
        with cls.live_lock:
            cls.live -= 1
            cls.last_live = time.monotonic()

    def _key(self, sentence: str, key) -> Path:
        h = hashlib.sha1(f"{self.label}|{self.variant}|{key}|{self.speed}|{self.silence}|{getattr(self, 'noise', '')}|{getattr(self, 'noise_w', '')}|{Speaker.loudness}|{Speaker.pitch}|{getattr(getattr(self, 'phon', None), 'lisp', '')}|{sentence}".encode()).hexdigest()
        return self.cache_dir / h[:2] / (h + ".pcm")

    def cached(self, sentence: str, key) -> bool:
        return bool(self.cache_dir) and self._key(sentence, key).is_file()

    def estimate(self, piece: str, key) -> float:
        return 0.0 if self.cached(piece, key) else len(piece) * self.sec_per_char

    def make(self, sentence: str, key) -> tuple[bytes, str]:
        """16-bit PCM for one piece, and how it was got (cache / made in N s)."""
        path = self._key(sentence, key) if self.cache_dir else None
        if path and path.is_file():
            try:
                os.utime(path)
                return path.read_bytes(), "cache"
            except OSError:
                pass
        with Speaker.lock:
            start = time.monotonic()
            pcm, guessed = self._generate(sentence, key)
            took = time.monotonic() - start
        if sentence:
            self.sec_per_char = 0.7 * self.sec_per_char + 0.3 * (took / len(sentence))
        if guessed:
            _LOGGER.debug("tts guessed: %s", ", ".join(guessed))
        if path and pcm:
            try:
                path.parent.mkdir(exist_ok=True)
                tmp = path.with_suffix(".tmp")
                tmp.write_bytes(pcm)
                tmp.replace(path)
            except OSError as err:
                _LOGGER.debug("tts cache write failed: %s", err)
        seconds = len(pcm) / (2 * self.rate(key)) if pcm else 0
        return pcm, f"{took:.2f} s for {seconds:.1f} s"

    pitch = 0.0  # semitones up (or down) for every voice; set from --tts-pitch

    def _adapt(self, ipa: str, key) -> str:  # per-model phoneme tweaks (Piper: joined sounds)
        return ipa

    def _generate(self, sentence: str, key) -> tuple[bytes, list[str]]:
        tts, sid = self._engine_for(key)
        so = self.sherpa
        guessed: list[str] = []
        shift = 2 ** (Speaker.pitch / 12)  # made this much slower, then played this much faster: same pace, higher voice
        try:
            gc = so.GenerationConfig()
            gc.sid, gc.speed, gc.silence_scale = sid, self.speed / shift, self.silence
            text = sentence
            if self.use_phonemes:
                ipa, guessed = self.phon.phonemes(sentence)
                if not ipa:
                    return b"", guessed
                gc.phoneme_codepoints = [[ord(c) for c in self._adapt(ipa, key)]]
            else:  # old sherpa-onnx: swap words its lexicon lacks for the nearest known ones
                text = " ".join(w if self.phon.known(re.sub(r"[^\w']", "", w)) else w.replace("w", "r") for w in sentence.split())
            audio = tts.generate(text, gc)
        except (AttributeError, TypeError):
            audio = tts.generate(sentence, sid=sid, speed=self.speed / shift)
        samples = audio.samples
        if shift != 1.0:
            try:
                import numpy as np

                a = np.asarray(samples, dtype=np.float32)
                samples = np.interp(np.arange(0, len(a) - 1, shift), np.arange(len(a)), a).astype(np.float32)
            except ImportError:
                pass
        return self._pcm(samples, int(audio.sample_rate)), guessed

    loudness = -16.0  # dBFS RMS every piece is brought to (0: leave as made); set from --tts-loudness

    @classmethod
    def _pcm(cls, samples, rate: int) -> bytes:
        """Float samples to 16-bit PCM: silence cut at both ends (leaving a short natural pause), and every
        piece brought to one loudness, so all voices and sentences play equally loud, peaks kept under clipping."""
        try:
            import numpy as np

            a = np.asarray(samples, dtype=np.float32)
            loud = np.flatnonzero(np.abs(a) > 0.01)
            if loud.size:
                a = a[max(0, loud[0] - int(0.04 * rate)) : loud[-1] + int(0.12 * rate)]
            if cls.loudness < 0 and a.size:
                voiced = a[np.abs(a) > 0.02]  # loudness of the speech, not the pauses
                rms = float(np.sqrt(np.mean(voiced**2))) if voiced.size else 0.0
                if rms > 1e-4:
                    gain = (10 ** (cls.loudness / 20)) / rms
                    peak = float(np.max(np.abs(a)))
                    gain = min(gain, 0.97 / peak if peak > 0 else gain, 8.0)
                    a = a * gain
            return (np.clip(a, -1.0, 1.0) * 32767).astype("<i2").tobytes()
        except ImportError:
            loud = [i for i, x in enumerate(samples) if abs(x) > 0.01]
            if loud:
                samples = samples[max(0, loud[0] - int(0.04 * rate)) : loud[-1] + int(0.12 * rate)]
            return array("h", (max(-32767, min(32767, int(x * 32767))) for x in samples)).tobytes()

    def prune_cache(self) -> None:
        if not self.cache_dir:
            return
        files = sorted(self.cache_dir.glob("*/*.pcm"), key=lambda p: p.stat().st_mtime)
        total = sum(p.stat().st_size for p in files)
        while files and total > self.cache_bytes:
            p = files.pop(0)
            total -= p.stat().st_size
            p.unlink(missing_ok=True)


class KokoroTts(Speaker):
    """Kokoro-82M: the most natural voices, about twice slower than real time on the N5050."""

    def __init__(self, args: argparse.Namespace) -> None:
        super().__init__(args, "kokoro")
        so = self.sherpa
        self.only = {v.strip() for v in args.kokoro_voices.split(",") if v.strip()}  # empty: offer all
        folder = find_model_folder(Path(args.kokoro_dir), "voices.bin")
        model = next((folder / m for m in ("model.int8.onnx", "model.onnx") if (folder / m).is_file()), None)
        lexicon = folder / "lexicon-us-en.txt"
        for path in (model, folder / "voices.bin", folder / "tokens.txt", lexicon):
            if path is None or not path.is_file():
                raise SystemExit(f"Kokoro model file missing in {folder}: {path}")
        self.variant = "int8" if model.name == "model.int8.onnx" else "fp32"
        start = time.monotonic()
        config = so.OfflineTtsConfig(
            model=so.OfflineTtsModelConfig(
                kokoro=so.OfflineTtsKokoroModelConfig(
                    model=str(model), voices=str(folder / "voices.bin"), tokens=str(folder / "tokens.txt"), lexicon=str(lexicon)
                ),
                num_threads=self.threads,
                provider="cpu",
            ),
            max_num_sentences=1,
        )
        self.tts = so.OfflineTts(config)
        self._rate = int(self.tts.sample_rate)
        self.phon = self.text.Phonemizer([str(lexicon)], extra=args.tts_lexicon, lisp=args.tts_lisp == "on")
        _LOGGER.info("Kokoro %s loaded in %.1f s (%s)", self.variant, time.monotonic() - start,
                     "own phonemes" if self.use_phonemes else "sherpa's lexicon: unknown words dropped")

    def voices(self) -> list[Voice]:
        return [
            Voice(n, self, i, ("American " if n[0] == "a" else "British ") + ("woman " if n[1] == "f" else "man ") + n[3:].title() + " (Kokoro)",
                  "en-US" if n[0] == "a" else "en-GB")
            for i, n in enumerate(KOKORO_SPEAKERS)
            if not self.only or n in self.only
        ]

    def rate(self, key) -> int:
        return self._rate

    def _engine_for(self, key):
        return self.tts, key


PIPER_GENDER = {f"piper_{n}": ", woman" for n in "hfc_female amy hifi_tts_92 kristin lessac ljspeech kathleen pda".split()}
PIPER_GENDER.update({f"piper_{n}": ", man" for n in "hfc_male ryan joe john bryce norman kusal mike sam reza_ibrahim danny kronk".split()})


class PiperTts(Speaker):
    """Piper (VITS) voices: plainer but several times faster than real time on the N5050. Each model is
    loaded the first time one of its voices is asked for; the two most recent stay in memory. A model
    with many speakers (arctic, libritts_r) offers the ones --piper-speakers names, each as its own voice."""

    KEEP = 2

    def __init__(self, args: argparse.Namespace) -> None:
        import json

        super().__init__(args, "piper")
        self.variant = "medium"
        self.root = Path(args.piper_dir)
        lexicon = self.root / "lexicon-en-us.txt"
        if not lexicon.is_file():
            raise SystemExit(f"Piper lexicon missing: {lexicon}")
        self.noise, self.noise_w = args.tts_noise, args.tts_noise_w
        self.load_lock = threading.Lock()  # one model loads once, even when asked from two threads
        wanted = {}  # model -> speakers to offer, from "arctic=slt,clb;libritts_r=12,40"
        for part in args.piper_speakers.split(";"):
            if "=" in part:
                model, names = part.split("=", 1)
                wanted[model.strip()] = [n.strip() for n in names.split(",") if n.strip()]
        self.voice_map = {}  # voice name -> (folder, onnx, lang, speaker id)
        for d in sorted(self.root.glob("vits-piper-*/")):
            onnx = next((p for p in d.glob("*.onnx")), None)
            parts = d.name.split("-")  # vits-piper-en_US-lessac-high
            if not (onnx and (d / "tokens.txt").is_file() and len(parts) >= 5):
                continue
            base = "piper_" + parts[3] + ("" if parts[4] == "medium" else "_" + parts[4])
            speakers = {}
            cfg = next(iter(d.glob("*.onnx.json")), None)
            if cfg:
                try:
                    speakers = json.loads(cfg.read_text()).get("speaker_id_map") or {}
                except (OSError, ValueError):
                    speakers = {}
            if len(speakers) > 1:
                ids = {str(v): v for v in speakers.values()}
                for name in wanted.get(parts[3], []):
                    sid = speakers.get(name, ids.get(name))
                    if sid is not None:
                        self.voice_map[f"{base}_{name}"] = (d, onnx, parts[2], int(sid))
            else:
                self.voice_map[base] = (d, onnx, parts[2], 0)
        if not self.voice_map:
            raise SystemExit(f"no Piper voices in {self.root}")
        self.joined = {}  # model folder -> [(pair, private char)], longest first, from piper_import's joined.json
        for folder, _, _, _ in self.voice_map.values():
            j = folder / "joined.json"
            if folder not in self.joined and j.is_file():
                try:
                    pairs = json.loads(j.read_text(encoding="utf-8"))
                    self.joined[folder] = sorted(pairs.items(), key=lambda kv: -len(kv[0]))
                except (OSError, ValueError):
                    pass
        self.loaded: dict = {}  # model folder -> OfflineTts, most recent last
        self.phon = self.text.Phonemizer([str(lexicon)], extra=args.tts_lexicon, style="espeak", lisp=args.tts_lisp == "on")
        _LOGGER.info("Piper: %d voices (%s)", len(self.voice_map), ", ".join(self.voice_map))

    def voices(self) -> list[Voice]:
        return [
            Voice(name, self, name, f"{name[6:].replace('_', ' ').title()} ({'American' if lang == 'en_US' else 'British'}{PIPER_GENDER.get(name, '')}, Piper)",
                  lang.replace("_", "-"))
            for name, (_, _, lang, _) in self.voice_map.items()
        ]

    def _adapt(self, ipa: str, key) -> str:
        for pair, pua in self.joined.get(self.voice_map[key][0], ()):
            ipa = ipa.replace(pair, pua)
        return ipa

    def _engine_for(self, key):
        with self.load_lock:
            folder, onnx, _, sid = self.voice_map[key]
            if folder in self.loaded:
                self.loaded[folder] = self.loaded.pop(folder)
                return self.loaded[folder], sid
            so = self.sherpa
            start = time.monotonic()
            tts = so.OfflineTts(so.OfflineTtsConfig(
                model=so.OfflineTtsModelConfig(
                    vits=so.OfflineTtsVitsModelConfig(model=str(onnx), tokens=str(folder / "tokens.txt"), lexicon="",
                                                      noise_scale=self.noise, noise_scale_w=self.noise_w),
                    num_threads=self.threads, provider="cpu"),
                max_num_sentences=1))
            self.loaded[folder] = tts
            while len(self.loaded) > self.KEEP:
                self.loaded.pop(next(iter(self.loaded)))
            _LOGGER.info("Piper model %s loaded in %.1f s", folder.name, time.monotonic() - start)
            return tts, sid

    def rate(self, key) -> int:
        return int(self._engine_for(key)[0].sample_rate)


class TtsHub:
    """All the voices, by the name Home Assistant uses, and the background cache-making."""

    def __init__(self, args: argparse.Namespace) -> None:
        self.engines = []
        engines = [e.strip() for e in args.tts_engines.split(",") if e.strip()]
        for name in engines:
            try:
                self.engines.append(KokoroTts(args) if name == "kokoro" else PiperTts(args))
            except SystemExit as err:
                _LOGGER.warning("tts engine %s not available: %s", name, err)
        if not self.engines:
            raise SystemExit("no text-to-speech engine could be loaded")
        self.voices = {v.name: v for e in self.engines for v in e.voices()}
        self.default = self.voices.get(args.tts_voice) or next(iter(self.voices.values()))
        self.state = Path(args.tts_cache) / "last-voice" if args.tts_cache else None
        self.last = self.default
        if self.state and self.state.is_file():
            self.last = self.voices.get(self.state.read_text().strip(), self.default)
        self.phrases = args.tts_phrases
        _LOGGER.info("tts: %d voices; default %s, last used %s, speed %.2f, %d threads",
                     len(self.voices), self.default.name, self.last.name, args.tts_speed, args.tts_threads)

    def voice_for(self, wanted) -> Voice:
        for name in ((wanted.name, wanted.speaker) if wanted else ()):
            if name and name in self.voices:
                v = self.voices[name]
                break
        else:
            v = self.default
        if v is not self.last:
            self.last = v
            try:
                if self.state:
                    self.state.write_text(v.name)
            except OSError:
                pass
        return v

    def warm(self) -> None:
        """Background: one tiny sentence per engine (the first is slow), then the phrases file in whichever
        voice Home Assistant last used, whenever the speaker has been quiet for a while; again if it changes."""
        for e in self.engines:
            # the voice Home Assistant last used (else the default), so the first real answer finds it loaded
            v = next((v for v in (self.last, self.default) if v.engine is e), None) or next(v for v in self.voices.values() if v.engine is e)
            start = time.monotonic()
            with Speaker.lock:
                e._generate("Hi.", v.key)
            _LOGGER.info("tts %s warm-up %.1f s", e.label, time.monotonic() - start)
        done_for = None
        while True:
            v = self.last
            if v is not done_for:
                try:
                    lines = [l.strip() for l in open(self.phrases, encoding="utf-8") if l.strip() and not l.startswith("#")]
                except OSError:
                    lines = []
                made, start = 0, time.monotonic()
                for line in lines:
                    for piece in v.engine.pieces(line):
                        if v is not self.last:
                            break
                        if v.engine.cache_dir and not v.engine.cached(piece, v.key):
                            while Speaker.live > 0 or time.monotonic() - Speaker.last_live < 5:
                                time.sleep(0.5)
                            v.engine.make(piece, v.key)
                            made += 1
                if v is self.last:
                    done_for = v
                    if made:
                        _LOGGER.info("tts cache: %d phrases made ahead for %s in %.0f s", made, v.name, time.monotonic() - start)
                    v.engine.prune_cache()
            time.sleep(10)


def build_info(engine, model_name: str, language: str, tts: "TtsHub | None" = None) -> Info:
    attribution = Attribution(name=engine.program, url=engine.url)
    return Info(
        asr=[
            AsrProgram(
                name=engine.program,
                description=engine.description,
                attribution=attribution,
                installed=True,
                version="4.0",
                models=[
                    AsrModel(
                        name=model_name,
                        description=model_name,
                        attribution=attribution,
                        installed=True,
                        languages=[language],
                        version="4.0",
                    )
                ],
            )
        ],
        tts=(
            [
                TtsProgram(
                    name="echo-tts",
                    description="Kokoro and Piper via sherpa-onnx, on the N5050",
                    attribution=Attribution(name="hexgrad / rhasspy", url="https://github.com/k2-fsa/sherpa-onnx"),
                    installed=True,
                    version="20",
                    voices=[
                        TtsVoice(
                            name=v.name,
                            description=v.description,
                            attribution=Attribution(name=v.engine.label, url="https://github.com/k2-fsa/sherpa-onnx"),
                            installed=True,
                            version="1.0",
                            languages=[v.language, "en"],
                        )
                        for v in tts.voices.values()
                    ],
                    supports_synthesize_streaming=True,
                )
            ]
            if tts
            else []
        ),
    )


# --------------------------------------------------------------------------- server


class Queue:
    """One transcription at a time; a waiting request is dropped if a newer one arrives."""

    def __init__(self) -> None:
        self.lock = asyncio.Lock()
        self.newest = 0

    def ticket(self) -> int:
        self.newest += 1
        return self.newest


class Handler(AsyncEventHandler):
    def __init__(
        self, info: Info, engine, queue: Queue, fixes: list, snapper: "Snapper", args: argparse.Namespace, tts, *rest
    ) -> None:
        super().__init__(*rest)
        self.tts = tts
        self.streaming = False
        self.stream_text = ""
        self.stream_sid = None
        self.stream_started = 0.0
        self.stream_stats = [0, 0.0]
        self.fixes = fixes
        self.snapper = snapper
        self.info = info
        self.engine = engine
        self.queue = queue
        self.args = args
        self.language = args.language
        self.converter = AudioChunkConverter(rate=RATE, width=WIDTH, channels=CHANNELS)
        self.audio = bytearray()

    async def reply(self, text: str) -> None:
        await self.write_event(Transcript(text=text, language=self.language).event())

    async def handle_event(self, event: Event) -> bool:
        if Describe.is_type(event.type):
            await self.write_event(self.info.event())
            return True

        if self.tts and TtsProgram is not None:
            handled = await self.handle_tts(event)
            if handled is not None:
                return handled

        if Transcribe.is_type(event.type):
            transcribe = Transcribe.from_event(event)
            if transcribe.language:
                self.language = transcribe.language
            return True

        if AudioStart.is_type(event.type):
            self.audio = bytearray()
            return True

        if AudioChunk.is_type(event.type):
            chunk = self.converter.convert(AudioChunk.from_event(event))
            self.audio.extend(chunk.audio)
            return True

        if AudioStop.is_type(event.type):
            await self.finish(bytes(self.audio))
            return False

        return True

    # ---------------------------------------------------------------- text to speech

    async def handle_tts(self, event: Event):
        """True/False when the event was text to speech, None when it was not."""
        if Synthesize.is_type(event.type):
            if self.streaming:
                return True  # sent alongside a stream for older clients; the stream carries the text
            syn = Synthesize.from_event(event)
            await self.speak(syn.text, self.tts.voice_for(syn.voice), one_block=True)
            return True
        if SynthesizeStart.is_type(event.type):
            start = SynthesizeStart.from_event(event)
            self.streaming = True
            self.stream_text = ""
            self.stream_sid = self.tts.voice_for(start.voice)
            self.stream_started = time.monotonic()
            self.stream_stats = [0, 0.0]
            return True
        if SynthesizeChunk.is_type(event.type):
            # the agent writes far faster than this laptop speaks: collect it all, then speak it smoothly
            self.stream_text += SynthesizeChunk.from_event(event).text
            return True
        if SynthesizeStop.is_type(event.type):
            if self.stream_text.strip():
                await self.speak(self.stream_text, self.stream_sid, one_block=True)
            self.stream_text = ""
            self.streaming = False
            await self.write_event(SynthesizeStopped().event())
            return True
        return None

    def cap(self, text: str) -> str:
        """At most --tts-max-chars of speech, ending at a sentence (a runaway answer would talk for a minute)."""
        limit = self.args.tts_max_chars
        if limit <= 0 or len(text) <= limit:
            return text
        cut = max(text.rfind(". ", 0, limit), text.rfind("! ", 0, limit), text.rfind("? ", 0, limit))
        if cut < limit // 3:
            cut = text.rfind(" ", 0, limit)
        _LOGGER.info("tts: reply cut from %d to %d characters", len(text), cut + 1)
        return text[: cut + 1]

    async def speak(self, text: str, voice: "Voice", one_block: bool) -> None:
        """Make the text one piece at a time, holding the start back just long enough that the rest
        will be ready before the Echo needs it: it then plays without gaps (a playback buffer)."""
        eng, key = voice.engine, voice.key
        Speaker.newest += 1
        mine = Speaker.newest
        text = self.cap(text)
        pieces = eng.pieces(text)
        began = time.monotonic()
        rate = await asyncio.to_thread(eng.rate, key)
        rate2 = 2 * rate
        held: list[bytes] = []
        sending = False
        sent_seconds = 0.0
        notes = []
        first = None
        step = 4096
        Speaker.begin_live()
        try:
            await self.write_event(AudioStart(rate=rate, width=2, channels=1).event())
            for i, piece in enumerate(pieces):
                if mine != Speaker.newest:  # a newer question came in: this answer is no longer wanted
                    notes.append("stopped: newer request")
                    break
                pcm, how = await asyncio.to_thread(eng.make, piece, key)
                notes.append(how)
                if pcm:
                    held.append(pcm)
                if not sending:
                    held_seconds = sum(len(p) for p in held) / rate2
                    still_to_make = sum(eng.estimate(p, key) for p in pieces[i + 1 :])
                    if held_seconds >= still_to_make + 0.3 or i == len(pieces) - 1:
                        sending = True
                        first = time.monotonic() - began
                if sending:
                    for pcm in held:
                        for k in range(0, len(pcm), step):
                            await self.write_event(AudioChunk(rate=rate, width=2, channels=1, audio=pcm[k : k + step]).event())
                        sent_seconds += len(pcm) / rate2
                    held = []
            await self.write_event(AudioStop().event())
        finally:
            Speaker.end_live()
        _LOGGER.info(
            "tts %s: %d piece(s), starts after %.2f s, all made in %.2f s, %.1f s of speech [%s]: %r",
            voice.name, len(pieces), first or 0.0, time.monotonic() - began, sent_seconds, "; ".join(notes), text[:120],
        )

    async def finish(self, pcm: bytes) -> None:
        args = self.args
        heard = len(pcm) / BYTES_PER_SECOND
        if not args.no_trim:
            pcm = trim_silence(pcm)
        limit = int(args.max_seconds * BYTES_PER_SECOND)
        if len(pcm) > limit:
            pcm = pcm[:limit]
        seconds = len(pcm) / BYTES_PER_SECOND
        if seconds < args.min_seconds:
            _LOGGER.info("%.1f s of audio (%.1f s after trim): too short, ignored", heard, seconds)
            await self.reply("")
            return

        ticket = self.queue.ticket()
        arrived = time.monotonic()
        async with self.queue.lock:
            if ticket != self.queue.newest:
                _LOGGER.info("%.1f s of audio: dropped, a newer request is waiting", heard)
                await self.reply("")
                return
            waited = time.monotonic() - arrived
            start = time.monotonic()
            try:
                text, note = await asyncio.to_thread(self.engine.transcribe, pcm, seconds, self.language)
            except Exception as err:  # noqa: BLE001 - report and send an empty transcript
                _LOGGER.error("transcription failed: %s", err)
                text, note = "", "error"
        fixed = self.snapper.snap(apply_fixes(text, self.fixes))
        if fixed != text:
            note = (note + ", " if note else "") + f"fixed from {text!r}"
            text = fixed
        words = re.findall(r"[A-Za-z']+", text)
        keep = {w.strip().lower() for w in args.keep_words.split(",") if w.strip()}
        if len(words) == 1 and words[0].lower() not in keep:
            note = (note + ", " if note else "") + f"ignored one-word {text!r} as noise"
            text = ""
        extra = f", {note}" if note else ""
        wait = f", waited {waited:.1f} s" if waited >= 0.5 else ""
        _LOGGER.info(
            "%.1f s heard -> %.1f s speech%s -> %.1f s%s: %r",
            heard,
            seconds,
            extra,
            time.monotonic() - start,
            wait,
            text,
        )
        await self.reply(text)


async def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--uri", default="tcp://0.0.0.0:10300")
    parser.add_argument("--engine", choices=["parakeet110m", "parakeet"], default="parakeet110m")
    parser.add_argument("--language", default="en")
    parser.add_argument("--model-name", default="", help="name shown in Home Assistant")
    parser.add_argument("--threads", type=int, default=2)
    parser.add_argument("--min-seconds", type=float, default=0.5, help="ignore shorter speech (after trimming)")
    parser.add_argument("--max-seconds", type=float, default=15.0, help="transcribe at most this much speech")
    parser.add_argument("--fixes", default="/etc/echo-stt-fixes.txt", help="extra 'wrong => right' corrections")
    parser.add_argument("--phrases", default="/etc/echo-stt-phrases.txt", help="extra command starts and [names]")
    parser.add_argument(
        "--fuzzy",
        type=float,
        default=0.0,
        help="fuzzy snapping: how close a command start must be to snap, e.g. 0.85 (default 0: off)",
    )
    parser.add_argument("--no-trim", action="store_true", help="do not cut silence off the ends")
    # parakeet
    parser.add_argument("--parakeet-dir", default="/opt/echo-stt/models/parakeet-v3")
    parser.add_argument("--parakeet110m-dir", default="/opt/echo-stt/models/parakeet-110m")
    # text to speech
    parser.add_argument("--tts", choices=["on", "off"], default="off", help="also speak")
    parser.add_argument("--tts-engines", default="kokoro,piper", help="which engines to load: kokoro, piper or both")
    parser.add_argument("--kokoro-dir", default="/opt/echo-stt/models/kokoro")
    parser.add_argument("--kokoro-voices", default="", help="Kokoro voices to offer, e.g. af_sarah,af_heart (empty: all 28)")
    parser.add_argument("--piper-dir", default="/opt/echo-stt/models/piper")
    parser.add_argument("--piper-speakers", default="",
                        help="speakers offered from many-speaker Piper models, e.g. 'arctic=slt,clb;libritts_r=12,40'")
    parser.add_argument("--tts-voice", default="piper_hfc_female", help="default voice: a Kokoro speaker (af_heart) or piper_<name>")
    parser.add_argument("--tts-speed", type=float, default=1.2, help="1.0 normal; higher is faster (and cheaper)")
    parser.add_argument("--tts-threads", type=int, default=2)
    parser.add_argument("--tts-lisp", choices=["on", "off"], default="off", help="off: lisp spellings (hewwo) are said as the real word (hello)")
    parser.add_argument("--tts-silence", type=float, default=0.2, help="pause scale inside a sentence")
    parser.add_argument("--tts-lexicon", default="/etc/echo-stt-lexicon.txt", help="extra 'word phonemes' lines")
    parser.add_argument("--tts-cache", default="/var/cache/echo-stt/tts", help="'' for no cache")
    parser.add_argument("--tts-cache-mb", type=float, default=300)
    parser.add_argument("--tts-phrases", default="/etc/echo-stt-tts-phrases.txt", help="replies to make ahead at start")
    parser.add_argument("--tts-noise", type=float, default=0.667, help="Piper: pitch/tone variation (0.667 default, 0.8-0.9 livelier)")
    parser.add_argument("--tts-noise-w", type=float, default=0.8, help="Piper: rhythm variation (0.8 default, 0.9-1.0 more natural)")
    parser.add_argument("--tts-pitch", type=float, default=0.0, help="raise (or lower, negative) every voice by this many semitones")
    parser.add_argument("--tts-loudness", type=float, default=-16.0, help="bring speech to this loudness, dBFS RMS (0: off)")
    parser.add_argument("--tts-max-chars", type=int, default=300, help="speak at most this much of a reply (0: all)")
    parser.add_argument("--keep-words", default="stop,pause,resume,cancel,next,previous,skip,yes,no,yeah,nope,thanks,help,louder,quieter,mute,unmute,goodnight",
                        help="one-word requests that are passed on; other single words are ignored as noise")
    parser.add_argument("--tts-say", default="", help="make this text, print the timing, write --out, and exit")
    parser.add_argument("--out", default="", help="WAV file for --tts-say")
    parser.add_argument("--debug", action="store_true")
    args = parser.parse_args()

    logging.basicConfig(level=logging.DEBUG if args.debug else logging.INFO)
    Speaker.loudness = args.tts_loudness
    Speaker.pitch = args.tts_pitch
    if args.tts_say:  # a timing run for install.sh and CI, without the server or speech-to-text
        args.tts_cache = ""
        hub = TtsHub(args)
        v = hub.default
        warm = time.monotonic()
        v.engine._generate("Hi.", v.key)  # the first piece pays a one-time setup cost
        print(f"  {v.name}: warm-up {time.monotonic() - warm:.2f} s")
        start = time.monotonic()
        pcm = b""
        for piece in v.engine.pieces(args.tts_say):
            part, how = v.engine.make(piece, v.key)
            pcm += part
            print(f"  {how}: {piece}")
        took = time.monotonic() - start
        rate = v.engine.rate(v.key)
        seconds = len(pcm) / (2 * rate)
        print(f"TTS {v.name}: {took:.2f} s for {seconds:.2f} s of speech (RTF {took / max(seconds, 0.01):.2f})")
        if args.out:
            import wave

            with wave.open(args.out, "wb") as w:
                w.setnchannels(1)
                w.setsampwidth(2)
                w.setframerate(rate)
                w.writeframes(pcm)
        raise SystemExit(0 if seconds > 0.3 else 1)

    if args.engine == "parakeet":
        engine = ParakeetEngine(args)
        model_name = args.model_name or Path(args.parakeet_dir).name
    else:
        engine = Parakeet110mEngine(args)
        model_name = args.model_name or Path(args.parakeet110m_dir).name
    tts = None
    if args.tts == "on":
        if TtsProgram is None:
            raise SystemExit("this wyoming package has no text-to-speech events; update it")
        tts = TtsHub(args)
        threading.Thread(target=tts.warm, daemon=True).start()
    info = build_info(engine, model_name, args.language, tts)
    _LOGGER.info("Listening on %s, engine %s (%s)", args.uri, args.engine, model_name)
    server = AsyncServer.from_uri(args.uri)
    fixes = load_fixes(args.fixes)
    _LOGGER.info("%d text corrections loaded", len(fixes))
    snapper = Snapper(args.phrases, args.fuzzy)
    _LOGGER.info("fuzzy snapping: %d phrases, %d names", len(snapper.phrases), len(snapper.names))
    await server.run(partial(Handler, info, engine, Queue(), fixes, snapper, args, tts))


if __name__ == "__main__":
    asyncio.run(main())
