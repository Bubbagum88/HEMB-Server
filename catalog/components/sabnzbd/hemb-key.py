# Sets SABnzbd's API key to the one HEMB made, before SABnzbd starts, so Sonarr, Radarr and Home Assistant can be
# given it. SABnzbd keeps the key in sabnzbd.ini ([misc] api_key) and makes a random one only when there is none
# (sabnzbd/cfg.py). On a first start it also writes the download folders and categories HEMB uses. Only the api_key line is ever
# changed in an existing file, and only when it differs, so running it again changes nothing.
import os

KEY = os.environ["SABNZBD_API_KEY"]
INI = os.environ.get("CONFIG_DIR", "/config") + "/sabnzbd.ini"  # CONFIG_DIR is set only by HEMB's own test
LINE = "api_key = " + KEY

if os.path.exists(INI):
    lines = open(INI, encoding="utf-8").read().splitlines()
else:
    lines = ["[misc]", "download_dir = /data/downloads/usenet/incomplete", "complete_dir = /data/downloads/usenet/complete"]
    # Sonarr, Radarr and Lidarr refuse SABnzbd until the category they use is there. SABnzbd adds its own (movies,
    # tv, audio, software) only once something asks for the list, never one named music, and none when "*" exists.
    lines += ["[categories]", "[[*]]", "name = *", "order = 0", "pp = 3", "script = None", "priority = 0"]
    for order, name in enumerate(["movies", "tv", "music", "audio", "software"], 1):
        lines += ["[[%s]]" % name, "name = " + name, "order = %d" % order]

if "[misc]" not in lines:
    lines = ["[misc]"] + lines
start = lines.index("[misc]") + 1
end = next((i for i in range(start, len(lines)) if lines[i].startswith("[")), len(lines))
current = [i for i in range(start, end) if lines[i].split("=", 1)[0].strip() == "api_key"]
if current and lines[current[0]].strip() == LINE and os.path.exists(INI):
    raise SystemExit(0)
for i in reversed(current):
    del lines[i]
lines.insert(start, LINE)

with open(INI + ".hemb-tmp", "w", encoding="utf-8") as f:
    f.write("\n".join(lines) + "\n")
os.replace(INI + ".hemb-tmp", INI)
print("SABnzbd API key set")
