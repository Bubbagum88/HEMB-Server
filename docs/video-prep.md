# Preparing videos for older servers

Old CPUs (Core 2 Duo, early Atoms, Raspberry Pi 3) can't convert video while it plays. Jellyfin then has to send
files exactly as they are, so every device must be able to play them directly. Convert the library **once**, on a
fast computer, to a format everything plays:

- **Video:** H.264, 1080p or lower
- **Audio:** AAC stereo (keep a 5.1 track too if you have surround)
- **Container:** .mp4
- **Subtitles:** text `.srt` files next to the video (image subtitles from discs force live conversion)

## HandBrake (easiest)

Preset **General > Fast 1080p30** (or *HQ 1080p30 Surround*), *Subtitles*: add tracks as "burn in: no"
and export `.srt` where possible. Queue a whole folder and let it run overnight.

## ffmpeg (batch, on the desktop)

```
ffmpeg -i "Movie (2010).mkv" -map 0:v:0 -map 0:a:0 -c:v libx264 -preset slow -crf 20 -vf "scale='min(1920,iw)':-2" \
       -c:a aac -b:a 192k -ac 2 -movflags +faststart "Movie (2010).mp4"
ffmpeg -i "Movie (2010).mkv" -map 0:s:0 "Movie (2010).en.srt"      # text subtitles, if the source has them
```

## Naming (so Jellyfin finds the right posters and episodes)

```
movies/Movie Name (2010)/Movie Name (2010).mp4
tv/Show Name/Season 01/Show Name S01E01.mp4
```

In Jellyfin, under **Dashboard > Playback > Transcoding**, set hardware acceleration to *None*; if a file still
won't play somewhere, it's one that needs converting.
