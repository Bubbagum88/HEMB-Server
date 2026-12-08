# Handoff: deploy HEMB on the Proxmox cluster (closed 2026-12-08)

All PRs from this thread are merged: #107 (tight packing), #111 (dashboard warnings, Storage card asks the
media machine's agent), #112 (Home Assistant Container, Mealie needs x86-64-v2, wizard blocks only apps that run
on HEMB's own machine). No unmerged branches.

## State of the cluster (when closed)
- pve1 .50 (Core 2 Duo, no x86-64-v2), pve2 .51. HEMB in CT200 at .52, packing tight.
- Guests: hemb-files .237 (Glances), hemb-home .238 on pve2 (Mealie, Radicale), hemb-media .239 (Jellyfin,
  Audiobookshelf), hemb-voice .240 (Home Assistant on port 80, echo-stt).
- Home Assistant token saved; linked: Jellyfin, caldav (Radicale), Glances, Wyoming speech, "HEMB voice" pipeline.
  Echo Dot (ESPHome satellite) connected. Jellyfin has an Anime library (/data/media/Anime).

## Open items
- Mealie: first sign-in by the owner, then link Mealie to Home Assistant (hemb apply).
- Audiobookshelf account is still "admin": owner runs `hemb logins set audiobookshelf --user root`.
- Death Note and Solo Leveling folders under Anime are empty (no files to scan).

## Generic HEMB bugs found, not fixed yet
- HA links and manual steps print :8123 even when the instance's port is different (here 80).
- Never edit app databases directly: Jellyfin looks users up by NormalizedUsername (a rename in SQLite broke login).
- Jellyfin first-user step should retry on 503 and verify the login afterwards.
- Proxmox API calls need longer timeouts on slow nodes; migrations must drop and re-add bind mounts (mp0).
- Build an image locally when a private image can't be pulled (echo-stt).
