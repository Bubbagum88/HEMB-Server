# The Echo speech bridge (Parakeet speech-to-text, Piper and Kokoro voices, one Wyoming service on TCP 10300) as a
# container, for HEMB's echo-stt component. Models are fetched on first start into /data (a volume), so the image
# stays small and switching engines is a restart. Built, tested and published by .github/workflows/voice.yml.
FROM python:3.12-slim-bookworm

RUN pip install --no-cache-dir "wyoming>=1.5" sherpa-onnx numpy \
    && useradd --system --uid 10300 --home-dir /data echo-stt \
    && mkdir /data && chown echo-stt /data

WORKDIR /app
COPY bridge.py tts_text.py piper_import.py test_client.py test_tts.py tts-phrases.txt docker-entrypoint.py ./

USER echo-stt
VOLUME /data
EXPOSE 10300
ENTRYPOINT ["python3", "/app/docker-entrypoint.py"]
