"""Pixel art for the pigeon-claw README: a pigeon at a console steering three
agent robots, sessions surviving a restart, and a logo. Everything is drawn
here, cell by cell.

    python3 assets/draw.py assets   # writes flow.gif, sessions.gif and pigeon.png
"""
import sys
from PIL import Image

OUT = sys.argv[1] if len(sys.argv) > 1 else "."

PAL = {
    "K": (34, 36, 52),      # outline
    "L": (196, 202, 216),   # light gray (head)
    "G": (150, 158, 176),   # body gray
    "D": (104, 110, 130),   # dark gray (wing, tail)
    "N": (62, 178, 128),    # neck green
    "P": (150, 96, 206),    # neck purple
    "W": (250, 250, 250),
    "E": (255, 132, 40),    # eye
    "B": (70, 72, 86),      # beak
    "F": (232, 110, 92),    # feet
    "H": (255, 214, 102),   # headset / highlights
}

PIGEON = [
"..............HHHHH.....",
".............HKKKKKH....",
"............HKLLLLLLK...",
"............HKLLLLLLLK..",
"...........HHKLLWEKLLK..",
"...........HHKLLWKKLLKBB",
"............HKLLLLLLLKBB",
".............KLLLLLLK...",
".............KNNNNNNK...",
"............KPNNNNNNK...",
"...........KPPPNNNGGK...",
"......KKKK.KPPPNNGGGGK..",
".....KDDDDKGGPPGGGGGGK..",
"....KDDLLDDGGGGGGGGGGK..",
"...KDDLLLDDDGGGGGGGGGK..",
"..KDDDDDDDDDDGGGGGGGGK..",
".KDDDLLDDDDDDGGGGGGGK...",
"KDDDDDDDDDDDGGGGGGGK....",
"KKKKKDDDDDDGGGGGGKK.....",
".....KKKKKKKKKKKK.......",
"...........F...F........",
"..........FFF.FFF.......",
]


def robot(body, face, accent, eyes):
    pal = {"K": PAL["K"], "C": body, "S": face, "A": accent, "E": eyes, "M": eyes, "W": PAL["W"]}
    return pal


ROBOT = [
    ".......AA.......",
    ".......KK.......",
    "...KKKKKKKKKK...",
    "..KCCCCCCCCCCK..",
    "..KCSSSSSSSSCK..",
    "..KCSEESSEESCK..",
    "..KCSEESSEESCK..",
    "..KCSSSMMSSSCK..",
    "..KCSSSSSSSSCK..",
    "..KCCCCCCCCCCK..",
    "...KKKKKKKKKK...",
    "....KCCCCCCK....",
    ".KKKCCCCCCCCKKK.",
    "KCCKCCAAAACCKCCK",
    "KCCKCCAAAACCKCCK",
    ".KKKCCCCCCCCKKK.",
    "....KCCKKCCK....",
    "....KKK..KKK....",
]

AGENTS = [
    ("CLAUDE CODE", robot((217, 119, 87), (250, 236, 220), (255, 214, 102), (60, 40, 34))),
    ("CODEX", robot((58, 64, 72), (226, 236, 240), (120, 220, 160), (30, 34, 40))),
    ("ANTIGRAVITY", robot((66, 120, 230), (226, 238, 255), (255, 214, 102), (24, 40, 90))),
]

FONT = {
    "A": ["010", "101", "111", "101", "101"], "B": ["110", "101", "110", "101", "110"],
    "C": ["011", "100", "100", "100", "011"], "D": ["110", "101", "101", "101", "110"],
    "E": ["111", "100", "110", "100", "111"], "F": ["111", "100", "110", "100", "100"],
    "G": ["011", "100", "101", "101", "011"], "H": ["101", "101", "111", "101", "101"],
    "I": ["111", "010", "010", "010", "111"], "J": ["001", "001", "001", "101", "010"],
    "K": ["101", "101", "110", "101", "101"], "L": ["100", "100", "100", "100", "111"],
    "M": ["101", "111", "111", "101", "101"], "N": ["110", "101", "101", "101", "101"],
    "O": ["010", "101", "101", "101", "010"], "P": ["110", "101", "110", "100", "100"],
    "Q": ["010", "101", "101", "110", "011"], "R": ["110", "101", "110", "101", "101"],
    "S": ["011", "100", "010", "001", "110"], "T": ["111", "010", "010", "010", "010"],
    "U": ["101", "101", "101", "101", "111"], "V": ["101", "101", "101", "101", "010"],
    "W": ["101", "101", "111", "111", "101"], "X": ["101", "101", "010", "101", "101"],
    "Y": ["101", "101", "010", "010", "010"], "Z": ["111", "001", "010", "100", "111"],
    "-": ["000", "000", "111", "000", "000"], " ": ["000", "000", "000", "000", "000"],
    "!": ["010", "010", "010", "000", "010"], ".": ["000", "000", "000", "000", "010"],
    "0": ["111", "101", "101", "101", "111"], "1": ["010", "110", "010", "010", "111"],
    "2": ["110", "001", "010", "100", "111"], "3": ["110", "001", "010", "001", "110"],
    "4": ["101", "101", "111", "001", "001"], "5": ["111", "100", "110", "001", "110"],
}

BG = (24, 26, 40)
PANEL = (46, 49, 66)
TEXT = (220, 224, 236)
DIM = (120, 126, 150)
CABLE = (78, 84, 110)
LIVE = (255, 214, 102)


def put(img, x, y, c):
    if 0 <= x < img.width and 0 <= y < img.height:
        img.putpixel((x, y), c)


def sprite(img, rows, pal, x0, y0, flip=False):
    for y, row in enumerate(rows):
        if flip:
            row = row[::-1]
        for x, ch in enumerate(row):
            if ch != ".":
                put(img, x0 + x, y0 + y, pal[ch])


def text(img, s, x0, y0, color):
    x = x0
    for ch in s:
        g = FONT[ch]
        for y, row in enumerate(g):
            for dx, bit in enumerate(row):
                if bit == "1":
                    put(img, x + dx, y0 + y, color)
        x += 4
    return x


def text_width(s):
    return len(s) * 4 - 1


def rect(img, x0, y0, x1, y1, c):
    for y in range(y0, y1 + 1):
        for x in range(x0, x1 + 1):
            put(img, x, y, c)


def round_rect(img, x0, y0, x1, y1, c):
    rect(img, x0 + 1, y0, x1 - 1, y1, c)
    rect(img, x0, y0 + 1, x1, y1 - 1, c)


def path(points):
    """Pixels along straight horizontal/vertical runs between points."""
    out = []
    for (ax, ay), (bx, by) in zip(points, points[1:]):
        steps = max(abs(bx - ax), abs(by - ay))
        for i in range(steps):
            out.append((ax + (bx - ax) * i // steps, ay + (by - ay) * i // steps))
    out.append(points[-1])
    return out


W, H = 240, 104
CHAT = (6, 22, 70, 86)          # the chat window
PIGEON_AT = (88, 34)            # pigeon sprite
CONSOLE = (88, 58, 122, 74)     # desk/console under the pigeon
ROBOT_X = 160
ROBOT_Y = [8, 42, 76]

TO_PIGEON = path([(70, 62), (88, 62)])
TO_ROBOT = [path([(122, 66), (140, 66), (140, y + 9), (ROBOT_X, y + 9)]) for y in ROBOT_Y]
BACK = [list(reversed(p)) for p in TO_ROBOT]


def chat_window(img, step):
    x0, y0, x1, y1 = CHAT
    text(img, "DISCORD", x0 + 1, y0 - 8, TEXT)
    round_rect(img, x0, y0, x1, y1, PANEL)
    rect(img, x0 + 1, y0 + 1, x1 - 1, y0 + 5, (36, 38, 54))
    for i, c in enumerate([(237, 106, 94), (245, 196, 82), (98, 200, 120)]):
        put(img, x0 + 3 + i * 3, y0 + 3, c)
    # messages: you (right, blue) and the bot (left, gray), revealed as the story goes
    bubbles = [
        ("you", 14, 34), ("bot", 26, 40), ("you", 38, 28), ("bot", 50, 44),
    ]
    shown = min(len(bubbles), 1 + step)
    for kind, dy, w in bubbles[:shown]:
        y = y0 + dy
        if kind == "you":
            round_rect(img, x1 - 3 - w, y, x1 - 3, y + 7, (88, 101, 242))
            rect(img, x1 - w, y + 3, x1 - 7, y + 3, (200, 208, 255))
        else:
            round_rect(img, x0 + 3, y, x0 + 3 + w, y + 7, (70, 74, 96))
            rect(img, x0 + 6, y + 3, x0 + w - 2, y + 3, (190, 196, 214))
    text(img, "YOU", x0 + 1, y1 + 4, DIM)


def console(img, lean):
    x0, y0, x1, y1 = CONSOLE
    rect(img, x0, y0, x1, y1, (60, 64, 86))
    rect(img, x0, y0, x1, y0, (96, 102, 130))
    # the stick, leaning toward the robot being steered
    base = x0 + 28
    sx = base + lean
    rect(img, base - 2, y0 - 1, base + 2, y0 - 1, (40, 42, 58))
    put(img, base, y0 - 2, (180, 186, 206))
    put(img, base + (lean > 0) - (lean < 0), y0 - 3, (180, 186, 206))
    put(img, sx, y0 - 4, (180, 186, 206))
    rect(img, sx - 1, y0 - 6, sx + 1, y0 - 5, (237, 106, 94))
    # buttons and lights
    put(img, x0 + 5, y0 + 4, (98, 200, 120))
    put(img, x0 + 8, y0 + 4, (245, 196, 82))
    put(img, x0 + 11, y0 + 4, (237, 106, 94))
    rect(img, x0 + 4, y0 + 8, x0 + 16, y0 + 12, (30, 32, 46))
    text(img, "MAC", x0 + 5, y0 + 8, (98, 200, 120))
    label = "PIGEON-CLAW"
    text(img, label, (x0 + x1) // 2 - text_width(label) // 2, y1 + 4, TEXT)


def robots(img, active, working):
    for idx, (name, pal) in enumerate(AGENTS):
        y = ROBOT_Y[idx]
        rows = ROBOT
        p = dict(pal)
        if idx != active:
            # idle: screen off, eyes closed
            p = {k: tuple(int(c * 0.55 + 20) for c in v) for k, v in pal.items()}
            rows = [r.replace("E", "S") if i == 5 else r for i, r in enumerate(ROBOT)]
            rows = [r.replace("M", "S") for r in rows]
        elif working:
            # typing on its screen
            rows = list(ROBOT)
            blink = working % 4 == 0
            if blink:
                rows[5] = rows[5].replace("E", "S")
            p["M"] = LIVE
        sprite(img, rows, p, ROBOT_X, y)
        if idx == active and working:
            # a speech bubble with dots, filling up while it works
            round_rect(img, ROBOT_X + 13, y - 6, ROBOT_X + 25, y + 1, (236, 238, 246))
            put(img, ROBOT_X + 14, y + 2, (236, 238, 246))
            for d in range(1 + working // 4 % 3):
                rect(img, ROBOT_X + 16 + d * 3, y - 3, ROBOT_X + 16 + d * 3, y - 2, (60, 64, 86))
        color = TEXT if idx == active else DIM
        text(img, name, ROBOT_X + 20, y + 7, color)
        if idx != active:
            text(img, "Z", ROBOT_X + 14, y - 2, DIM)


def cables(img, active):
    for p in [TO_PIGEON] + TO_ROBOT:
        for i, (x, y) in enumerate(p):
            if i % 2 == 0:
                put(img, x, y, CABLE)
    for i, (x, y) in enumerate(TO_ROBOT[active]):
        put(img, x, y, (120, 128, 170))


def packet(img, p, t, color):
    x, y = p[min(int(t * (len(p) - 1)), len(p) - 1)]
    rect(img, x - 1, y - 1, x + 1, y + 1, color)
    put(img, x, y, (255, 255, 255))


def frame(cycle, t):
    """cycle: which robot; t: 0..1 through one request."""
    img = Image.new("RGB", (W, H), BG)
    # a few stars in the background
    for x, y in [(30, 4), (84, 10), (130, 6), (118, 94), (60, 98), (226, 98), (150, 30)]:
        put(img, x, y, (52, 56, 80))
    step = cycle * 2
    lean = 0
    working = 0
    cables(img, cycle)
    phase = t * 4
    if phase < 1:                                   # your message reaches the pigeon
        packet(img, TO_PIGEON, phase, (120, 140, 255))
    elif phase < 2:                                 # the pigeon steers the robot
        lean = [-2, 0, 2][cycle]
        packet(img, TO_ROBOT[cycle], phase - 1, LIVE)
    elif phase < 3:                                 # the robot works
        lean = [-2, 0, 2][cycle]
        working = int((phase - 2) * 12) + 1
    else:                                           # the answer goes back
        packet(img, BACK[cycle], phase - 3, (120, 220, 160))
        step += 1
    chat_window(img, step)
    console(img, lean)
    bob = 1 if int(t * 16) % 2 and phase < 2 else 0
    sprite(img, PIGEON, PAL, PIGEON_AT[0], CONSOLE[1] - len(PIGEON) + 1 + bob)
    robots(img, cycle, working)
    return img


# --- sessions.gif: what a restart keeps, and how it comes back ---
#
# On disk, left: the agent's own session files (Claude Code keeps them, the
# bot only knows their IDs). Right: the bot's notes - the channel note (which
# agent, which session) and, only across a restart, the request it stopped.

CARD = [
    "KKKKKKKK",
    "KCCCCCCK",
    "KWWWWWWK",
    "KWDDDDWK",
    "KWWWWWWK",
    "KKKKKKKK",
]
NOTE = [
    "KKKKKKKKK",
    "KWWWWWWWK",
    "KWCCWDDWK",
    "KWCCWWWWK",
    "KWWWWWWWK",
    "KWDDDDDWK",
    "KWWWWWWWK",
    "KKKKKKKKK",
]
ENVELOPE = [
    "KKKKKKKKK",
    "KWKWWWKWK",
    "KWWKWKWWK",
    "KWWWKWWWK",
    "KWWWWWWWK",
    "KKKKKKKKK",
]
SESSION_COLORS = [(217, 119, 87), (120, 220, 160), (88, 140, 240)]
PAPER = (236, 238, 246)
REQUEST = (120, 140, 255)
RESUME = (255, 170, 90)

S_PIGEON_AT = (14, 41)
S_CONSOLE = (14, 62, 48, 78)
S_ROBOT = (100, 44)
DISK = (156, 23, 232, 70)
DIVIDER = 196
SLOT_Y = [29, 42, 55]
SLOT_X = 168
NOTE_AT = (210, 29)
ENVELOPE_AT = (210, 52)
TO_AGENT = path([(48, 68), (78, 68), (78, 55), (100, 55)])
TO_SESSION = [path([(116, 55), (146, 55), (146, y + 3), (SLOT_X, y + 3)]) for y in SLOT_Y]
TO_NOTES = path([(48, 74), (62, 74), (62, 92), (214, 92), (214, 71)])


def card(img, x0, y0, color, glow=False):
    pal = {"K": PAL["K"], "C": color, "W": PAPER, "D": (150, 156, 178)}
    if glow:
        rect(img, x0 - 1, y0 - 1, x0 + 8, y0 + 6, LIVE)
    sprite(img, CARD, pal, x0, y0)


def disk(img, using, note_color, envelope, note_glow):
    x0, y0, x1, y1 = DISK
    rect(img, x0, y0, x1, y1, PAL["K"])
    rect(img, x0 + 1, y0 + 1, x1 - 1, y1 - 1, (70, 76, 100))
    rect(img, x0 + 3, y0 + 3, DIVIDER - 2, y1 - 3, (54, 58, 80))
    rect(img, DIVIDER + 2, y0 + 3, x1 - 3, y1 - 3, (54, 58, 80))
    for i, y in enumerate(SLOT_Y):
        card(img, SLOT_X, y, SESSION_COLORS[i], glow=(i == using))
    nx, ny = NOTE_AT
    if note_glow:
        rect(img, nx - 1, ny - 1, nx + 9, ny + 8, LIVE)
    sprite(img, NOTE, {"K": PAL["K"], "W": PAPER, "C": note_color, "D": (150, 156, 178)}, nx, ny)
    if envelope:
        ex, ey = ENVELOPE_AT
        sprite(img, ENVELOPE, {"K": PAL["K"], "W": RESUME}, ex, ey)
    for label, cx in [("SESSIONS", (x0 + DIVIDER) // 2), ("NOTES", (DIVIDER + x1) // 2)]:
        text(img, label, cx - text_width(label) // 2, y0 - 8, TEXT)


def agent_robot(img, color, working, asleep):
    name, pal = AGENTS[0]
    p = dict(pal)
    p["A"] = color                                       # the session it runs
    rows = list(ROBOT)
    if asleep:
        p = {k: tuple(int(c * 0.55 + 20) for c in v) for k, v in p.items()}
        rows = [r.replace("E", "S").replace("M", "S") for r in rows]
    elif working:
        if working % 4 == 0:
            rows[5] = rows[5].replace("E", "S")
        p["M"] = LIVE
    x, y = S_ROBOT
    sprite(img, rows, p, x, y)
    if working and not asleep:
        round_rect(img, x + 13, y - 6, x + 25, y + 1, PAPER)
        put(img, x + 14, y + 2, PAPER)
        for d in range(1 + working // 4 % 3):
            rect(img, x + 16 + d * 3, y - 3, x + 16 + d * 3, y - 2, (60, 64, 86))
    if asleep:
        text(img, "Z", x + 14, y - 2, DIM)
    text(img, name, x + 8 - text_width(name) // 2, y + 22, TEXT if not asleep else DIM)


def dim(img, x0, y0, x1, y1):
    for y in range(max(y0, 0), min(y1 + 1, img.height)):
        for x in range(max(x0, 0), min(x1 + 1, img.width)):
            r, g, b = img.getpixel((x, y))
            img.putpixel((x, y), (int(r * 0.3 + BG[0] * 0.7), int(g * 0.3 + BG[1] * 0.7), int(b * 0.3 + BG[2] * 0.7)))


STEPS = [
    "1 WORKING IN A SESSION",
    "2 STOP - NOTE THE REQUEST",
    "3 START - READ THE NOTES",
    "4 RESUME THE SAME SESSION",
    "5 !MODEL - SWITCH SESSION",
    "5 !MODEL - SWITCH SESSION",
]


def sessions_frame(t):
    """t: 0..1 through the story, six steps."""
    img = Image.new("RGB", (W, H), BG)
    for x, y in [(30, 4), (84, 12), (130, 30), (118, 100), (236, 98), (6, 96)]:
        put(img, x, y, (52, 56, 80))
    phase = t * len(STEPS)
    stepn = int(phase)
    u = phase - stepn
    using = 0
    note_color = SESSION_COLORS[0]
    lean, working, asleep, envelope, note_glow, off = 0, 0, False, False, False, False

    for p in [TO_AGENT, TO_NOTES] + TO_SESSION:
        for i, (x, y) in enumerate(p):
            if i % 2 == 0:
                put(img, x, y, CABLE)
    if stepn == 0:                                   # your message; the agent works in its session
        if u < 0.4:
            packet(img, TO_AGENT, u / 0.4, REQUEST)
        else:
            working = int(u * 12) + 1
            packet(img, TO_SESSION[0], (u - 0.4) / 0.6 * 2 % 1, SESSION_COLORS[0])
    elif stepn == 1:                                 # shutdown: stop the run, note the request
        asleep = u > 0.25
        if u < 0.25:
            working = int(u * 12) + 1
        elif u < 0.6:
            packet(img, TO_NOTES, (u - 0.25) / 0.35, RESUME)
        envelope = u >= 0.6
        off = u >= 0.6
    elif stepn == 2:                                 # start: read the request and the channel note
        asleep = True
        envelope = u < 0.5
        note_glow = u >= 0.5
        if u < 0.5:
            packet(img, list(reversed(TO_NOTES)), u / 0.5, RESUME)
        else:
            packet(img, list(reversed(TO_NOTES)), (u - 0.5) / 0.5, SESSION_COLORS[0])
    elif stepn == 3:                                 # the same session ID, with a resume note
        if u < 0.4:
            asleep = True
            packet(img, TO_AGENT, u / 0.4, RESUME)
        elif u < 0.7:
            packet(img, list(reversed(TO_SESSION[0])), (u - 0.4) / 0.3, SESSION_COLORS[0])
        else:
            working = int(u * 12) + 1
    else:                                            # !model: the note points to another session
        lean = 2
        if stepn == 4:
            if u < 0.5:
                packet(img, TO_NOTES, u / 0.5, SESSION_COLORS[2])
            else:
                note_color = SESSION_COLORS[2]
                note_glow = True
                packet(img, list(reversed(TO_SESSION[2])), (u - 0.5) / 0.5, SESSION_COLORS[2])
            using = 2 if u > 0.9 else 0
        else:
            using = 2
            note_color = SESSION_COLORS[2]
            working = int(u * 12) + 1

    disk(img, using, note_color, envelope, note_glow)
    agent_robot(img, SESSION_COLORS[using], working, asleep)
    x0, y0, x1, y1 = S_CONSOLE
    rect(img, x0, y0, x1, y1, (60, 64, 86))
    rect(img, x0, y0, x1, y0, (96, 102, 130))
    base = x0 + 28
    sx = base + lean
    rect(img, base - 2, y0 - 1, base + 2, y0 - 1, (40, 42, 58))
    put(img, base, y0 - 2, (180, 186, 206))
    put(img, base + (lean > 0), y0 - 3, (180, 186, 206))
    put(img, sx, y0 - 4, (180, 186, 206))
    rect(img, sx - 1, y0 - 6, sx + 1, y0 - 5, (237, 106, 94))
    put(img, x0 + 5, y0 + 4, (98, 200, 120))
    put(img, x0 + 8, y0 + 4, (245, 196, 82))
    put(img, x0 + 11, y0 + 4, (237, 106, 94))
    label = "PIGEON-CLAW"
    text(img, label, (x0 + x1) // 2 - text_width(label) // 2, y1 + 4, TEXT)
    sprite(img, PIGEON, PAL, S_PIGEON_AT[0], S_PIGEON_AT[1])

    if off:
        # everything stops but what is on disk
        dim(img, 0, 12, DISK[0] - 2, H - 1)
        dim(img, DISK[0] - 1, DISK[3] + 1, W - 1, H - 1)
        if int(u * 8) % 2 == 0:
            cx, cy = 70, 36
            for x, y in [(-3, -1), (-3, 0), (-3, 1), (3, -1), (3, 0), (3, 1), (-2, 2), (2, 2), (-1, 3), (0, 3), (1, 3), (-2, -2), (2, -2)]:
                put(img, cx + x, cy + y, LIVE)
            rect(img, cx, cy - 4, cx, cy, LIVE)

    caption = STEPS[stepn]
    text(img, caption, W // 2 - text_width(caption) // 2, 2, LIVE if stepn in (1, 2) else TEXT)
    return img


def scale(img, n):
    return img.resize((img.width * n, img.height * n), Image.NEAREST)


if __name__ == "__main__":
    frames = []
    per = 24
    for cycle in range(3):
        for i in range(per):
            frames.append(scale(frame(cycle, i / per), 4))
    frames[0].save(f"{OUT}/flow.gif", save_all=True, append_images=frames[1:], duration=90, loop=0, optimize=True)

    story = [scale(sessions_frame(i / 96), 4) for i in range(96)]
    story[0].save(f"{OUT}/sessions.gif", save_all=True, append_images=story[1:], duration=110, loop=0, optimize=True)

    logo = Image.new("RGBA", (28, 27), (0, 0, 0, 0))
    sprite(logo, PIGEON, PAL, 2, 3)
    scale(logo, 10).save(f"{OUT}/pigeon.png")
