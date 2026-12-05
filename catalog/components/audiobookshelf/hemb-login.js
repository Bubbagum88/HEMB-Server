// Offline login reset for Audiobookshelf (docs/login-recovery.md). Runs as a one-off container, from
// Audiobookshelf's own image, before every Audiobookshelf start, and does nothing unless HEMB asked for a reset it
// hasn't done yet (ABS_LOGIN_RESET holds a new request): then, with Audiobookshelf stopped, it writes the login
// HEMB keeps into absdatabase.sqlite with Audiobookshelf's own bcrypt library (users.pash), and turns the user on
// again. When no user has HEMB's name, the root user is renamed to it.
//
// Audiobookshelf's own advice for a lost root password is to stop it and edit the database (FAQ); this is that,
// done with the program's own hashing. The password reaches this container only through .env; it is never printed.
// It always exits 0: a reset that can't be done must not keep Audiobookshelf from starting. Its log says why.
'use strict'
const crypto = require('crypto')
const fs = require('fs')
const path = require('path')

const CONFIG = process.env.ABS_CONFIG || '/config'
const DB = path.join(CONFIG, 'absdatabase.sqlite')
const DONE = path.join(CONFIG, 'hemb-login-reset')

const say = (msg) => console.log('hemb-login: ' + msg)
const digest = (s) => crypto.createHash('sha256').update(s).digest('hex')

function load(names) {
  for (const n of names) {
    try {
      return require(n)
    } catch (e) {
      // the next place
    }
  }
  return null
}

function alreadyDone(request) {
  try {
    return fs.readFileSync(DONE, 'utf8').trim() === digest(request)
  } catch (e) {
    return false
  }
}

function markDone(request) {
  const tmp = DONE + '.new'
  const fd = fs.openSync(tmp, 'w')
  fs.writeSync(fd, digest(request) + '\n')
  fs.fsyncSync(fd)
  fs.closeSync(fd)
  fs.renameSync(tmp, DONE)
}

function main(done) {
  const request = process.env.ABS_LOGIN_RESET || ''
  const user = process.env.ABS_ADMIN_USER || ''
  const password = process.env.ABS_ADMIN_PASSWORD || ''
  if (!request || alreadyDone(request)) return done()
  if (!user || !password) {
    say('no user name or password to reset to; nothing changed')
    return done()
  }
  if (!fs.existsSync(DB)) {
    say("Audiobookshelf has no users yet: its first run makes the root user with HEMB's login")
    markDone(request)
    return done()
  }
  // the program's own libraries, where its image keeps them (ABS_APP for tests)
  const app = process.env.ABS_APP || '/app'
  const bcrypt = load([path.join(app, 'server/libs/bcryptjs'), 'bcryptjs'])
  const sqlite3 = load([path.join(app, 'node_modules/sqlite3'), 'sqlite3'])
  if (!bcrypt || !sqlite3) {
    say("this Audiobookshelf image doesn't have its bcrypt or sqlite3 library where HEMB looks; nothing changed")
    return done()
  }
  const db = new sqlite3.Database(DB)
  const finish = (msg) => {
    db.close(() => {
      if (msg) say(msg)
      done()
    })
  }
  db.all('SELECT id, username, type FROM users', (err, rows) => {
    if (err) return finish('reset failed: ' + err.message)
    let u = rows.find((r) => String(r.username).toLowerCase() === user.toLowerCase())
    let rename = false
    if (!u) {
      u = rows.find((r) => r.type === 'root')
      if (!u) return finish('no user is called ' + user + ', and there is no root user; nothing changed')
      rename = true
    }
    const pash = bcrypt.hashSync(password, 8)
    const sql = rename
      ? 'UPDATE users SET pash = ?, isActive = 1, username = ? WHERE id = ?'
      : 'UPDATE users SET pash = ?, isActive = 1 WHERE id = ?'
    const args = rename ? [pash, user, u.id] : [pash, u.id]
    db.run(sql, args, (err) => {
      if (err) return finish('reset failed: ' + err.message)
      markDone(request)
      finish(rename ? 'the root user ' + u.username + ' is now ' + user + ', with the password HEMB keeps' : u.username + "'s password is now the one HEMB keeps")
    })
  })
}

try {
  main(() => process.exit(0))
} catch (e) {
  say('reset failed: ' + e.message)
  process.exit(0)
}
