#!/usr/bin/env python3
"""Ask the bridge to speak a sentence (Wyoming text-to-speech) and save what comes back.

    python test_tts.py "Hewwo! Awexa here."                 # plain request
    python test_tts.py "One. Two. Three." --stream           # streamed, as Home Assistant does with an AI agent
    python test_tts.py "Hi" --out hi.wav --uri tcp://192.168.122.1:10300
"""

import argparse
import asyncio
import sys
import time
import wave

from wyoming.audio import AudioChunk, AudioStart, AudioStop
from wyoming.client import AsyncClient
from wyoming.info import Describe, Info
from wyoming.tts import Synthesize, SynthesizeChunk, SynthesizeStart, SynthesizeStop, SynthesizeStopped, SynthesizeVoice


async def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("text")
    parser.add_argument("--uri", default="tcp://127.0.0.1:10300")
    parser.add_argument("--speaker", default=None)
    parser.add_argument("--stream", action="store_true")
    parser.add_argument("--out", default="")
    args = parser.parse_args()

    async with AsyncClient.from_uri(args.uri) as client:
        await client.write_event(Describe().event())
        while True:
            event = await client.read_event()
            if event is None:
                print("server closed the connection during describe")
                return 1
            if Info.is_type(event.type):
                info = Info.from_event(event)
                print("tts:", [(p.name, [v.name for v in p.voices], p.supports_synthesize_streaming) for p in info.tts])
                if not info.tts:
                    print("this bridge has no text-to-speech (TTS=off?)")
                    return 1
                break

    voice = SynthesizeVoice(name=args.speaker) if args.speaker else None
    pcm, rate, first = bytearray(), 24000, None
    start = time.monotonic()
    async with AsyncClient.from_uri(args.uri) as client:
        if args.stream:
            await client.write_event(SynthesizeStart(voice=voice).event())
            for word in args.text.split(" "):  # word by word, like an AI agent's reply arriving
                await client.write_event(SynthesizeChunk(text=word + " ").event())
            await client.write_event(Synthesize(text=args.text, voice=voice).event())
            await client.write_event(SynthesizeStop().event())
        else:
            await client.write_event(Synthesize(text=args.text, voice=voice).event())
        while True:
            event = await client.read_event()
            if event is None:
                print("server closed the connection")
                return 1
            if AudioStart.is_type(event.type):
                rate = AudioStart.from_event(event).rate
            elif AudioChunk.is_type(event.type):
                if first is None:
                    first = time.monotonic() - start
                pcm.extend(AudioChunk.from_event(event).audio)
            elif AudioStop.is_type(event.type) and not args.stream:
                break
            elif SynthesizeStopped.is_type(event.type):
                break
    took = time.monotonic() - start
    seconds = len(pcm) / (2 * rate)
    print(f"speech: {seconds:.1f} s of audio; first sound after {first or 0:.2f} s, all of it after {took:.2f} s")
    if args.out:
        with wave.open(args.out, "wb") as w:
            w.setnchannels(1)
            w.setsampwidth(2)
            w.setframerate(rate)
            w.writeframes(bytes(pcm))
    return 0 if seconds > 0.3 else 1


if __name__ == "__main__":
    sys.exit(asyncio.run(main()))
