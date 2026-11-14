#!/usr/bin/env python3
"""Turn a raw Piper voice (x.onnx + x.onnx.json, as found on Hugging Face) into the layout the bridge loads
(sherpa-onnx): tokens.txt from the phoneme map, plus the metadata sherpa-onnx reads from the model.

No libraries needed: an ONNX file is a protobuf ModelProto, and protobuf lets you add entries to a repeated
field by appending them to the end of the file. metadata_props is field 14 (key = 1, value = 2).

  piper_import.py FOLDER     (FOLDER holds exactly one *.onnx and its *.onnx.json)
"""
import json
import sys
from pathlib import Path


def _varint(n: int) -> bytes:
    out = bytearray()
    while True:
        b = n & 0x7F
        n >>= 7
        out.append(b | (0x80 if n else 0))
        if not n:
            return bytes(out)


def _field(num: int, data: bytes) -> bytes:  # length-delimited field
    return _varint(num << 3 | 2) + _varint(len(data)) + data


def meta_entry(key: str, value: str) -> bytes:
    return _field(14, _field(1, key.encode()) + _field(2, value.encode()))


def main(folder: Path) -> None:
    onnx = next(p for p in folder.glob("*.onnx"))
    cfg = json.loads(Path(str(onnx) + ".json").read_text())
    ids = cfg["phoneme_id_map"]
    # sherpa-onnx reads one character per token, but newer voices treat some pairs as one sound
    # (diphthongs "aɪ", "oʊ", affricates "tʃ"). Each pair gets a private character in tokens.txt, and
    # joined.json tells the bridge to send that character wherever the pair appears.
    joined = {}
    with open(folder / "tokens.txt", "w", encoding="utf-8") as f:
        for sym, num in ids.items():
            if len(sym) == 1:
                f.write(f"{sym} {num[0]}\n")
            elif sym:
                pua = chr(0xE000 + len(joined))
                joined[sym] = pua
                f.write(f"{pua} {num[0]}\n")
    (folder / "joined.json").write_text(json.dumps(joined, ensure_ascii=False))
    (folder / ".import-v2").write_text("ok\n")
    marker = folder / ".meta-added"
    if not marker.exists():
        meta = {
            "model_type": "vits",
            "comment": "piper",
            "language": "English",
            "voice": cfg.get("espeak", {}).get("voice", "en-us"),
            "has_espeak": "1",
            "n_speakers": str(cfg.get("num_speakers", 1)),
            "sample_rate": str(cfg.get("audio", {}).get("sample_rate", 22050)),
        }
        with open(onnx, "ab") as f:
            for k, v in meta.items():
                f.write(meta_entry(k, v))
        marker.write_text("ok\n")
    print(f"   {folder.name}: {len(ids)} tokens ({len(joined)} joined: {' '.join(joined)}), {cfg.get('audio', {}).get('sample_rate')} Hz")


if __name__ == "__main__":
    main(Path(sys.argv[1]))
