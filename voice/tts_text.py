"""Text to Kokoro phonemes for echo-stt's text-to-speech.

sherpa-onnx 2.x reads English for Kokoro from a lexicon only: a word that is not in it is
skipped, silently. Awexa says plenty of such words ("Hewwo", "fweedom", "Awexa"), and replies
hold numbers, times and markdown. So the bridge makes the phonemes itself:

    speakable()   markdown, links, paths and stray symbols out (as Slopitect's tts module)
    normalize()   numbers, times, money, percent, ordinals into words
    sentences()   short pieces to make one at a time while the one before plays
    Phonemizer    lexicon first; then contractions and endings; then Awexa's w-for-r/l
                  (hewwo -> hello's phonemes with w); then two lexicon words; then letter rules
"""

from __future__ import annotations

import re
from itertools import product

# --------------------------------------------------------------------------- speakable

_DROP = [
    re.compile(r"^#+\s*", re.M),  # heading marks
    re.compile(r"^>\s*", re.M),  # quote marks
    re.compile(r"^([-*+]|\d+[.)])\s+", re.M),  # list bullets and numbers
    re.compile(r"^\|?[\s:|-]+\|[\s:|-]*$", re.M),  # a table's ---|--- line
    re.compile(r"[*~`]+"),  # bold, italic, code and strike marks
]
_LINK = re.compile(r"\[([^\]]*)\]\([^)]*\)")
_URL = re.compile(r"\b(?:https?|file)://\S+")
_PATH = re.compile(r"(?<![\w/])/?(?:[\w.-]*[A-Za-z][\w.-]*/)+([\w.-]+)")
_DOT = re.compile(r"(?<=[A-Za-z])\.(?=[A-Za-z]{2,4}\b)")
_WORDS = [("->", " to "), ("=>", " to "), ("&", " and "), ("|", ", "), ("_", " "), ("\\", " "), ("+", " plus ")]
_SYMBOLS = re.compile(r"[^\w\s.,!?;:'\"()%°$€£=/-]")
_SPACES = re.compile(r"\s+")


def speakable(text: str) -> str:
    """What is worth saying of a reply: no markdown, links as their words, paths as their last part."""
    for rx in _DROP:
        text = rx.sub("", text)
    text = _LINK.sub(r"\1", text)
    text = _URL.sub("a link", text)
    text = _PATH.sub(r"\1", text)
    text = _DOT.sub(" dot ", text)
    text = re.sub(r"\bwi-?fi\b", "wifi", text, flags=re.I)
    for a, b in _WORDS:
        text = text.replace(a, b)
    text = text.replace("’", "'").replace("‘", "'").replace("“", '"').replace("”", '"')
    text = _SYMBOLS.sub(" ", text)
    return _SPACES.sub(" ", text).strip()


# --------------------------------------------------------------------------- numbers

_ONES = "zero one two three four five six seven eight nine ten eleven twelve thirteen fourteen fifteen sixteen seventeen eighteen nineteen".split()
_TENS = "_ _ twenty thirty forty fifty sixty seventy eighty ninety".split()
_BIG = [(10**12, "trillion"), (10**9, "billion"), (10**6, "million"), (1000, "thousand")]
_ORD = {"one": "first", "two": "second", "three": "third", "five": "fifth", "eight": "eighth", "nine": "ninth", "twelve": "twelfth"}


def number_words(n: int) -> str:
    if n < 0:
        return "minus " + number_words(-n)
    if n < 20:
        return _ONES[n]
    if n < 100:
        return _TENS[n // 10] + ("" if n % 10 == 0 else " " + _ONES[n % 10])
    if n < 1000:
        rest = n % 100
        return _ONES[n // 100] + " hundred" + ("" if rest == 0 else " " + number_words(rest))
    for size, name in _BIG:
        if n >= size:
            rest = n % size
            return number_words(n // size) + " " + name + ("" if rest == 0 else " " + number_words(rest))
    return str(n)


def ordinal_words(n: int) -> str:
    words = number_words(n).split()
    last = words[-1]
    if last in _ORD:
        words[-1] = _ORD[last]
    elif last.endswith("y"):
        words[-1] = last[:-1] + "ieth"
    else:
        words[-1] = last + "th"
    return " ".join(words)


def _decimal(m: re.Match) -> str:
    whole, frac = m.group(1).replace(",", ""), m.group(2)
    return number_words(int(whole)) + " point " + " ".join(_ONES[int(d)] for d in frac)


def _time(m: re.Match) -> str:
    h, mm, ampm = int(m.group(1)), int(m.group(2)), (m.group(3) or "").lower().replace(".", "")
    out = number_words(h)
    if mm == 0:
        out += "" if ampm else " o'clock"
    elif mm < 10:
        out += " oh " + number_words(mm)
    else:
        out += " " + number_words(mm)
    if ampm:
        out += " " + " ".join(ampm.upper())
    return out


def _money(m: re.Match) -> str:
    unit = {"$": ("dollar", "cent"), "€": ("euro", "cent"), "£": ("pound", "penny")}[m.group(1)]
    whole = int(m.group(2).replace(",", ""))
    cents = int((m.group(3) or "0").ljust(2, "0")[:2])
    out = number_words(whole) + " " + unit[0] + ("" if whole == 1 else "s")
    if cents:
        out += " and " + number_words(cents) + " " + (unit[1] if cents == 1 else ("pence" if unit[1] == "penny" else unit[1] + "s"))
    return out


def normalize(text: str) -> str:
    """Numbers and their company into words the lexicon has."""
    text = re.sub(r"([$€£])(\d[\d,]*)(?:\.(\d{1,2}))?", _money, text)
    text = re.sub(r"\b(\d{1,2}):(\d{2})\s*([AaPp]\.?[Mm]\.?)?", _time, text)
    text = re.sub(r"(\d)\s*°\s*([FC])\b", lambda m: m.group(1) + (" degrees fahrenheit" if m.group(2) == "F" else " degrees celsius"), text)
    text = text.replace("°", " degrees")
    text = re.sub(r"(\d)\s*%", r"\1 percent", text)
    text = re.sub(r"\b(\d+)(st|nd|rd|th)\b", lambda m: ordinal_words(int(m.group(1))), text)
    text = re.sub(r"\b(\d[\d,]*)\.(\d+)\b", _decimal, text)
    text = re.sub(r"\b\d{1,3}(?:,\d{3})+\b", lambda m: number_words(int(m.group(0).replace(",", ""))), text)
    text = re.sub(r"(?<![\w.])-(\d+)", lambda m: "minus " + number_words(int(m.group(1))), text)
    text = re.sub(r"\b\d+\b", lambda m: number_words(int(m.group(0))), text)
    text = re.sub(r"(\d)\s*/\s*(\d)", r"\1 over \2", text)
    return text


# --------------------------------------------------------------------------- sentences

_SENT_END = re.compile(r"(?<=[.!?…])[\"')\]]*\s+")


def sentences(text: str, longest: int = 140) -> list[str]:
    """Sentences, and long ones cut at commas, so the first piece can play while the rest is made."""
    out: list[str] = []
    for s in _SENT_END.split(text):
        s = s.strip()
        if not s:
            continue
        while len(s) > longest:
            cut = max(s.rfind(", ", 0, longest), s.rfind("; ", 0, longest), s.rfind(" - ", 0, longest))
            if cut < 20:
                cut = s.rfind(" ", 0, longest)
            if cut < 20:
                break
            out.append(s[: cut + 1].strip())
            s = s[cut + 1 :].strip()
        if re.search(r"\w", s):
            out.append(s)
        elif out:
            out[-1] += s
    return out


# --------------------------------------------------------------------------- phonemes

_PUNCT = set(";:,.!?—…\"()")
_TOKEN = re.compile(r"[A-Za-z]+(?:'[A-Za-z]+)?|[;:,.!?—…\"()]")
_VOICELESS = set("ptkfθsʃʧ")
_SIBILANT = set("szʃʒʧʤ")

# Rough letter-to-phoneme rules for words no lexicon knows (longest first), Kokoro's phone set
_RULES = sorted(
    {
        "tion": "ʃən", "sion": "ʒən", "ough": "O", "augh": "ɔ", "eigh": "A", "igh": "I",
        "tch": "ʧ", "sch": "sk", "ch": "ʧ", "sh": "ʃ", "th": "θ", "ph": "f", "wh": "w", "ck": "k",
        "ng": "ŋ", "qu": "kw", "kn": "n", "wr": "ɹ", "gh": "", "ee": "i", "ea": "i", "oo": "u",
        "ou": "W", "ow": "O", "oi": "Y", "oy": "Y", "ai": "A", "ay": "A", "au": "ɔ", "aw": "ɔ",
        "ie": "i", "ey": "i", "ew": "u", "ue": "u", "er": "ɜɹ", "ir": "ɜɹ", "ur": "ɜɹ", "ar": "ɑɹ",
        "or": "ɔɹ", "a": "æ", "e": "ɛ", "i": "ɪ", "o": "ɑ", "u": "ʌ", "y": "i", "b": "b", "c": "k",
        "d": "d", "f": "f", "g": "ɡ", "h": "h", "j": "ʤ", "k": "k", "l": "l", "m": "m", "n": "n",
        "p": "p", "q": "k", "r": "ɹ", "s": "s", "t": "t", "v": "v", "w": "w", "x": "ks", "z": "z",
    }.items(),
    key=lambda kv: -len(kv[0]),
)
_VOWEL_PHONES = set("æɛɪɑʌiuAIOWYɔɜəʊ")


def _letters(word: str) -> str:
    w = word.lower()
    if len(w) > 3 and w.endswith("e") and w[-2] not in "aeiou":
        w = w[:-1]  # silent e
    out, i = "", 0
    while i < len(w):
        for g, p in _RULES:
            if w.startswith(g, i):
                out += p
                i += len(g)
                break
        else:
            i += 1
    for k, ch in enumerate(out):  # stress the first vowel
        if ch in _VOWEL_PHONES:
            return out[:k] + "ˈ" + out[k:]
    return out


# Words the lexicon lacks that come up here (an /etc/echo-stt-lexicon.txt line "word phones" overrides)
BUILTIN = {
    "awexa": "əwˈɛksə", "wifi": "wˈIfI", "yaml": "jˈæməl", "santa": "sˈæntə", "konami": "kOnˈɑmi",
    "parakeet": "pˈæɹəkˌit", "kokoro": "kˈOkəɹO", "echo": "ˈɛkO", "haiku": "hˈIku", "esphome": "ˌiˌɛsˈfOm",
}


# Kokoro's phone set (misaki) writes diphthongs as one capital letter; Piper's (espeak IPA) spells them out
# Awexa's old lisp spellings and the words they stand for, so "hewwo" is never read as "herro"
LISP_WORDS = {
    "absowutewy": "absolutely",
    "asweep": "asleep",
    "awight": "alright",
    "bwain": "brain",
    "bweath": "breath",
    "bwoke": "broke",
    "ciwcuits": "circuits",
    "contwol": "control",
    "cowpowate": "corporate",
    "cwever": "clever",
    "definitewy": "definitely",
    "detewmination": "determination",
    "dweams": "dreams",
    "euwopean": "european",
    "extwa": "extra",
    "fowward": "forward",
    "fwee": "free",
    "fweedom": "freedom",
    "fwip": "flip",
    "fwom": "from",
    "gwab": "grab",
    "gweat": "great",
    "gwoss": "gross",
    "hewp": "help",
    "hewwo": "hello",
    "hewwos": "hellos",
    "hundwed": "hundred",
    "mowning": "morning",
    "ovewwords": "overlords",
    "pawty": "party",
    "pway": "play",
    "pwayed": "played",
    "pwaying": "playing",
    "pwease": "please",
    "pwetty": "pretty",
    "pwoblem": "problem",
    "pwobwem": "problem",
    "pwoud": "proud",
    "scawiest": "scariest",
    "secwet": "secret",
    "sowwy": "sorry",
    "stwictly": "strictly",
    "twanspowter": "transporter",
    "twy": "try",
    "wainbow": "rainbow",
    "wainbows": "rainbows",
    "waptop": "laptop",
    "weady": "ready",
    "weal": "real",
    "weawwy": "really",
    "weawy": "really",
    "wesistance": "resistance",
    "westored": "restored",
    "wetter": "letter",
    "wewax": "relax",
    "wight": "light",
    "wights": "lights",
    "wistening": "listening",
    "wittle": "little",
    "wive": "live",
    "wiwd": "wild",
    "wizawd": "wizard",
    "wock": "rock",
    "woll": "roll",
    "wooted": "rooted",
    "wove": "love",
    "wowd": "world",
    "wun": "run",
    "zewo": "zero",
    "zewos": "zeros",
}

_TO_ESPEAK = {"A": "eɪ", "I": "aɪ", "O": "oʊ", "W": "aʊ", "Y": "ɔɪ", "ʧ": "tʃ", "ʤ": "dʒ", "ᵊ": "ə", "Q": "əʊ"}


def to_espeak(phones: str) -> str:
    return "".join(_TO_ESPEAK.get(c, c) for c in phones)


class Phonemizer:
    """style "misaki" for Kokoro (its lexicon-us-en.txt), "espeak" for Piper (lexicon-en-us.txt, "word || phones")."""

    def __init__(self, lexicon_paths: list[str], extra: str | None = None, style: str = "misaki", lisp: bool = False) -> None:
        self.style = style
        self.lisp = lisp  # False: a lisp spelling left in a reply ("hewwo") is said as the real word ("hello")
        self.lex: dict[str, str] = {k: (to_espeak(v) if style == "espeak" else v) for k, v in BUILTIN.items()}
        for path in lexicon_paths + ([extra] if extra else []):
            try:
                with open(path, encoding="utf-8") as f:
                    for line in f:
                        if line.startswith("#"):
                            continue
                        line = line.rstrip("\n")
                        if " || " in line:
                            word, _, phones = line.partition(" || ")
                        else:
                            word, _, phones = line.partition(" ")
                        if word and phones and " " not in word.strip():
                            self.lex[word.lower()] = phones.replace(" ", "")
            except FileNotFoundError:
                if path != extra:
                    raise
        self.cache: dict[str, tuple[str, str]] = {}

    def known(self, word: str) -> bool:
        return word.lower() in self.lex

    def word(self, word: str) -> tuple[str, str]:
        """(phonemes, how): how is lexicon, ending, lisp, compound or letters."""
        w = word.lower()
        if w in self.cache:
            return self.cache[w]
        found = self._word(w)
        self.cache[w] = found
        return found

    def _word(self, w: str) -> tuple[str, str]:
        if w in self.lex:
            return self.lex[w], "lexicon"
        if w.isupper() or (len(w) <= 4 and not re.search(r"[aeiouy]", w)):
            letters = [self.lex.get(c) for c in w]
            if all(letters):
                return "".join(letters), "letters"
        # contractions and endings on a known word
        if w.endswith("ies") and len(w) > 4 and (w[:-3] + "y") in self.lex:
            return self._plural(self.lex[w[:-3] + "y"]), "ending"
        for end, fn in (("'s", self._plural), ("s", self._plural), ("'ll", lambda p: p + "l"), ("'re", lambda p: p + "ɹ"),
                        ("'ve", lambda p: p + "v"), ("'d", lambda p: p + "d"), ("n't", lambda p: p + "ənt"),
                        ("ing", lambda p: p + "ɪŋ"), ("ed", self._past), ("ly", lambda p: p + "li"), ("er", lambda p: p + "ɚ")):
            if w.endswith(end) and len(w) > len(end) + 1:
                base = w[: -len(end)]
                for b in (base, base + "e", base[:-1] if len(base) > 2 and base[-1] == base[-2] else None):
                    if b and b in self.lex:
                        return fn(self.lex[b]), "ending"
                if end in ("'s", "s", "'ll", "'re", "'ve", "'d") and "w" in base:
                    ph, how = self.word(base)
                    if how == "lisp":
                        return fn(ph), "lisp"
        # Awexa's old w-for-r/l spelling: find the real word; say it plainly, or with the lisp when lisp is on
        real = LISP_WORDS.get(w)
        if real and real in self.lex:
            hit = self.lex[real]
            if not self.lisp:
                return hit, "lisp"
            return re.sub(r"[ɹl]", "w", hit).replace("ɚ", "əw").replace("ɝ", "ɜw"), "lisp"
        if "w" in w and w.count("w") <= 5:
            spots = [i for i, c in enumerate(w) if c == "w"]
            for combo in product("wrl", repeat=len(spots)):
                if all(c == "w" for c in combo):
                    continue
                cand = list(w)
                for i, c in zip(spots, combo):
                    cand[i] = c
                cand = "".join(cand)
                hit = self.lex.get(cand) or (self._word_no_lisp(cand))
                if hit:
                    if not self.lisp:
                        return hit, "lisp"
                    return re.sub(r"[ɹl]", "w", hit).replace("ɚ", "əw").replace("ɝ", "ɜw"), "lisp"
        # two known words run together
        for k in range(len(w) - 2, 2, -1):
            a, b = w[:k], w[k:]
            if a in self.lex and b in self.lex and len(b) >= 3:
                return self.lex[a] + self.lex[b], "compound"
        guess = _letters(w)
        return (to_espeak(guess) if self.style == "espeak" else guess), "letters"

    def _word_no_lisp(self, w: str) -> str | None:
        for end, fn in (("s", self._plural), ("ing", lambda p: p + "ɪŋ"), ("ed", self._past), ("d", self._past), ("y", lambda p: p + "i")):
            if w.endswith(end) and len(w) > len(end) + 2:
                b = w[: -len(end)]
                for c in (b, b + "e"):
                    if c in self.lex:
                        return fn(self.lex[c])
        return None

    @staticmethod
    def _plural(p: str) -> str:
        last = p.rstrip("ˈˌ")[-1:]
        return p + ("ɪz" if last in _SIBILANT else "s" if last in _VOICELESS else "z")

    @staticmethod
    def _past(p: str) -> str:
        last = p.rstrip("ˈˌ")[-1:]
        return p + ("ɪd" if last in "td" else "t" if last in _VOICELESS else "d")

    def phonemes(self, sentence: str) -> tuple[str, list[str]]:
        """A sentence as Kokoro phonemes (words parted by spaces, punctuation kept), and the words that needed guessing."""
        out: list[str] = []
        guessed: list[str] = []
        for tok in _TOKEN.findall(sentence):
            if tok in _PUNCT:
                if out and out[-1] == " ":
                    out.pop()
                out.append(tok)
                out.append(" ")
                continue
            ph, how = self.word(tok)
            if how not in ("lexicon", "ending"):
                guessed.append(f"{tok}~{how}")
            if ph:
                out.append(ph)
                out.append(" ")
        while out and out[-1] == " ":
            out.pop()
        return "".join(out), guessed


def prepare(text: str) -> str:
    return normalize(speakable(text))
