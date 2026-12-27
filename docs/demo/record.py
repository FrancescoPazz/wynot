#!/usr/bin/env python3
"""Records the README animation: types into a real shell and films the result.
Next to it goes a picture of the end, such as output.png.

usage: record.py <project directory> <output.gif>     (wynot must be in PATH)
needs: pip install pyte cairocffi, ffmpeg, and the JetBrains Mono and DejaVu fonts
"""

import os, pty, select, struct, subprocess, sys, tempfile, termios, fcntl, time
import cairocffi as cairo
import pyte

COLS, ROWS = 80, 33
FPS = 15
CW, CH, SIZE = 11, 23, 18
PAD = 26
BG, FG = "16161e", "c8d0e0"
COLORS = {"red": "f7768e", "green": "9ece6a", "brown": "e0af68", "cyan": "7dcfff", "blue": "7aa2f7", "magenta": "bb9af7", "black": "414868", "white": "c8d0e0"}
FALLBACK = set("✓✗✖│→…")

project, target = sys.argv[1:3]


class Screen(pyte.Screen):
    """pyte ignores the "faint" attribute; borrow blink for it."""

    def select_graphic_rendition(self, *attrs, **kw):
        super().select_graphic_rendition(*[5 if a == 2 else a for a in attrs], **kw)


def film():
    """Returns [(time, bytes)] of a real session."""
    pid, fd = pty.fork()
    if pid == 0:
        os.chdir(project)
        os.environ.update(PS1="\\[\\e[34m\\]~/shop\\[\\e[0m\\] \\[\\e[32m\\]$\\[\\e[0m\\] ", TERM="xterm-256color", WYNOT_HOME=project + ".wynot")
        for k in ("PROMPT_COMMAND", "NO_COLOR", "FORCE_COLOR"):
            os.environ.pop(k, None)
        os.execvp("bash", ["bash", "--norc", "--noprofile", "-i"])
    fcntl.ioctl(fd, termios.TIOCSWINSZ, struct.pack("HHHH", ROWS, COLS, 0, 0))
    start, out = time.time(), []

    def drain(seconds, until=None):
        end = time.time() + seconds
        while time.time() < end:
            if select.select([fd], [], [], 0.02)[0]:
                b = os.read(fd, 65536)
                out.append((time.time() - start, b))
                if until and until in b"".join(x for _, x in out[-4:]):
                    return

    def type_(text):
        for ch in text:
            os.write(fd, ch.encode())
            drain(0.055)
        drain(0.35)
        os.write(fd, b"\r")

    drain(0.6)
    start, out[:] = time.time(), [(0, b) for _, b in out]
    drain(0.5)
    type_("wynot npm test")
    drain(60, until=b"in a copy of your project")
    drain(0.3)
    out.append((time.time() - start + 5.5, b""))
    os.write(fd, b"\x04")
    return out


def hexrgb(h):
    return tuple(int(h[i : i + 2], 16) / 255 for i in (0, 2, 4))


def draw(screen, cursor):
    w, h = COLS * CW + 2 * PAD, ROWS * CH + 2 * PAD
    s = cairo.ImageSurface(cairo.FORMAT_RGB24, w, h)
    c = cairo.Context(s)
    c.set_source_rgb(*hexrgb(BG))
    c.paint()
    opts = cairo.FontOptions()
    opts.set_antialias(cairo.ANTIALIAS_GRAY)
    c.set_font_options(opts)
    for y in range(ROWS):
        row = screen.buffer[y]
        for x in range(COLS):
            ch = row[x]
            if ch.data == " " and not ch.reverse:
                continue
            color = hexrgb(COLORS.get(ch.fg, FG if ch.fg == "default" else ch.fg))
            if ch.blink:  # faint
                bg = hexrgb(BG)
                color = tuple(a * 0.55 + b * 0.45 for a, b in zip(color, bg))
            c.set_source_rgb(*color)
            px, py = PAD + x * CW, PAD + y * CH
            if ch.data in "■□":  # drawn, so that they line up
                c.rectangle(px + 1.5, py + 7.5, 8, 8)
                c.fill() if ch.data == "■" else (c.set_line_width(1.2), c.stroke())
                continue
            font = "DejaVu Sans" if ch.data >= "\u2800" else "DejaVu Sans Mono" if ch.data in FALLBACK else "JetBrains Mono"
            c.select_font_face(font, cairo.FONT_SLANT_NORMAL, cairo.FONT_WEIGHT_BOLD if ch.bold else cairo.FONT_WEIGHT_NORMAL)
            c.set_font_size(SIZE)
            c.move_to(px, py + 17)
            c.show_text(ch.data)
    if cursor:
        c.set_source_rgba(*hexrgb(FG), 0.8)
        c.rectangle(PAD + screen.cursor.x * CW, PAD + screen.cursor.y * CH + 2, CW, CH - 4)
        c.fill()
    s.flush()
    return bytes(s.get_data())


def main():
    events = film()
    screen = Screen(COLS, ROWS)
    stream = pyte.ByteStream(screen)
    size = f"{COLS * CW + 2 * PAD}x{ROWS * CH + 2 * PAD}"
    with tempfile.TemporaryDirectory() as tmp:
        clip = os.path.join(tmp, "clip.mkv")
        p = subprocess.Popen(["ffmpeg", "-y", "-loglevel", "error", "-f", "rawvideo", "-pix_fmt", "bgr0", "-s", size, "-r", str(FPS), "-i", "-", "-c:v", "ffv1", clip], stdin=subprocess.PIPE)
        frame, i, count = None, 0, int(events[-1][0] * FPS)
        for n in range(count):
            changed = frame is None
            while i < len(events) and events[i][0] <= n / FPS:
                stream.feed(events[i][1])
                changed = True
                i += 1
            if changed:
                frame = draw(screen, not screen.cursor.hidden)
            p.stdin.write(frame)
        p.stdin.close()
        p.wait()
        palette = os.path.join(tmp, "palette.png")
        subprocess.run(["ffmpeg", "-y", "-loglevel", "error", "-i", clip, "-vf", "palettegen=max_colors=128:stats_mode=full", palette], check=True)
        subprocess.run(["ffmpeg", "-y", "-loglevel", "error", "-i", clip, "-i", palette, "-lavfi", "paletteuse=dither=none:diff_mode=rectangle", target], check=True)
        subprocess.run(["ffmpeg", "-y", "-loglevel", "error", "-sseof", "-1", "-i", clip, "-pix_fmt", "rgb24", "-update", "1", os.path.splitext(target)[0] + ".png"], check=True)
    print(f"{target}: {size}, {count / FPS:.1f}s, {os.path.getsize(target) // 1024} KB")


main()
