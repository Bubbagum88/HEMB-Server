import math, random, colorsys
random.seed(42)
N, TAU = 12, 2 * math.pi
OFF = (0, 0, 0)
def clamp(x): return max(0, min(255, round(x)))
def add(a, b): return tuple(clamp(x + y) for x, y in zip(a, b))
def addall(*rings): 
    out = [OFF] * N
    for r in rings: out = [add(a, b) for a, b in zip(out, r)]
    return out
def sc(c, k): return tuple(clamp(x * max(0, k)) for x in c)
def mix(a, b, t): return tuple(clamp(a[i] * (1 - t) + b[i] * t) for i in range(3))
def hsv(h, s=1, v=1): return tuple(clamp(x * 255) for x in colorsys.hsv_to_rgb(h % 1, max(0,min(1,s)), max(0,min(1,v))))
def hx(c): return "%02X%02X%02X" % c
def ang(j): return j / N * TAU
def dist(a, b): d = (a - b) % N; return min(d, N - d)
def blob(pos, color, width=1.0):
    return [sc(color, max(0, math.cos(min(dist(j, pos) / (width * 2), 1) * math.pi / 2)) ** 2) for j in range(N)]
def comet(pos, color, tail=3.0, d=1):
    out = []
    for j in range(N):
        b = ((pos - j) * d) % N
        k = 1 - b if b < 1 else math.exp(-(b - 1) / tail) * (b < N - 1)
        if b > N - 1: k = (b - (N - 1))
        out.append(sc(color, k))
    return out

PINK, PURPLE, WHITE, RED, CYAN = (255,60,180), (150,40,255), (255,255,255), (255,0,0), (0,200,255)
ORANGE, YELLOW, GREEN, BLUE, TEAL = (255,90,0), (255,200,0), (0,255,60), (0,60,255), (0,255,180)
MOON, EARTHSHINE = (215,225,255), (6,7,14)

designs = []
def D(name, frames, loop=0): designs.append((name, loop, frames))

def frames_of(fn, n, ms): return [(ms, fn(i / n, i)) for i in range(n)]

# ---------- spinners & chasers ----------
D("Counter-spin pink purple", frames_of(lambda t,i: addall(comet(t*N*2, PINK), comet(-t*N*2+6, PURPLE, d=-1)), 48, 30))
D("Rainbow counter-spin", frames_of(lambda t,i: addall(comet(t*N, hsv(t)), comet(-t*N, hsv(t+.5), d=-1)), 48, 35))
D("Triple orbit", frames_of(lambda t,i: addall(blob(t*N, RED), blob(t*N*2+4, GREEN), blob(-t*N*3+8, BLUE)), 60, 35))
D("Washing machine", [(35, comet((math.sin(i/40*TAU)*1.5)*N/2, TEAL, tail=2)) for i in range(40)])
D("Larson scanner", [(40, comet(6 + 5.5*math.sin(i/32*TAU), RED, tail=1.2, d=1 if math.cos(i/32*TAU)>0 else -1)) for i in range(32)])
D("Theater chase", [(120, [hsv(i/9 + 0.0, 1, 1) if (j + i) % 3 == 0 else OFF for j in range(N)]) for i in range(9)])
D("Gear teeth", [(90, [sc(ORANGE, .2 + .8*((j + i) % 4 < 2)) for j in range(N)]) for i in range(8)])
D("Spinning wheel", frames_of(lambda t,i: [hsv(j/N + t, 1, (0.5+0.5*math.cos(ang(j)*3 - t*TAU*3))**2) for j in range(N)], 36, 40))
D("Pac-Man", [(110, [YELLOW if dist(j, i % N) <= 1 and not (i % 2 and j == i % N) else (sc(WHITE,.35) if j > i % N and j % 2 == 0 else OFF) for j in range(N)]) for i in range(N)] + [(300, [OFF]*N)])
D("Ants", [(140, [sc(ORANGE, 1 if (j + i) % 4 == 0 else (.25 if (j + i) % 4 == 1 else 0)) for j in range(N)]) for i in range(8)])
D("Chunchun birds", frames_of(lambda t,i: addall(*[blob(t*N + k*1.6 + 0.4*math.sin(t*TAU*2+k), hsv(.55+k*.05,.6,1), .6) for k in range(3)]), 48, 40))

# ---------- skip patterns ----------
def skip_order(step):
    order, seen, start = [], set(), 0
    while len(seen) < N:
        p = start
        while p not in seen: seen.add(p); order.append(p); p = (p + step) % N
        start += 1
    return order
for step, col, nm in [(5, PINK, "Skip 5 star"), (7, CYAN, "Skip 7 star"), (6, ORANGE, "Skip 6 pairs"), (5, None, "Skip 5 rainbow star")]:
    o = skip_order(step); fr = []
    for k in range(1, N + 1):
        lit = set(o[:k]); fr.append((70, [ (hsv(o.index(j)/N) if col is None else col) if j in lit else OFF for j in range(N)]))
    fr += [(70, fr[-1][1])] * 4
    for k in range(1, N + 1):
        gone = set(o[:k]); fr.append((50, [ (hsv(o.index(j)/N) if col is None else col) if j not in gone else OFF for j in range(N)]))
    fr += [(250, [OFF]*N)]
    D(nm, fr)
D("Star strobe skip 5", [(60, [WHITE if j in {(i*5 + m*5) % N for m in range(3)} else OFF for j in range(N)]) for i in range(N)])

# ---------- sine / wave ----------
D("Standing wave", frames_of(lambda t,i: [sc(mix(PURPLE, PINK, (math.sin(2*ang(j))*math.cos(t*TAU)+1)/2), .3+.7*abs(math.sin(2*ang(j))*math.cos(t*TAU))) for j in range(N)], 32, 40))
D("Phased interference", frames_of(lambda t,i: [sc(CYAN, ((math.sin(ang(j)*2 + t*TAU) + math.sin(ang(j)*3 - t*TAU*2))/2+1)/2) for j in range(N)], 48, 40))
D("Plasma", frames_of(lambda t,i: [hsv((math.sin(ang(j)+t*TAU)+math.sin(2*ang(j)-t*TAU)+math.sin(3*ang(j)+2*t*TAU))/6 + t, 1, .8+.2*math.sin(2*ang(j)+t*TAU)) for j in range(N)], 48, 40))
D("DNA helix", frames_of(lambda t,i: [add(sc(PINK, ((math.sin(ang(j)*2 + t*TAU)+1)/2)**3), sc(CYAN, ((math.sin(ang(j)*2 + t*TAU + math.pi)+1)/2)**3)) for j in range(N)], 36, 45))
D("Rainbow breathe", frames_of(lambda t,i: [hsv(t, 1, (math.sin(t*TAU*2 - math.pi/2)+1)/2*.9+.05)]*N, 60, 50))
D("Ocean", frames_of(lambda t,i: [mix(BLUE, TEAL, (math.sin(ang(j)*2 + t*TAU)*.6 + math.sin(ang(j)*5 - t*TAU*2)*.4 + 1)/2) for j in range(N)], 48, 60))
D("Aurora", frames_of(lambda t,i: [sc(mix(GREEN, PURPLE, (math.sin(ang(j)+t*TAU)+1)/2), .25+.75*((math.sin(ang(j)*3 - t*TAU*2)+1)/2)**2) for j in range(N)], 60, 60))
D("Lava lamp", frames_of(lambda t,i: [mix((200,10,0), (255,140,0), ((math.sin(ang(j)*1+t*TAU) + math.sin(ang(j)*2 - t*TAU*1.0+1))/2+1)/2) for j in range(N)], 60, 80))
D("Sakura drift", frames_of(lambda t,i: [mix((255,170,200), (255,40,120), (math.sin(ang(j)*2 - t*TAU)+1)/2) for j in range(N)], 40, 70))
D("Flow stripes", frames_of(lambda t,i: [hsv(.8 + .25*math.sin(ang(j)*2 + t*TAU), 1, 1) for j in range(N)], 40, 50))

# ---------- 3D-ish ----------
D("3D precession", frames_of(lambda t,i: [sc(mix(PINK, WHITE, (math.cos(ang(j)-t*TAU)+1)/2), .1+.9*((math.cos(ang(j)-t*TAU)+1)/2)**2.2) for j in range(N)], 24, 40))
D("Wobbling orbit", frames_of(lambda t,i: [sc(PURPLE, .08+.92*((math.cos(ang(j)-t*TAU)*(.5+.4*math.sin(2*t*TAU))+1)/2)**3) for j in range(N)], 60, 60))
D("Coin flip", frames_of(lambda t,i: [sc(YELLOW if math.cos(t*TAU)>0 else WHITE, abs(math.cos(t*TAU)) * (abs(math.sin(ang(j))) ** .5 if abs(math.cos(t*TAU))<.3 else 1)) for j in range(N)], 24, 40))
D("Tumbling ring", frames_of(lambda t,i: [hsv(.6+.1*math.sin(t*TAU), .8, .1+.9*((math.sin(ang(j))*math.sin(t*TAU*2) + math.cos(ang(j))*math.cos(t*TAU))/2+.5)**3) for j in range(N)], 48, 45))
D("Spiral galaxy", frames_of(lambda t,i: [hsv(.75 - .15*((j/N - t) % 1), .7, ((1 - ((j/N - t*2) % 1)) ** 3)*.9 + ((1 - ((j/N - t*2 + .5) % 1)) ** 3)*.9 + .05) for j in range(N)], 48, 40))

# ---------- sparkle, fire, weather ----------
def sparkle_frames(base, spark, n=40, ms=60, p=.15):
    fr, state = [], [0.0]*N
    for i in range(n):
        state = [s*.6 for s in state]
        for j in range(N):
            if random.random() < p: state[j] = 1
        fr.append((ms, [add(base, sc(spark, s)) for s in state]))
    return fr
D("Twinkle stars", sparkle_frames((4,4,12), WHITE))
D("Shimmer gold", sparkle_frames((60,30,0), YELLOW, p=.25))
D("Confetti", [(70, [hsv(random.random()) if random.random()<.3 else OFF for _ in range(N)]) for _ in range(30)])
def fire(n=48, ms=60, hot=(255,140,20), cool=(140,10,0)):
    fr, heat = [], [random.random() for _ in range(N)]
    for i in range(n):
        heat = [max(0, min(1, h*.75 + random.random()*.45 - .1)) for h in heat]
        fr.append((ms, [mix(cool, hot, h) if h > .1 else sc(cool,.3) for h in heat]))
    return fr
D("Campfire", fire())
D("Ice fire", fire(hot=(180,240,255), cool=(0,20,120)))
D("Candle", [(80, [sc((255,120,20), .55+.45*random.random()*random.random())]*N) for _ in range(40)])
def lightning():
    fr = [(400, [sc(BLUE,.06)]*N)]
    for _ in range(3):
        fr += [(40, [WHITE]*N), (60, [sc(BLUE,.06)]*N), (30, [sc(WHITE,.6)]*N), (random.randint(300,900), [sc(BLUE,.06)]*N)]
    return fr
D("Thunderstorm", lightning())
D("Rain ripples", sum([[ (50, [sc(CYAN, max(0, 1 - abs(dist(j, c) - r)/1.2) * (1 - r/7)) for j in range(N)]) for r in range(7)] for c in [0, 7, 3, 10, 5]], []))
def fireworks():
    fr = []
    for c in [hsv(random.random()) for _ in range(4)]:
        o = random.randrange(N)
        fr += [(60, blob(o, WHITE, .5))]
        for r in range(6): fr.append((55, [sc(c, max(0, 1 - abs(dist(j, o) - r)/1.2) * (1 - r/6)) for j in range(N)]))
        fr.append((150, [OFF]*N))
    return fr
D("Fireworks", fireworks())
D("Dancing shadows", frames_of(lambda t,i: addall(blob(6+5*math.sin(t*TAU), sc(WHITE,.8), 1.3), blob(6+5*math.sin(t*TAU*1.7+2), sc((255,200,120),.8), 1.3)), 60, 45))

# ---------- signals & fun ----------
D("Heartbeat", [(70, [sc(RED, k)]*N) for k in [.2,1,.4,.8,.3,.15,.1,.08,.06,.05,.05,.05,.1]])
D("Police", [(90, [RED if j < 6 else OFF for j in range(N)]), (90, [OFF]*N)] * 3 + [(90, [BLUE if j >= 6 else OFF for j in range(N)]), (90, [OFF]*N)] * 3)
D("Loading bar", [(80, [CYAN if j <= i else sc(CYAN,.08) for j in range(N)]) for i in range(N)] + [(300, [CYAN]*N), (200, [OFF]*N)])
D("Bouncing ball", [(30, blob(abs(math.sin(i/40*math.pi*3))*6 * (1 - i/60), GREEN, .7)) for i in range(60)] + [(300, [OFF]*N)])
D("Newton cradle", [(40, [sc(WHITE,.15) if 4 <= j <= 7 else OFF for j in range(N)][:]) for _ in range(1)] + [(40, addall([sc(WHITE,.15) if 4<=j<=7 else OFF for j in range(N)], blob(3 - 2*abs(math.sin(i/20*math.pi)) if (i//20)%2==0 else 8 + 2*abs(math.sin(i/20*math.pi)), WHITE, .5))) for i in range(40)])
def morse(text, color):
    code = {'A':'.-','W':'.--','E':'.','X':'-..-'}
    fr = []
    for ch in text:
        for s in code[ch]: fr += [(150 if s=='.' else 450, [color]*N), (150, [OFF]*N)]
        fr.append((300, [OFF]*N))
    return fr + [(900, [OFF]*N)]
D("Morse AWEXA", morse("AWEXA", PINK))
D("Binary counter", [(250, [CYAN if (i >> (j % 6)) & 1 and j < 6 else (sc(PINK,.6) if j >= 6 and (i >> (j-6)) & 1 else OFF) for j in range(N)]) for i in range(64)])
D("Yin yang", frames_of(lambda t,i: [WHITE if ((ang(j) - t*TAU) % TAU) < math.pi else sc(BLUE,.15) for j in range(N)], 24, 80))
D("Pendulum", [(35, comet(6 + 3*math.sin(i/30*TAU), YELLOW, tail=1.5, d=1 if math.cos(i/30*TAU) > 0 else -1)) for i in range(30)])
D("Clock sweep", [(500, addall(blob(i % N, sc(WHITE,.5), .5), [sc(PINK,.6) if j == 0 else OFF for j in range(N)])) for i in range(N)])

# ---------- moon ----------
def moon_ring(p):
    """p 0..1: 0 new, .25 first quarter, .5 full, .75 last quarter. Lit side on the right while waxing."""
    out = []
    c = math.cos(p * TAU)
    for j in range(N):
        x = math.sin(ang(j))                       # -1 left .. +1 right (LED 0 at the top)
        edge = (x - c) if p <= .5 else (-x - c)    # >0 means lit
        k = max(0, min(1, edge / .35 + .5))        # soft terminator
        out.append(add(EARTHSHINE, sc(MOON, k)))
    return out
D("Moon phases cycle", [(700, moon_ring(k / 16)) for k in range(16)])
for k, nm in enumerate(["New moon","Waxing crescent","First quarter","Waxing gibbous","Full moon","Waning gibbous","Last quarter","Waning crescent"]):
    glow = [(2500, moon_ring(k / 8))] + [(80, [sc(c, .85 + .15*math.cos(m/20*TAU)) for c in moon_ring(k/8)]) for m in range(20)]
    D(f"Moon: {nm}", glow)
