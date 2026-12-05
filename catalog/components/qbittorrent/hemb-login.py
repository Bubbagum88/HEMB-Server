# Sets qBittorrent's web login (WEBUI_USER, admin unless changed) to the password HEMB keeps, before qBittorrent
# starts. qBittorrent keeps only a PBKDF2 hash of it (PBKDF2-HMAC-SHA512, 100,000 rounds, 16-byte salt, as its
# src/base/utils/password.cpp does), in qBittorrent.conf. The file is changed only when the login there doesn't
# match, so running it again changes nothing, and every other setting in the file is left as qBittorrent wrote it.
#
# Where the login sits depends on the qBittorrent that wrote the file. Older ones keep it in [Preferences] as
# WebUI\Username and WebUI\Password_PBKDF2; qBittorrent 5 moves it, once, into its own [WebUI] section as Username
# and Password_PBKDF2 (and then ignores the old keys). So the login is written where this file's qBittorrent reads
# it: [WebUI] when the file has that section, else [Preferences] (a first start, which qBittorrent 5 then moves).
import base64
import hashlib
import os

CONF = os.environ.get("QBT_CONF", "/config/qBittorrent/qBittorrent.conf")  # QBT_CONF: only HEMB's own test
password = os.environ["WEBUI_PASSWORD"].encode()
user = os.environ.get("WEBUI_USER") or "admin"


def matches(value):
    value = value.strip().strip('"')
    if not value.startswith("@ByteArray(") or ":" not in value:
        return False
    salt, digest = value[len("@ByteArray("):-1].split(":", 1)
    try:
        want = base64.b64decode(digest)
        return hashlib.pbkdf2_hmac("sha512", password, base64.b64decode(salt), 100000) == want
    except ValueError:
        return False


def section_of(lines):
    """Each line's section name ("" before the first header)."""
    out, cur = [], ""
    for line in lines:
        s = line.strip()
        if s.startswith("[") and s.endswith("]"):
            cur = s[1:-1]
        out.append(cur)
    return out


if os.path.exists(CONF):
    lines = open(CONF, encoding="utf-8").read().splitlines()
else:
    # A first start: a starting config with the folders HEMB uses. qBittorrent fills in everything else.
    lines = ["[BitTorrent]", "Session\\DefaultSavePath=/data/downloads/torrents", "",
             "[Preferences]", "WebUI\\Address=*", "WebUI\\ServerDomains=*"]

if "[WebUI]" in (line.strip() for line in lines):
    section, user_key, pw_key = "WebUI", "Username=", "Password_PBKDF2="
else:
    section, user_key, pw_key = "Preferences", "WebUI\\Username=", "WebUI\\Password_PBKDF2="

secs = section_of(lines)
here = [(line, s) for line, s in zip(lines, secs) if s == section]
users = [line[len(user_key):] for line, _ in here if line.startswith(user_key)]
pws = [line[len(pw_key):] for line, _ in here if line.startswith(pw_key)]
if users == [user] and len(pws) == 1 and matches(pws[0]):
    raise SystemExit(0)

salt = os.urandom(16)
digest = hashlib.pbkdf2_hmac("sha512", password, salt, 100000)
value = '"@ByteArray(' + base64.b64encode(salt).decode() + ":" + base64.b64encode(digest).decode() + ')"'


def stale(line, s):
    """The login's old lines: in the section qBittorrent reads, and the older layout's keys left in [Preferences]."""
    if s == section and (line.startswith(user_key) or line.startswith(pw_key)):
        return True
    return s == "Preferences" and (line.startswith("WebUI\\Username=") or line.startswith("WebUI\\Password_PBKDF2="))


lines = [line for line, s in zip(lines, secs) if not stale(line, s)]
header = "[" + section + "]"
if header not in (line.strip() for line in lines):
    lines += ["", header]
at = [line.strip() for line in lines].index(header) + 1
lines[at:at] = [user_key + user, pw_key + value]

os.makedirs(os.path.dirname(CONF), exist_ok=True)
with open(CONF + ".hemb-tmp", "w", encoding="utf-8") as f:
    f.write("\n".join(lines) + "\n")
os.replace(CONF + ".hemb-tmp", CONF)
print("qBittorrent web login set (user " + user + ")")
