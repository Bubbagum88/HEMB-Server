# Offline login reset for Jellyfin (docs/login-recovery.md). Runs as a one-off container before every Jellyfin
# start and does nothing unless HEMB asked for a reset it hasn't done yet (JELLYFIN_LOGIN_RESET holds a new
# request): then, with Jellyfin stopped, it writes the admin login HEMB keeps straight into jellyfin.db:
#
#   - the password, hashed the way Jellyfin hashes it ($PBKDF2-SHA512$iterations=210000$SALT$HASH, upper-case hex);
#   - the user is enabled again and its failed sign-ins counted from 0 (a lockout disables the account, and then
#     even the right password is refused);
#   - when no user has HEMB's name and there is exactly one administrator, that one is renamed to it.
#
# Jellyfin must be stopped: 10.10 and 10.11 keep every user in memory and write them back, so an edit made while
# it runs is lost. The password reaches this container only through .env; it is never printed.
# No exit code but 0: a reset that can't be done must not keep Jellyfin from starting. It says why in its log.
import hashlib
import os
import sqlite3
import sys

CONFIG = os.environ.get("JF_CONFIG", "/config")
DB = os.path.join(CONFIG, "data", "jellyfin.db")
DONE = os.path.join(CONFIG, "hemb-login-reset")

IS_ADMINISTRATOR, IS_DISABLED = 0, 2  # Jellyfin's PermissionKind


def say(msg):
    print("hemb-login: " + msg, flush=True)


def jellyfin_hash(password):
    salt = os.urandom(16)
    h = hashlib.pbkdf2_hmac("sha512", password.encode(), salt, 210000, 64)
    return "$PBKDF2-SHA512$iterations=210000$" + salt.hex().upper() + "$" + h.hex().upper()


def mark_done(request):
    tmp = DONE + ".new"
    with open(tmp, "w") as f:
        f.write(hashlib.sha256(request.encode()).hexdigest() + "\n")
        f.flush()
        os.fsync(f.fileno())
    os.replace(tmp, DONE)


def already_done(request):
    try:
        with open(DONE) as f:
            return f.read().strip() == hashlib.sha256(request.encode()).hexdigest()
    except OSError:
        return False


def main():
    request = os.environ.get("JELLYFIN_LOGIN_RESET", "")
    user = os.environ.get("JELLYFIN_ADMIN_USER", "")
    password = os.environ.get("JELLYFIN_ADMIN_PASSWORD", "")
    if not request or already_done(request):
        return
    if not user or not password:
        say("no user name or password to reset to; nothing changed")
        return
    if not os.path.exists(DB):
        say("Jellyfin has no users yet: its first run makes the admin with HEMB's login")
        mark_done(request)
        return
    db = sqlite3.connect(DB, timeout=30)
    try:
        cols = [r[1] for r in db.execute("PRAGMA table_info(Users)")]
        if "Username" not in cols or "Password" not in cols:
            say("jellyfin.db isn't laid out as expected (a Jellyfin older than 10.9?); nothing changed")
            return
        rows = db.execute("SELECT Id, Username FROM Users WHERE lower(Username) = lower(?)", (user,)).fetchall()
        rename = False
        if not rows:
            rows = db.execute(
                "SELECT u.Id, u.Username FROM Users u JOIN Permissions p ON p.UserId = u.Id "
                "WHERE p.Kind = ? AND p.Value = 1", (IS_ADMINISTRATOR,)).fetchall()
            if len(rows) != 1:
                names = ", ".join(r[1] for r in rows) or "none"
                say("no user is called %s, and there isn't exactly one administrator (%s): tell HEMB the "
                    "admin's name (hemb options jellyfin admin_user=NAME), then reset again; nothing changed"
                    % (user, names))
                return
            rename = True
        uid, old = rows[0]
        db.execute("UPDATE Users SET Password = ?, InvalidLoginAttemptCount = 0 WHERE Id = ?",
                   (jellyfin_hash(password), uid))
        db.execute("UPDATE Permissions SET Value = 0 WHERE UserId = ? AND Kind = ?", (uid, IS_DISABLED))
        if rename:
            db.execute("UPDATE Users SET Username = ? WHERE Id = ?", (user, uid))
            if "NormalizedUsername" in cols:
                db.execute("UPDATE Users SET NormalizedUsername = ? WHERE Id = ?", (user.upper(), uid))
        db.commit()
    finally:
        db.close()
    mark_done(request)
    if rename:
        say("the administrator %s is now %s, with the password HEMB keeps" % (old, user))
    else:
        say("%s's password is now the one HEMB keeps, and the account is unlocked" % old)


if __name__ == "__main__":
    try:
        main()
    except Exception as e:  # never keep Jellyfin from starting
        say("reset failed: %s" % e)
    sys.exit(0)
