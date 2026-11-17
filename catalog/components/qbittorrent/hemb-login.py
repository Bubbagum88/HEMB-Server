# Sets qBittorrent's web login (user admin) to the password HEMB made, before qBittorrent starts. qBittorrent keeps
# only a PBKDF2 hash of it (PBKDF2-HMAC-SHA512, 100,000 rounds, 16-byte salt, as its src/base/utils/password.cpp
# does), in qBittorrent.conf. The file is changed only when the hash there doesn't match the password, so running it
# again changes nothing, and every other setting in the file is left as qBittorrent wrote it.
import base64
import hashlib
import os

CONF = "/config/qBittorrent/qBittorrent.conf"
KEY = "WebUI\\Password_PBKDF2="
password = os.environ["WEBUI_PASSWORD"].encode()


def matches(line):
    value = line[len(KEY):].strip().strip('"')
    if not value.startswith("@ByteArray(") or ":" not in value:
        return False
    salt, digest = value[len("@ByteArray("):-1].split(":", 1)
    try:
        want = base64.b64decode(digest)
        return hashlib.pbkdf2_hmac("sha512", password, base64.b64decode(salt), 100000) == want
    except ValueError:
        return False


if os.path.exists(CONF):
    lines = open(CONF, encoding="utf-8").read().splitlines()
else:
    # A first start: a starting config with the folders HEMB uses. qBittorrent fills in everything else.
    lines = ["[BitTorrent]", "Session\\DefaultSavePath=/data/downloads/torrents", "",
             "[Preferences]", "WebUI\\Address=*", "WebUI\\ServerDomains=*"]

current = [i for i, line in enumerate(lines) if line.startswith(KEY)]
if current and matches(lines[current[0]]) and any(line == "WebUI\\Username=admin" for line in lines):
    raise SystemExit(0)

salt = os.urandom(16)
digest = hashlib.pbkdf2_hmac("sha512", password, salt, 100000)
entry = KEY + '"@ByteArray(' + base64.b64encode(salt).decode() + ":" + base64.b64encode(digest).decode() + ')"'
lines = [line for line in lines if not line.startswith(KEY) and not line.startswith("WebUI\\Username=")]
if "[Preferences]" not in lines:
    lines += ["", "[Preferences]"]
at = lines.index("[Preferences]") + 1
lines[at:at] = ["WebUI\\Username=admin", entry]

os.makedirs(os.path.dirname(CONF), exist_ok=True)
with open(CONF + ".hemb-tmp", "w", encoding="utf-8") as f:
    f.write("\n".join(lines) + "\n")
os.replace(CONF + ".hemb-tmp", CONF)
print("qBittorrent web login set (user admin)")
