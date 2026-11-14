#!/usr/bin/env python3
"""Send a WAV file to a Wyoming speech-to-text server and print the transcript.

    python test_client.py some.wav                  # bridge on this machine
    python test_client.py some.wav --uri tcp://192.168.122.1:10300
"""

import argparse
import asyncio
import sys
import time
import wave

from wyoming.asr import Transcribe, Transcript
from wyoming.audio import AudioChunk, AudioStart, AudioStop
from wyoming.client import AsyncClient
from wyoming.info import Describe, Info


async def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("wav")
    parser.add_argument("--uri", default="tcp://127.0.0.1:10300")
    parser.add_argument("--language", default="en")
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
                print("server:", [(p.name, [m.name for m in p.models]) for p in info.asr])
                break

    with wave.open(args.wav, "rb") as wav:
        rate, width, channels = wav.getframerate(), wav.getsampwidth(), wav.getnchannels()
        frames = wav.readframes(wav.getnframes())

    start = time.monotonic()
    async with AsyncClient.from_uri(args.uri) as client:
        await client.write_event(Transcribe(language=args.language).event())
        await client.write_event(AudioStart(rate=rate, width=width, channels=channels).event())
        step = rate * width * channels // 10  # 100 ms chunks, like a satellite
        for i in range(0, len(frames), step):
            await client.write_event(
                AudioChunk(rate=rate, width=width, channels=channels, audio=frames[i : i + step]).event()
            )
        await client.write_event(AudioStop().event())
        while True:
            event = await client.read_event()
            if event is None:
                print("server closed the connection without a transcript")
                return 1
            if Transcript.is_type(event.type):
                text = Transcript.from_event(event).text
                print(f"transcript ({time.monotonic() - start:.1f} s): {text}")
                return 0 if text else 1


if __name__ == "__main__":
    sys.exit(asyncio.run(main()))
