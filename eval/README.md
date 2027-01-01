# Evaluation harness

Scores a **running** `hearthd` against a golden manifest, through the public API only
(`schemas/CONTRACT.md` section 5). Standard library only.

```sh
uv run pytest && uv run ruff check .
python -m hmeval check MANIFEST
python -m hmeval run MANIFEST --url http://127.0.0.1:8490 --user NAME --out report.json
python -m hmeval calibrate pairs.json
```

`run` exits 2 when some clips of the manifest are not in the instance. The password comes
from `HMEVAL_PASSWORD`, `--password-file` or a prompt, and is sent only over HTTPS or
to loopback. `run` asks questions, so they appear in that account's chat history: use a
dedicated evaluation account.

## Metrics

A rate with no trials is `null`; every rate carries its `n`. Read small `n` as anecdote.

| Block | Meaning |
|---|---|
| `detection` | recall of expected objects (same category, one-to-one) and tracks nobody expected |
| `identity` | per class. `false_accept`: a wrong name asserted; `false_reject`: an enrolled subject not named; `unknown`: no name. `possible` suggestions are not claims unless `--count-possible`. Enrolment clips are never scored; undetected subjects are `not_scored` |
| `episodes` | over clip pairs: `false_merge` (different golden episodes, same predicted) and `false_split` |
| `ask` | by language: answerable questions answered, unanswerable ones abstained, assertions that cite nothing, cite outside the question's support or contain a forbidden phrase |
| `search` | recall@1/5/10, mean over queries; `modes` says whether embeddings were in use |

The harness cannot tell whether a sentence says more than its evidence shows. Read a
sample of answers yourself, and use `forbidden` for known traps.

## Synthetic set (`golden/synthetic`)

Made-up people, pets and events with placeholder media (not playable video). A scripted
worker answers the jobs with what the manifest says, including a lookalike stranger and a
missed bird. It tests the **core's** logic (matching, fusion, Ask, search), and says
nothing about model accuracy. Use an empty throwaway instance:

```sh
C="hearthd -config /tmp/eval/config.yaml"     # its own database, data_dir, spool_dir, port
$C init && $C user set eval admin && $C worker token seed > /tmp/eval/token
python -m hmeval placeholders golden/synthetic/manifest.json
python -m hmeval import-commands golden/synthetic/manifest.json --hearthd "$C" > /tmp/eval/import.sh
sh /tmp/eval/import.sh && $C serve &
python -m hmeval seed golden/synthetic/manifest.json --url URL --user eval \
    --worker-token-file /tmp/eval/token --base BASE     # BASE: first line of import.sh
python -m hmeval run  golden/synthetic/manifest.json --url URL --user eval --base BASE
```

## A private corpus (outside Git)

Footage of a household, its manifest and its reports are private: keep them in a
directory **outside this repository** (for example `/srv/hearthmind-eval`, mode 0700),
never commit them, and do not paste reports with household names into issues.

1. Choose clips with the owner's permission: day, night, weather, several people, similar
   pets, unknown visitors, short interactions, packages, empty scenes, cross-camera walks.
2. Keep three sets: tuning, a fixed held-out set, and recent drift. Never tune on held-out.
3. Write `manifest.json` (below) with what **you** saw, not what the system said. Use
   `null` for a person you cannot or should not identify.
4. Use a separate evaluation instance: `hmeval import-commands`, let real workers process
   it, enrol subjects from the `enroll: true` clips in the web app (never from scored ones),
   then `hmeval run`.
5. When a source clip is deleted, delete it from the corpus and its manifest too.

```json
{"schema": 1, "name": "home-heldout-1",
 "cameras": [{"slug": "front", "name": "Front"}],
 "topology": [],
 "entities": [{"key": "p1", "kind": "person|pet|visitor", "name": "as enrolled", "aliases": []}],
 "clips": [{"key": "c1", "camera": "front", "start": "2026-01-05T08:00:00+02:00",
            "file": "media/c1.mp4", "enroll": false,
            "objects": [{"category": "person", "entity": "p1", "start_ms": 0, "end_ms": 4000}]}],
 "episodes": [["c1"]],
 "questions": [{"id": "q1", "language": "uk", "question": "Хто приходив {date:c1}?",
                "answerable": true, "expect_clips": ["c1"], "support_clips": ["c1"],
                "forbidden": []}],
 "searches": [{"language": "en", "query": "parcel", "relevant": ["c1"]}]}
```

`objects`: omit `entity` to score detection only; `null` means a subject who must stay
unknown. `start_ms`/`end_ms` are needed only to tell apart two objects of one category.
`offset_s` may replace `start` (then pass `--base`). `support_clips` defaults to
`expect_clips`; `[]` means no recording may be cited. `topology` is applied by `seed` only.

## Identity thresholds

```sh
# crops/<identity>/*.jpg, outside Git
HM_MODEL_DIR=… uv run --project ../workers python pairs_from_images.py face crops pairs.json
python -m hmeval calibrate pairs.json
```

`pairs.json` is `[{"kind":"face|body|pet","score":0.61,"same":true}]`. A threshold is
proposed only when the one-sided 95 % upper bound of the false accept rate is within the
target (1 % for `likely_*`, 5 % for `possible_*`), which needs at least 299 and 59
different-identity pairs respectively and 30 same-identity pairs. Otherwise the tool
refuses and exits 2. Pairs from the same photos are correlated, so treat the bounds as
optimistic; use crops like the camera produces, not portraits. `identity.margin` is not
calibrated.
