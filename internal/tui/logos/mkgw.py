#!/usr/bin/env python3
"""Make the gw-* copies of the model family marks: the mark, a little
smaller, with the gateway's dot in the lower right corner.

    python3 mkgw.py [folder]   (needs Pillow; folder defaults to this one)

Run it again after a family mark changes, or after adding a family to
logo_family.go (add its file name below too).
"""
import os
import sys

from PIL import Image, ImageDraw

FAMILIES = [
    "qwen", "gemini", "claude", "deepseek", "meta", "gemma", "mistral", "microsoft",
    "zhipu", "nvidia", "minimax", "cohere", "stepfun",
    "kimi-light", "kimi-dark", "openai-light", "openai-dark", "grok-light", "grok-dark",
    "ibm-light", "ibm-dark", "liquid-light", "liquid-dark", "nousresearch-light", "nousresearch-dark",
]


def fit(im, size):
    bb = im.getbbox()
    if bb:
        im = im.crop(bb)
    w, h = im.size
    s = max(w, h)
    sq = Image.new("RGBA", (s, s), (0, 0, 0, 0))
    sq.paste(im, ((s - w) // 2, (s - h) // 2))
    return sq.resize((size, size), Image.LANCZOS)


def gw(im):
    big = Image.new("RGBA", (256, 256), (0, 0, 0, 0))
    big.paste(fit(im, 200), (4, 4))
    d = ImageDraw.Draw(big)
    # A dark ring keeps the dot apart from the mark on any background.
    d.ellipse((150, 150, 254, 254), fill=(0x1B, 0x1F, 0x2A, 255))
    d.ellipse((162, 162, 242, 242), fill=(0x8F, 0xA2, 0xFF, 255))
    small = big.resize((64, 64), Image.LANCZOS)
    # 64 colours are plenty at two terminal cells, and every logo is
    # sent to the terminal at start-up.
    return small.quantize(64, method=Image.Quantize.FASTOCTREE)


def main():
    folder = sys.argv[1] if len(sys.argv) > 1 else os.path.dirname(os.path.abspath(__file__))
    for n in FAMILIES:
        im = Image.open(os.path.join(folder, n + ".png")).convert("RGBA")
        gw(im).save(os.path.join(folder, "gw-" + n + ".png"), optimize=True)


if __name__ == "__main__":
    main()
