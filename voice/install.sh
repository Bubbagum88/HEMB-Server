#!/usr/bin/env bash
# Installs or updates echo-stt on the N5050 (Arch). Run from the unpacked release folder:
#   sudo ./install.sh                     # Parakeet TDT-CTC 110M (default): fast, ~300-400 MB
#   sudo ENGINE=parakeet ./install.sh     # Parakeet TDT 0.6B v3: most accurate, ~1 GB, slower
# Text to speech is on by default, with two engines Home Assistant can pick voices from:
#   Piper (fast, plainer: amy, lessac, hfc_female, ryan, jenny_dioco, alan) and Kokoro (natural, slow here)
#   TTS_ENGINES=piper | kokoro | kokoro,piper (default)
#   KOKORO=auto (default)  downloads the int8 and full models once, times both here, keeps the faster
#   KOKORO=int8 | fp32     just that one          TTS=off      speech-to-text only
#   TTS_VOICE=af_heart  TTS_THREADS=2   (kept from /etc/echo-stt.conf on later runs)
#   TTS_SPEED=1.2   (speed, pitch, noise and lisp go back to normal on every install unless given here)
#   TTS_NOISE=0.8 TTS_NOISE_W=0.9   Piper's liveliness (pitch, rhythm); defaults 0.667 and 0.8
#   TTS_PITCH=2           raise every voice by 2 semitones (same speed); PIPER_SPEAKERS="libritts_r=12,40" to choose voices
#   PERF_GOVERNOR=0        leave the CPU's power-saving clock alone
# Safe to run again: it updates the files and restarts the service.
set -euo pipefail

ENGINE="${ENGINE:-parakeet110m}"
LANGUAGE="${LANGUAGE:-en}"
THREADS="${THREADS:-2}"
# earlier choices of voice and speed stay unless given again
if [ -f /etc/echo-stt.conf ]; then
  OLD_VOICE="$(sed -n 's/^TTS_VOICE=//p' /etc/echo-stt.conf)"; OLD_SPEED="$(sed -n 's/^TTS_SPEED=//p' /etc/echo-stt.conf)"
  OLD_TTS="$(sed -n 's/^TTS=//p' /etc/echo-stt.conf)"
fi
TTS="${TTS:-${OLD_TTS:-on}}"
case "${OLD_VOICE:-}" in piper_lessac_high|piper_ljspeech_high|piper_jenny*|piper_alan|piper_arctic*) OLD_VOICE=piper_hfc_female;; esac   # voices no longer shipped
TTS_VOICE="${TTS_VOICE:-${OLD_VOICE:-piper_hfc_female}}"
OLD_ENGINES="$( [ -f /etc/echo-stt.conf ] && sed -n 's/^TTS_ENGINES=//p' /etc/echo-stt.conf || true)"
TTS_ENGINES="${TTS_ENGINES:-${OLD_ENGINES:-kokoro,piper}}"
case "$TTS_ENGINES" in *kokoro*) ;; *) case "$TTS_VOICE" in [ab][fm]_*) TTS_VOICE=piper_hfc_female;; esac;; esac
OLD_KVOICES="$( [ -f /etc/echo-stt.conf ] && sed -n 's/^KOKORO_VOICES=//p' /etc/echo-stt.conf || true)"
KOKORO_VOICES="${KOKORO_VOICES:-${OLD_KVOICES:-af_sarah,af_heart,af_bella,bf_emma,am_adam}}"
# The standard Piper library (huggingface.co/rhasspy/piper-voices, en_US), fetched straight from it.
# name:quality. Women, then men; about 63 MB each (28 MB for low). Arctic, l2arctic and libritts are left out.
PV="https://huggingface.co/rhasspy/piper-voices/resolve/main/en/en_US"
PIPER_FEMALE="${PIPER_FEMALE:-hfc_female:medium amy:medium hifi_tts_92:medium kristin:medium lessac:medium ljspeech:medium kathleen:low}"
PIPER_MALE="${PIPER_MALE:-hfc_male:medium ryan:medium joe:medium john:medium bryce:medium norman:medium kusal:medium mike:medium sam:medium reza_ibrahim:medium danny:low}"
LIBRARY=""
for nq in $PIPER_FEMALE $PIPER_MALE; do n="${nq%%:*}"; q="${nq#*:}"; LIBRARY="$LIBRARY $n=$PV/$n/$q/en_US-$n-$q.onnx"; done
PIPER_VOICES="${PIPER_VOICES:-en_US-libritts_r-medium}"
# Raw Piper voices from Hugging Face (x.onnx + x.onnx.json), added as voice NAME: "name=URL-of-onnx ...".
# Your own finds go in PIPER_EXTRA the same way; a name left out of both lists is removed.
CHAR_VOICES="kronk=https://huggingface.co/russdill/kronk/resolve/main/en/en_US/kronk/medium/kronk-medium.onnx
pda=https://huggingface.co/Aquaaa123/piper-tts-pda-subnautica/resolve/main/pda.onnx"
OLD_EXTRA="$( [ -f /etc/echo-stt.conf ] && sed -n 's/^PIPER_EXTRA=//p' /etc/echo-stt.conf || true)"
PIPER_EXTRA="${PIPER_EXTRA:-${OLD_EXTRA:-}}"
CUSTOM_VOICES="$LIBRARY $CHAR_VOICES $PIPER_EXTRA"
OLD_SPEAKERS="$( [ -f /etc/echo-stt.conf ] && sed -n 's/^PIPER_SPEAKERS=//p' /etc/echo-stt.conf || true)"
case "$OLD_SPEAKERS" in *arctic*) OLD_SPEAKERS="";; esac   # Arctic is no longer shipped
# the build measured every LibriTTS-R voice's pitch and listed the highest (piper-speakers.txt)
HIGH="$(cat "$(dirname "$0")/piper-speakers.txt" 2>/dev/null || true)"
PIPER_SPEAKERS="${PIPER_SPEAKERS:-${OLD_SPEAKERS:-$HIGH}}"
# Every install puts the voices back to normal: Piper's own speed, pitch and liveliness, no lisp.
# Change one for a single install by giving it on the command line (TTS_SPEED=1.2 ./install.sh).
TTS_PITCH="${TTS_PITCH:-0}"
TTS_LISP="${TTS_LISP:-off}"
TTS_NOISE="${TTS_NOISE:-0.667}"
TTS_NOISE_W="${TTS_NOISE_W:-0.8}"
TTS_SPEED="${TTS_SPEED:-1.0}"
OLD_THREADS="$( [ -f /etc/echo-stt.conf ] && sed -n 's/^TTS_THREADS=//p' /etc/echo-stt.conf || true)"
THREADS_GIVEN="${TTS_THREADS:-}"
TTS_THREADS="${TTS_THREADS:-${OLD_THREADS:-2}}"
KOKORO="${KOKORO:-auto}"
TTSM=https://github.com/k2-fsa/sherpa-onnx/releases/download/tts-models
KOKORO_INT8_URL="$TTSM/kokoro-int8-multi-lang-v1_0.tar.bz2"
KOKORO_FP32_URL="$TTSM/kokoro-multi-lang-v1_0.tar.bz2"
HERE="$(cd "$(dirname "$0")" && pwd)"
DEST=/opt/echo-stt
ASR=https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models
P110_DIR=parakeet-110m
P110_URL="$ASR/sherpa-onnx-nemo-parakeet_tdt_ctc_110m-en-36000-int8.tar.bz2"
PARAKEET_DIR=parakeet-v3
PARAKEET_URL="$ASR/sherpa-onnx-nemo-parakeet-tdt-0.6b-v3-int8.tar.bz2"

if [ "$(id -u)" -ne 0 ]; then echo "Run with sudo."; exit 1; fi
case "$ENGINE" in parakeet110m|parakeet) ;; *) echo "ENGINE must be parakeet110m or parakeet"; exit 1;; esac

echo "== CPU check"
grep -qw avx /proc/cpuinfo || { echo "This CPU has no AVX; this build needs it."; exit 1; }

echo "== Earlier versions"
# whisper.cpp's server (echo-stt v1-v3) and Moonshine are no longer used: stop and remove them.
if [ -f /etc/systemd/system/echo-stt-whisper.service ]; then
  systemctl disable --now echo-stt-whisper.service 2>/dev/null || true
  rm -f /etc/systemd/system/echo-stt-whisper.service
fi
rm -rf "$DEST/bin" "$DEST/models/moonshine-base-en" "$DEST/models/moonshine-tiny-en"
rm -f "$DEST"/models/ggml-*.bin

echo "== User and folders"
id echo-stt >/dev/null 2>&1 || useradd --system --no-create-home --shell /usr/bin/nologin echo-stt
install -d "$DEST/models" "$DEST/wheels"
install -m 644 "$HERE/bridge.py" "$HERE/tts_text.py" "$HERE/test_client.py" "$HERE/test_tts.py" "$HERE/piper_import.py" "$HERE/jfk.wav" "$DEST/"
# old recordings were made with old voices and settings: start the voice cache fresh on every install
systemctl stop echo-stt-bridge.service 2>/dev/null || true
rm -rf /var/cache/echo-stt/tts
echo "== Voice cache cleared (stock replies are re-recorded when the bridge starts)"
if [ -f /etc/echo-stt-tts-phrases.txt ]; then   # add the new shipped lines, keep yours
  grep -vxF -f /etc/echo-stt-tts-phrases.txt "$HERE/tts-phrases.txt" >> /etc/echo-stt-tts-phrases.txt || true
else
  install -m 644 "$HERE/tts-phrases.txt" /etc/echo-stt-tts-phrases.txt
fi
[ -f /etc/echo-stt-lexicon.txt ] || printf '%s\n' "# Extra words for Kokoro: word, then its phonemes (Kokoro's phone set), e.g." \
  "# awexa ə w ˈ ɛ k s ə" > /etc/echo-stt-lexicon.txt
rm -f "$DEST"/wheels/*.whl
install -m 644 "$HERE"/wheels/*.whl "$DEST/wheels/"

echo "== Python environment"
command -v python3 >/dev/null || pacman -S --needed --noconfirm python
PYVER="$(python3 -c 'import sys;print(f"{sys.version_info[0]}{sys.version_info[1]}")')"
if ! ls "$DEST"/wheels/sherpa_onnx-*-cp"$PYVER"-*.whl >/dev/null 2>&1; then
  echo "   This package has no sherpa-onnx wheel for Python $PYVER:"; ls "$DEST/wheels"
  echo "   Rebuild it with PYTHON_VERSION set to this Python in the workflow."
  exit 1
fi
# A Python upgrade leaves the old venv pointing at a missing interpreter: rebuild it then.
if ! "$DEST/venv/bin/python" -c 'import sys' 2>/dev/null \
   || [ "$("$DEST/venv/bin/python" -c 'import sys;print(f"{sys.version_info[0]}{sys.version_info[1]}")')" != "$PYVER" ]; then
  rm -rf "$DEST/venv"
  python3 -m venv "$DEST/venv"
fi
"$DEST/venv/bin/pip" install --quiet --no-index --find-links "$DEST/wheels" --upgrade wyoming sherpa-onnx numpy
echo "== Checking sherpa-onnx loads on this CPU (a crash here = wrong build)"
"$DEST/venv/bin/python" -c 'import sherpa_onnx; print("   sherpa-onnx", getattr(sherpa_onnx, "__version__", "?"), "OK")'

fetch_model() {   # url, folder name under models/, a file that must be inside
  if [ ! -s "$DEST/models/$2/$3" ]; then
    tmp="$(mktemp -d)"
    curl -fL --retry 3 -o "$tmp/model.tar.bz2" "$1"
    echo "   unpacking (can take a few minutes on this CPU)"
    tar -xjf "$tmp/model.tar.bz2" -C "$tmp"
    rm -rf "$DEST/models/$2"
    marker="$(ls "$tmp"/*/"$3" "$tmp"/*/*/"$3" 2>/dev/null | head -1 || true)"
    [ -n "$marker" ] || { echo "   unexpected archive layout"; ls -R "$tmp" | head; exit 1; }
    src="$(dirname "$marker")"
    mv "$src" "$DEST/models/$2"
    rm -rf "$tmp"
  fi
}
avail_mb=$(awk '/MemAvailable/ {print int($2/1024)}' /proc/meminfo)
if [ "$ENGINE" = parakeet ]; then
  echo "== Memory check (Parakeet 0.6B needs about 1 GB free): ${avail_mb} MB available"
  if [ "$avail_mb" -lt 1100 ] && [ "${FORCE:-0}" != 1 ]; then
    echo "   Not enough free memory. Free some up, or run with FORCE=1 to try anyway."
    exit 1
  fi
  echo "== Model $PARAKEET_DIR (about 460 MB download)"
  fetch_model "$PARAKEET_URL" "$PARAKEET_DIR" encoder.int8.onnx
else
  echo "== Memory: ${avail_mb} MB available (Parakeet 110M needs about 400 MB)"
  echo "== Model $P110_DIR (about 100 MB download)"
  fetch_model "$P110_URL" "$P110_DIR" tokens.txt
fi
chown -R echo-stt:echo-stt "$DEST"

BENCH_TEXT="Hewwo! I'm Awexa. It's seventy two degrees and sunny, with a light breeze this afternoon."
bench() {   # model folder -> prints the real-time factor (lower is faster), or 99 if it failed
  out="$(sudo -u echo-stt "$DEST/venv/bin/python" "$DEST/bridge.py" --tts-say "$BENCH_TEXT" --tts-engines kokoro --tts-voice af_heart \
         --kokoro-dir "$1" --tts-speed "$TTS_SPEED" --tts-threads "$TTS_THREADS" 2>&1)" || { echo "$out" >&2; echo 99; return; }
  echo "$out" | sed 's/^/     /' >&2
  echo "$out" | sed -n 's/.*(RTF \([0-9.]*\)).*/\1/p' | tail -1
}
if [ "$TTS" = on ] && [[ ",$TTS_ENGINES," == *",piper,"* ]]; then
  install -d "$DEST/models/piper"
  if [ ! -s "$DEST/models/piper/lexicon-en-us.txt" ]; then
    curl -fsSL --retry 3 -o "$DEST/models/piper/lexicon-en-us.txt" "$TTSM/lexicon-en-us.txt"
  fi
  KEEP_NAMES=" $PIPER_VOICES "
  for cv in $CUSTOM_VOICES; do KEEP_NAMES="$KEEP_NAMES en_US-${cv%%=*}-medium "; done
  for d in "$DEST"/models/piper/vits-piper-*/; do   # voices dropped from the list go
    [ -d "$d" ] || continue
    n="$(basename "$d")"; n="${n#vits-piper-}"
    case "$KEEP_NAMES" in *" $n "*) ;; *) echo "   removing voice $n"; rm -rf "$d";; esac
  done
  for cv in $CUSTOM_VOICES; do
    name="${cv%%=*}"; url="${cv#*=}"; dir="$DEST/models/piper/vits-piper-en_US-$name-medium"
    if [ -s "$dir/tokens.txt" ] && [ ! -f "$dir/.import-v2" ]; then   # converted by an older installer
      python3 "$HERE/piper_import.py" "$dir" || echo "   could not update $name"
    fi
    if [ ! -s "$dir/tokens.txt" ]; then
      echo "== Piper voice $name (from $url)"
      install -d "$dir"
      if curl -fL --retry 3 -o "$dir/$name.onnx" "$url" && curl -fsSL --retry 3 -o "$dir/$name.onnx.json" "$url.json" \
         && python3 "$HERE/piper_import.py" "$dir"; then :; else echo "   could not add $name (skipped)"; rm -rf "$dir"; fi
    fi
  done
  for v in $PIPER_VOICES; do
    if [ ! -s "$DEST/models/piper/vits-piper-$v/tokens.txt" ]; then
      echo "== Piper voice $v (about 65 MB)"
      ( fetch_model "$TTSM/vits-piper-$v.tar.bz2" "piper/vits-piper-$v" tokens.txt ) || echo "   could not get $v (skipped)"
    fi
  done
  chown -R echo-stt:echo-stt "$DEST/models/piper"
  systemctl stop echo-stt-bridge.service 2>/dev/null || true
  for pv in piper_hfc_female; do
    echo "== Timing $pv on this CPU"
    sudo -u echo-stt "$DEST/venv/bin/python" "$DEST/bridge.py" --tts-say "$BENCH_TEXT" --tts-engines piper \
      --piper-dir "$DEST/models/piper" --tts-voice "$pv" --tts-speed "$TTS_SPEED" --tts-threads "$TTS_THREADS" \
      --tts-noise "$TTS_NOISE" --tts-noise-w "$TTS_NOISE_W" --piper-speakers "$PIPER_SPEAKERS" 2>&1 \
      | grep -E "RTF" | sed 's/^/     /' || echo "   (timing failed)"
  done
fi

if [ "$TTS" = on ] && [[ ",$TTS_ENGINES," == *",kokoro,"* ]]; then
  case "$KOKORO" in auto|int8|fp32) ;; *) echo "KOKORO must be auto, int8 or fp32"; exit 1;; esac
  if [ "$KOKORO" = auto ] && [ -s "$DEST/models/kokoro/voices.bin" ] && [ "${REBENCH:-0}" != 1 ]; then
    echo "== Kokoro: keeping the model chosen before ($(ls "$DEST/models/kokoro" | grep -o 'model[^ ]*onnx')); REBENCH=1 to time again"
  else
    # the bridge holds Parakeet in memory: stop it while Kokoro is timed
    systemctl stop echo-stt-bridge.service 2>/dev/null || true
    if [ "$KOKORO" != fp32 ]; then
      echo "== Kokoro int8 model (about 130 MB download)"
      fetch_model "$KOKORO_INT8_URL" kokoro-int8 voices.bin
    fi
    if [ "$KOKORO" != int8 ]; then
      echo "== Kokoro full model (about 350 MB download)"
      fetch_model "$KOKORO_FP32_URL" kokoro-fp32 voices.bin
    fi
    chown -R echo-stt:echo-stt "$DEST/models"
    if [ "$KOKORO" = auto ]; then
      echo "== Timing both on this CPU (the same sentence; RTF = seconds to make 1 s of speech)"
      echo "   int8:"; R8="$(bench "$DEST/models/kokoro-int8")"
      echo "   full:"; R32="$(bench "$DEST/models/kokoro-fp32")"
      echo "   int8 RTF $R8, full RTF $R32"
      if awk "BEGIN{exit !($R8 <= $R32)}"; then KEEP=int8; DROP=fp32; else KEEP=fp32; DROP=int8; fi
      echo "   keeping $KEEP"
      rm -rf "$DEST/models/kokoro-$DROP"
    else
      KEEP="$KOKORO"
      echo "== Timing Kokoro $KEEP on this CPU"; bench "$DEST/models/kokoro-$KEEP" >/dev/null
    fi
    rm -rf "$DEST/models/kokoro"
    mv "$DEST/models/kokoro-$KEEP" "$DEST/models/kokoro"
  fi
  if [ -z "$THREADS_GIVEN" ] && ! grep -q '^TTS_THREADS_TIMED=1' /etc/echo-stt.conf 2>/dev/null; then
    echo "== Timing 2 and 4 threads (the i3 has 2 cores, 4 hyperthreads); TTS_THREADS=N to choose yourself"
    systemctl stop echo-stt-bridge.service 2>/dev/null || true
    TTS_THREADS=2; echo "   2 threads:"; T2="$(bench "$DEST/models/kokoro")"
    TTS_THREADS=4; echo "   4 threads:"; T4="$(bench "$DEST/models/kokoro")"
    if awk "BEGIN{exit !($T4 < $T2 * 0.95)}"; then TTS_THREADS=4; else TTS_THREADS=2; fi
    echo "   2 threads RTF $T2, 4 threads RTF $T4: using $TTS_THREADS"
  fi
  avail_mb=$(awk '/MemAvailable/ {print int($2/1024)}' /proc/meminfo)
  echo "== Memory now: ${avail_mb} MB available (Kokoro adds about 200-400 MB once loaded)"
fi

if [ "${PERF_GOVERNOR:-1}" != 0 ] && ls /sys/devices/system/cpu/cpu0/cpufreq/scaling_governor >/dev/null 2>&1; then
  echo "== CPU clock: performance (plugged-in laptop; PERF_GOVERNOR=0 to skip)"
  cat > /etc/systemd/system/echo-stt-governor.service <<'UNIT'
[Unit]
Description=echo-stt: keep the CPU at full clock so replies start without a ramp-up

[Service]
Type=oneshot
ExecStart=/bin/sh -c 'for g in /sys/devices/system/cpu/cpu*/cpufreq/scaling_governor; do echo performance > "$g"; done'
RemainAfterExit=yes

[Install]
WantedBy=multi-user.target
UNIT
  systemctl daemon-reload
  systemctl enable --now echo-stt-governor.service || echo "   (could not set it; carrying on)"
fi

echo "== Service"
printf 'ENGINE=%s\nPARAKEET_DIR=%s\nP110_DIR=%s\nLANGUAGE=%s\nTHREADS=%s\nTTS=%s\nKOKORO_DIR=%s\nTTS_VOICE=%s\nTTS_SPEED=%s\nTTS_THREADS=%s\nTTS_THREADS_TIMED=1\nTTS_ENGINES=%s\nPIPER_DIR=%s\nTTS_NOISE=%s\nTTS_NOISE_W=%s\nPIPER_SPEAKERS=%s\nTTS_PITCH=%s\nPIPER_EXTRA=%s\nKOKORO_VOICES=%s\nTTS_LISP=%s\n' \
  "$ENGINE" "$DEST/models/$PARAKEET_DIR" "$DEST/models/$P110_DIR" "$LANGUAGE" "$THREADS" \
  "$TTS" "$DEST/models/kokoro" "$TTS_VOICE" "$TTS_SPEED" "$TTS_THREADS" "$TTS_ENGINES" "$DEST/models/piper" "$TTS_NOISE" "$TTS_NOISE_W" "$PIPER_SPEAKERS" "$TTS_PITCH" "$PIPER_EXTRA" "$KOKORO_VOICES" "$TTS_LISP" > /etc/echo-stt.conf
# replace whatever is there (an old copy, a link left by systemctl link/mask, a leftover symlink)
systemctl unmask echo-stt-bridge.service 2>/dev/null || true
rm -f /etc/systemd/system/echo-stt-bridge.service
install -m 644 "$HERE/systemd/echo-stt-bridge.service" /etc/systemd/system/echo-stt-bridge.service
systemctl daemon-reload
systemctl enable echo-stt-bridge.service
systemctl restart echo-stt-bridge.service

echo "== Waiting for the bridge to load the model"
for i in $(seq 1 120); do
  (exec 3<>/dev/tcp/127.0.0.1/10300) 2>/dev/null && break
  sleep 1
done

echo "== Test: transcribing jfk.wav through the bridge"
sudo -u echo-stt "$DEST/venv/bin/python" "$DEST/test_client.py" "$DEST/jfk.wav" || {
  echo "   Test failed. Logs:"; journalctl -u echo-stt-bridge -n 30 --no-pager; exit 1; }
if [ "$TTS" = on ]; then
  echo "== Test: speaking through the bridge"
  sudo -u echo-stt "$DEST/venv/bin/python" "$DEST/test_tts.py" "Hello! Awexa is ready to talk." --out /tmp/echo-tts-test.wav || {
    echo "   Test failed. Logs:"; journalctl -u echo-stt-bridge -n 30 --no-pager; exit 1; }
fi

echo
echo "Done ($ENGINE$([ "$TTS" = on ] && echo ", voices: $TTS_ENGINES, default $TTS_VOICE at speed $TTS_SPEED"))."
echo "Home Assistant: Settings > Devices & services > Wyoming Protocol > the 10300 entry > ... > Reload."
[ "$TTS" = on ] && echo "Then in Home Assistant: Developer tools > Actions > 'Text-to-speech: Clear TTS cache' > Perform action (HA keeps its own copies of old replies),
and Settings > Voice assistants > your assistant > Text-to-speech: echo-tts, and pick a voice (piper_hfc_female, piper_amy, piper_ryan, ... piper_kronk, piper_pda)."
echo "Text fixes: /etc/echo-stt-fixes.txt   Extra words: /etc/echo-stt-lexicon.txt   Replies made ahead: /etc/echo-stt-tts-phrases.txt"
echo "Logs: journalctl -u echo-stt-bridge -f"
