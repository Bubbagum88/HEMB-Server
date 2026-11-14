import math, colorsys
N = 12
TAU = 2 * math.pi
OFF = (0, 0, 0)
PINK, PURPLE, WHITE, RED = (255, 60, 180), (150, 40, 255), (255, 255, 255), (255, 0, 0)
CYAN, ORANGE = (0, 200, 255), (255, 90, 0)

def clamp(x): return max(0, min(255, round(x)))
def add(a, b): return tuple(clamp(x + y) for x, y in zip(a, b))
def sc(c, k): return tuple(clamp(x * k) for x in c)
def mix(a, b, t): return tuple(clamp(a[i] * (1 - t) + b[i] * t) for i in range(3))
def hsv(h, s=1, v=1): return tuple(clamp(x * 255) for x in colorsys.hsv_to_rgb(h % 1, s, v))
def hx(c): return "%02X%02X%02X" % c

def comet(pos, color, width=1.2, tail=3.0, direction=1):
    """Smooth comet at fractional LED position: sine-shaped head, exponential tail behind it."""
    px = []
    for j in range(N):
        d = ((j - pos) * direction) % N          # distance behind the head, 0..12
        if d > N / 2: d -= N                     # in front of the head -> negative
        if d < 0:   k = max(0, math.cos(min(-d / width, 1) * math.pi / 2)) ** 2
        else:       k = math.exp(-d / tail) * (0.5 + 0.5 * math.cos(min(d / (2 * width), 1) * math.pi / 2))
        px.append(sc(color, k))
    return px

def design(name, loop, frames):
    L = [f"name {name}", "leds 12", "once" if loop is None else f"loop {loop}"]
    L += [f"{ms}:" + ",".join(hx(p) for p in px) for ms, px in frames]
    return "\n".join(L)

def skip_fill(step, color, ms=60, hold=4, fade=True):
    """Light LEDs in the order 0, step, 2*step, ... (mod 12). Steps that share a factor with 12
    (like 6) only reach a few LEDs, so each lap shifts one LED over until all 12 are lit."""
    order, seen, start = [], set(), 0
    while len(seen) < N:
        p = start
        while p not in seen:
            seen.add(p); order.append(p); p = (p + step) % N
        start += 1
    frames, lit = [], []
    for p in order:
        lit.append(p)
        frames.append((ms, [color if j in lit else (sc(color, .25) if fade and j == (p + step) % N else OFF) for j in range(N)]))
    for _ in range(hold): frames.append((ms, [color] * N))
    return frames, order

D, extra = {}, []

# LISTEN: skip-5 star fill (opening), then two counter-rotating comets (loop)
fr, _ = skip_fill(5, PINK, ms=35, hold=2)
op = len(fr)
S = 36
for i in range(S):
    a = comet(i / S * N, PINK, direction=1)
    b = comet(-i / S * N + 6, PURPLE, direction=-1)
    fr.append((35, [add(x, y) for x, y in zip(a, b)]))
D["listen"] = design("Awexa star listen", op, fr)

# END: skip-7 un-fill (lights go out in a star pattern), once
_, order = skip_fill(7, PINK)
lit = set(range(N)); fr = []
for p in order:
    lit.discard(p); fr.append((30, [PINK if j in lit else OFF for j in range(N)]))
D["end"] = design("Awexa star fade", None, fr)

# THINK: counter-rotating twin comets, hue drifting pink->purple->pink
S = 48; fr = []
for i in range(S):
    t = i / S
    c1 = mix(PINK, PURPLE, (math.sin(t * TAU) + 1) / 2)
    c2 = mix(PURPLE, CYAN, (math.cos(t * TAU) + 1) / 2)
    a = comet(t * N * 2, c1, tail=2.5, direction=1)         # twice around per loop
    b = comet(-t * N * 2, c2, tail=2.5, direction=-1)
    fr.append((30, [add(x, y) for x, y in zip(a, b)]))
D["think"] = design("Awexa counter-spin", 0, fr)

# TALK: standing wave (two sine waves travelling opposite ways) -> pulsing nodes
S = 32; fr = []
for i in range(S):
    t = i / S * TAU
    px = []
    for j in range(N):
        x = j / N * TAU
        w = (math.sin(2 * x - t) + math.sin(2 * x + t)) / 2      # = sin(2x)cos(t)
        px.append(mix(PURPLE, PINK, (w + 1) / 2) if abs(w) > .05 else sc(PURPLE, .3))
        px[-1] = sc(px[-1], .35 + .65 * abs(w))
    fr.append((40, px))
D["talk"] = design("Awexa standing wave", 0, fr)

# ERROR: red shockwave from LED 0 outwards, twice
fr = []
for rep in range(2):
    for r in range(7):
        fr.append((35, [sc(RED, max(0, 1 - abs(min(j, N - j) - r) / 1.5)) for j in range(N)]))
    fr.append((80, [OFF] * N))
D["error"] = design("Awexa red shockwave", None, fr)

# TIMER: "3D tilted ring" precessing fast - bright near side, dim far side, white/pink
S = 24; fr = []
for i in range(S):
    phi = i / S * TAU
    px = []
    for j in range(N):
        th = j / N * TAU
        z = math.cos(th - phi)                    # depth of each LED on a tilted, spinning ring
        k = ((z + 1) / 2) ** 2.2
        px.append(sc(mix(PINK, WHITE, (z + 1) / 2), .1 + .9 * k))
    fr.append((40, px))
D["timer"] = design("Awexa 3D precession", 0, fr)

# DND: slow 3D orbit - a purple glow wobbling on a tilted axis (two sines, different speeds)
S = 60; fr = []
for i in range(S):
    t = i / S * TAU
    phi, tilt = t, .5 + .4 * math.sin(2 * t)
    px = [sc(PURPLE, .08 + .92 * ((math.cos(j / N * TAU - phi) * tilt + 1) / 2) ** 3) for j in range(N)]
    fr.append((70, px))
D["dnd"] = design("Awexa slow orbit", 0, fr)

# IDENTIFY: plasma rainbow (interfering sine waves drive the hue)
S = 48; fr = []
for i in range(S):
    t = i / S * TAU
    px = []
    for j in range(N):
        x = j / N * TAU
        h = (math.sin(x + t) + math.sin(2 * x - t) + math.sin(3 * x + 2 * t)) / 6 + i / S
        px.append(hsv(h, 1, .75 + .25 * math.sin(x * 2 + t)))
    fr.append((40, px))
D["identify"] = design("Awexa plasma", 0, fr)

# Extras (in the pack, not assigned): skip-6 fill, skip-7 fill, rainbow counter-spin, spooky
fr, _ = skip_fill(6, CYAN, ms=70, hold=6)
extra.append(design("Skip 6 cyan fill", 0, fr + [(50, [OFF] * N)] * 3))
fr, _ = skip_fill(7, ORANGE, ms=70, hold=6)
extra.append(design("Skip 7 orange star", 0, fr + [(50, [OFF] * N)] * 3))
S = 48; fr = []
for i in range(S):
    t = i / S
    a = comet(t * N, hsv(t), direction=1)
    b = comet(-t * N, hsv(t + .5), direction=-1)
    fr.append((35, [add(x, y) for x, y in zip(a, b)]))
extra.append(design("Rainbow counter-spin", 0, fr))
S = 40; fr = []
for i in range(S):
    t = i / S * TAU
    fl = .6 + .4 * math.sin(7 * t) * math.sin(3 * t + 1)
    fr.append((50, [sc(ORANGE, max(.05, fl * (0.6 + 0.4 * math.sin(j / N * TAU * 3 + t)))) for j in range(N)]))
extra.append(design("Awexa spooky flicker", 0, fr))

order = list(D)
L = ["hassmic ring pack 1", "name Awexa 2", "author Isaac",
     "about Pink and purple Awexa theme: star fills, counter-spins, standing waves and 3D orbits.", "shot halo"]
for k in order: L += ["design", D[k], "end"]
for e in extra: L += ["design", e, "end"]
for n, k in enumerate(order, 1): L.append(f"use {k} {n}")
open("awexa2.ringpack", "w").write("\n".join(L) + "\n")
for k in order: print(k, D[k].count("\n") - 2, "frames")
print("extras", len(extra))
