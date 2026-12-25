"""OCR accuracy on synthetic receipts rendered here: `python bench/ocr_bench.py <font.ttf>...`.

Rendered text is far easier than photographed thermal paper; treat the numbers as an
upper bound. `clean` is the render; `degraded` adds tilt, blur, noise, low contrast
and JPEG compression. Nothing is written to disk. Prints one JSON object.
"""

import io
import json
import random
import resource
import sys
import time

import numpy as np
from PIL import Image, ImageDraw, ImageFilter, ImageFont

ITEMS = {
    "uk": ["МОЛОКО 2,5%", "ХЛІБ БІЛИЙ", "СИР КИСЛОМОЛОЧНИЙ", "ЯЙЦЯ КУРЯЧІ С1", "МАСЛО ВЕРШКОВЕ",
           "КАВА МЕЛЕНА", "ГРЕЧКА ЯДРИЦЯ", "ЦУКОР", "ОЛІЯ СОНЯШНИКОВА", "БАНАНИ ваг.",
           "Яблука Ґала", "Сік апельсиновий", "Ковбаса лікарська", "Печиво вівсяне"],
    "en": ["WHOLE MILK 2L", "WHITE BREAD", "FREE RANGE EGGS", "CHEDDAR CHEESE", "BUTTER",
           "GROUND COFFEE", "BASMATI RICE", "OLIVE OIL", "BANANAS kg", "Orange juice",
           "Chicken breast", "Oat biscuits", "Dish soap", "Tomatoes"],
}
HEADER = {"uk": ["ТОВ «КРАМНИЦЯ-ПРИКЛАД»", "Фіскальний чек"], "en": ["EXAMPLE MARKET", "Receipt"]}
TOTAL = {"uk": "СУМА ДО СПЛАТИ", "en": "TOTAL"}


def receipt(language: str, seed: int, font_path: str) -> tuple[Image.Image, list[str]]:
    rng = random.Random(seed)
    font = ImageFont.truetype(font_path, 30)
    rows: list[tuple[str, str]] = [(h, "") for h in HEADER[language]]
    total = 0.0
    for name in rng.sample(ITEMS[language], 8):
        price = rng.randrange(1500, 30000) / 100
        total += price
        rows.append((name, f"{price:.2f}"))
    rows.append((TOTAL[language], f"{total:.2f}"))
    rows.append((f"{rng.randrange(1, 29):02d}.{rng.randrange(1, 13):02d}.2026 "
                 f"{rng.randrange(8, 22):02d}:{rng.randrange(60):02d}", ""))
    image = Image.new("RGB", (720, 60 + 52 * len(rows)), (250, 250, 247))
    draw = ImageDraw.Draw(image)
    for i, (left, right) in enumerate(rows):
        draw.text((30, 30 + 52 * i), left, font=font, fill=(25, 25, 25))
        if right:
            draw.text((690 - draw.textlength(right, font=font), 30 + 52 * i), right, font=font,
                      fill=(25, 25, 25))
    return image, [f"{left} {right}".strip() for left, right in rows]


def degrade(image: Image.Image, seed: int) -> Image.Image:
    rng = np.random.default_rng(seed)
    image = image.rotate(float(rng.uniform(-3, 3)), expand=True, fillcolor=(120, 110, 100),
                         resample=Image.Resampling.BICUBIC)
    image = image.filter(ImageFilter.GaussianBlur(0.9))
    pixels = np.asarray(image, np.float32) * 0.6 + 60
    pixels += rng.normal(0, 9, pixels.shape)
    return Image.fromarray(pixels.clip(0, 255).astype(np.uint8))


def encode(image: Image.Image, quality: int) -> bytes:
    buffer = io.BytesIO()
    image.save(buffer, "JPEG", quality=quality)
    return buffer.getvalue()


def distance(a: str, b: str) -> int:
    row = list(range(len(b) + 1))
    for i, x in enumerate(a, 1):
        previous, row[0] = row[0], i
        for j, y in enumerate(b, 1):
            previous, row[j] = row[j], min(row[j] + 1, row[j - 1] + 1, previous + (x != y))
    return row[-1]


def score(expected: list[str], found: list[str]) -> tuple[int, int, int]:
    """(character errors, characters, exact lines) matching each expected line once."""
    norm = lambda s: " ".join(s.split())  # noqa: E731
    remaining = [norm(f) for f in found]
    errors = chars = exact = 0
    for line in map(norm, expected):
        best = min(remaining, key=lambda f: distance(line, f), default=None)
        cost = len(line) if best is None else min(len(line), distance(line, best))
        if best is not None and cost < len(line):
            remaining.remove(best)
        errors, chars, exact = errors + cost, chars + len(line), exact + (cost == 0)
    errors += sum(map(len, remaining))  # invented text counts too
    return errors, chars, exact


def main(fonts: list[str]) -> dict:
    from hm_workers.ocr import OCR

    start = time.perf_counter()
    engine = OCR()
    out: dict = {"model": engine.model_id, "load_s": round(time.perf_counter() - start, 2)}
    took = []
    for language in ("uk", "en"):
        for condition in ("clean", "degraded"):
            errors = chars = exact = lines = 0
            for number in range(10):
                image, expected = receipt(language, number, fonts[number % len(fonts)])
                quality = 92
                if condition == "degraded":
                    image, quality = degrade(image, number), 55
                data = encode(image, quality)
                start = time.perf_counter()
                result = engine(data)
                took.append(time.perf_counter() - start)
                e, c, x = score(expected, [line["text"] for line in result["lines"]])
                errors, chars, exact = errors + e, chars + c, exact + x
                lines += len(expected)
            out[f"{language}_{condition}"] = {
                "receipts": 10, "lines": lines, "characters": chars,
                "char_accuracy": round(1 - errors / chars, 4),
                "line_exact": round(exact / lines, 4)}
    out["median_s_per_receipt"] = round(float(np.median(took)), 2)
    out["peak_rss_mb"] = round(resource.getrusage(resource.RUSAGE_SELF).ru_maxrss / 1024)
    return out


if __name__ == "__main__":
    print(json.dumps(main(sys.argv[1:]), ensure_ascii=False))
