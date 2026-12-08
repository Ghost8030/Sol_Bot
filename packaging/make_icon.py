"""Creates packaging/icon.ico and icon.png (app, tray and EXE icon)."""
from pathlib import Path

from PIL import Image, ImageDraw


def draw(size: int) -> Image.Image:
    big = size * 4  # supersample for smooth edges
    s = big / 64
    grad = Image.new("RGBA", (big, big))
    a, b = (153, 69, 255), (20, 241, 149)  # violet -> green
    px = grad.load()
    for y in range(big):
        for x in range(big):
            t = (x + (big - y)) / (2 * big)
            px[x, y] = tuple(int(a[i] + (b[i] - a[i]) * t) for i in range(3)) + (255,)
    mask = Image.new("L", (big, big), 0)
    ImageDraw.Draw(mask).rounded_rectangle((2 * s, 2 * s, 62 * s, 62 * s), 14 * s, fill=255)
    img = Image.new("RGBA", (big, big), (0, 0, 0, 0))
    img.paste(grad, (0, 0), mask)
    d = ImageDraw.Draw(img)
    pts = [(12 * s, 46 * s), (25 * s, 31 * s), (35 * s, 39 * s), (51 * s, 18 * s)]
    d.line(pts, fill=(255, 255, 255, 255), width=int(6 * s), joint="curve")
    r = 4.5 * s
    d.ellipse((51 * s - r, 18 * s - r, 51 * s + r, 18 * s + r), fill=(255, 255, 255, 255))
    return img.resize((size, size), Image.LANCZOS)


if __name__ == "__main__":
    here = Path(__file__).parent
    img = draw(256)
    img.save(here / "icon.png")
    img.save(here / "icon.ico", sizes=[(16, 16), (20, 20), (24, 24), (32, 32), (48, 48), (64, 64), (128, 128), (256, 256)])
    print(here / "icon.ico")
