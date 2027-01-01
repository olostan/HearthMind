"""Similarity pairs from labelled crops, for `python -m hmeval calibrate`.

    uv run --project ../workers python pairs_from_images.py face|body|pet CROPS_DIR pairs.json

CROPS_DIR/<identity>/*.jpg, one folder per real person or pet. Needs the workers'
models (HM_MODEL_DIR). The output holds only scores and same/different flags: no
names, paths or vectors.
"""

import json
import sys
from itertools import combinations
from pathlib import Path


def pairs(vectors: list[tuple[str, list]], kind: str) -> list[dict]:
    """All unordered pairs of (identity, unit vector)."""
    return [{"kind": kind, "same": a == b,
             "score": round(float(sum(x * y for x, y in zip(va, vb, strict=True))), 4)}
            for (a, va), (b, vb) in combinations(vectors, 2)]


def main(kind: str, root: str, out: str) -> None:
    import cv2
    from hm_workers.processors.identify import Appearance, Faces

    if kind not in ("face", "body", "pet"):
        raise SystemExit("kind must be face, body or pet")
    model = Faces() if kind == "face" else Appearance()
    vectors, skipped = [], 0
    for path in sorted(Path(root).glob("*/*")):
        image = cv2.imread(str(path))
        if image is None:
            skipped += 1
            continue
        if kind == "face":
            found = model(image)
            if found is None:
                skipped += 1
                continue
            vector = found[0]
        else:
            vector = model(image)
        vectors.append((path.parent.name, [float(x) for x in vector]))
    Path(out).write_text(json.dumps(pairs(vectors, kind)))
    print(f"{len(vectors)} images used, {skipped} skipped")


if __name__ == "__main__":
    main(*sys.argv[1:4])
