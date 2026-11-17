# Sets Deluge's web password to the one HEMB made, before Deluge starts. Deluge keeps only a salted SHA-1 of it in
# web.conf (pwd_sha1 = sha1(pwd_salt + password), as deluge/ui/web/auth.py checks it). On a first start it also
# writes core.conf with the folders and port HEMB uses and the Label plugin on (the *arr apps sort downloads by
# label); an existing core.conf is never touched. Running it again changes nothing when the password already matches.
import hashlib
import json
import os

PASSWORD = os.environ["DELUGE_WEB_PASSWORD"]
PORT = int(os.environ["TORRENT_PORT"])
CONFIG = os.environ.get("CONFIG_DIR", "/config")  # set only by HEMB's own test


def read(path):
    """A Deluge config file: a version object, then the settings."""
    text = open(path, encoding="utf-8").read()
    dec = json.JSONDecoder()
    version, end = dec.raw_decode(text)
    while end < len(text) and text[end].isspace():
        end += 1
    settings, _ = dec.raw_decode(text, end) if end < len(text) else ({}, end)
    return version, settings


def write(path, version, settings):
    with open(path + ".hemb-tmp", "w", encoding="utf-8") as f:
        f.write(json.dumps(version, indent=4) + json.dumps(settings, indent=4, sort_keys=True))
    os.replace(path + ".hemb-tmp", path)


def sha1(*parts):
    s = hashlib.sha1()
    for p in parts:
        s.update(p.encode("utf-8"))
    return s.hexdigest()


core = CONFIG + "/core.conf"
if not os.path.exists(core):
    write(core, {"file": 1, "format": 1}, {
        "download_location": "/data/downloads/torrents",
        "move_completed_path": "/data/downloads/torrents",
        "torrentfiles_location": "/config/torrents",
        "plugins_location": "/config/plugins",
        "geoip_db_location": "/usr/share/GeoIP/GeoIP.dat",
        "listen_ports": [PORT, PORT],
        "random_port": False,
        "enabled_plugins": ["Label"],
    })
    print("Deluge starting settings written")

web = CONFIG + "/web.conf"
version, settings = read(web) if os.path.exists(web) else ({"file": 2, "format": 1}, {})
salt = settings.get("pwd_salt", "")
if salt and settings.get("pwd_sha1") == sha1(salt, PASSWORD):
    raise SystemExit(0)
salt = sha1(os.urandom(32).hex())
settings["pwd_salt"], settings["pwd_sha1"] = salt, sha1(salt, PASSWORD)
write(web, version, settings)
print("Deluge web password set")
