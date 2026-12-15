"""Pixel art for the pigeon-claw README: a pigeon at a console steering three
agent robots, and a logo. Everything is drawn here, cell by cell.

    python3 assets/draw.py assets   # writes flow.gif and pigeon.png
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


def scale(img, n):
    return img.resize((img.width * n, img.height * n), Image.NEAREST)


if __name__ == "__main__":
    frames = []
    per = 24
    for cycle in range(3):
        for i in range(per):
            frames.append(scale(frame(cycle, i / per), 4))
    frames[0].save(f"{OUT}/flow.gif", save_all=True, append_images=frames[1:], duration=90, loop=0, optimize=True)

    logo = Image.new("RGBA", (28, 27), (0, 0, 0, 0))
    sprite(logo, PIGEON, PAL, 2, 3)
    scale(logo, 10).save(f"{OUT}/pigeon.png")
