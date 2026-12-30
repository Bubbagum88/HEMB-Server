# Gives NZBGet the folders and categories HEMB uses, before NZBGet starts. Its own defaults are /downloads/completed
# and /downloads/intermediate, which don't exist here, and NZBGet pauses everything when a folder is missing; and
# Sonarr, Radarr and Lidarr refuse NZBGet until the category they use is there, spelled exactly the same (NZBGet has
# Movies, Series and Music). On a first start NZBGet's own starting nzbget.conf is copied first. In an existing file
# only a folder that's still NZBGet's default is changed, and only missing categories are added, so running it again
# changes nothing. It runs in NZBGet's own image, which has that starting file.
import os
import re

CONF = os.environ.get("CONFIG_DIR", "/config") + "/nzbget.conf"  # CONFIG_DIR and START are set only by HEMB's own test
START = os.environ.get("START", "/app/nzbget/share/nzbget/nzbget.conf")
FOLDERS = {"DestDir": ("/downloads/completed", "/data/downloads/usenet/complete"),
           "InterDir": ("/downloads/intermediate", "/data/downloads/usenet/incomplete")}
CATEGORIES = ["tv", "movies", "music"]
NAME = re.compile(r"\s*Category(\d+)\.Name\s*=(.*)", re.I)

with open(CONF if os.path.exists(CONF) else START, encoding="utf-8") as f:
    lines = f.read().splitlines()
before = list(lines) if os.path.exists(CONF) else None

fresh = False  # still on NZBGet's own folders: it can't have downloaded anything yet
for i, line in enumerate(lines):
    key, eq, value = line.partition("=")
    default, ours = FOLDERS.get(key.strip(), (None, None))
    if eq and default and value.strip() == default:
        lines[i], fresh = key + "=" + ours, True

have, last, at = {}, 0, len(lines)  # category names in small letters, the highest number, and where the list ends
for i, line in enumerate(lines):
    m = NAME.match(line)
    if not m:
        continue
    last, at = max(last, int(m.group(1))), i + 1
    name = m.group(2).strip()
    have[name.lower()] = name
    if fresh and name.lower() in CATEGORIES and name != name.lower():
        lines[i] = line[:m.start(2)] + name.lower()  # Movies: NZBGet reads names in any case, Radarr doesn't
for name in CATEGORIES:
    if name not in have:
        last += 1
        lines.insert(at, "Category%d.Name=%s" % (last, name))
        at += 1

if lines != before:
    with open(CONF + ".hemb-tmp", "w", encoding="utf-8") as f:
        f.write("\n".join(lines) + "\n")
    os.replace(CONF + ".hemb-tmp", CONF)
    print("NZBGet folders and categories set")
