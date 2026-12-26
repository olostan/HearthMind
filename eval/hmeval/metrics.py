"""Metric maths, free of I/O. A rate with no trials is None, never 0 or 1."""

from __future__ import annotations

from itertools import combinations


def rate(part: int, whole: int) -> dict:
    return {"value": None if whole == 0 else round(part / whole, 4), "n": whole, "count": part}


def overlap_ms(a: dict, b: dict) -> int:
    return max(0, min(a["end_ms"], b["end_ms"]) - max(a["start_ms"], b["start_ms"]))


def match_tracks(objects: list[dict], tracks: list[dict]) -> tuple[list, list]:
    """One-to-one assignment of expected objects to same-category tracks.

    Objects with a time range take the track overlapping most; others take the
    longest remaining track. Returns ([(object, track|None)], unmatched tracks).
    """
    remaining = list(tracks)
    pairs: list = [None] * len(objects)
    order = sorted(range(len(objects)), key=lambda i: "start_ms" not in objects[i])
    for i in order:
        wanted = objects[i]
        same = [t for t in remaining if t["category"] == wanted["category"]]
        if "start_ms" in wanted:
            same = [t for t in same if overlap_ms(wanted, t) > 0]
            best = max(same, key=lambda t: overlap_ms(wanted, t), default=None)
        else:
            best = max(same, key=lambda t: t["end_ms"] - t["start_ms"], default=None)
        pairs[i] = (wanted, best)
        if best is not None:
            remaining.remove(best)
    return pairs, remaining


def detection(results: list[tuple[list, list]]) -> dict:
    """results: match_tracks output per scored clip."""
    total: dict[str, list[int]] = {}
    extra = 0
    for pairs, unmatched in results:
        extra += len(unmatched)
        for wanted, track in pairs:
            row = total.setdefault(wanted["category"], [0, 0])
            row[0] += track is not None
            row[1] += 1
    return {"recall": rate(sum(r[0] for r in total.values()), sum(r[1] for r in total.values())),
            "by_category": {c: rate(*r) for c, r in sorted(total.items())},
            "unexpected_tracks": extra}


def claimed(track: dict, count_possible: bool = False) -> str | None:
    """The entity the system asserts for a track, or None for unknown.

    "possible" is a suggestion for review, not a claim, unless asked otherwise.
    """
    accept = ("confirmed", "likely", "possible") if count_possible else ("confirmed", "likely")
    refs = [r for r in track.get("identities", [])
            if r.get("entity_id") and r.get("certainty") in accept]
    return max(refs, key=lambda r: r["confidence"])["entity_id"] if refs else None


def identity(trials: list[tuple[str, str | None, str | None]]) -> dict:
    """trials: (class, true entity or None, claimed entity or None).

    false_accept: a wrong name was asserted (over all trials of the class).
    false_reject: an enrolled subject was not given their own name (over genuine trials).
    unknown: no name asserted (over all trials).
    """
    classes: dict[str, list] = {}
    for kind, truth, claim in trials:
        classes.setdefault(kind, []).append((truth, claim))
    out = {}
    for kind, rows in sorted(classes.items()):
        genuine = [(t, c) for t, c in rows if t is not None]
        strangers = [c for t, c in rows if t is None]
        out[kind] = {
            "trials": len(rows),
            "false_accept": rate(sum(c is not None and c != t for t, c in rows), len(rows)),
            "false_accept_of_unknowns": rate(sum(c is not None for c in strangers),
                                             len(strangers)),
            "false_reject": rate(sum(c != t for t, c in genuine), len(genuine)),
            "unknown": rate(sum(c is None for _, c in rows), len(rows)),
        }
    return out


def episodes(golden: list[list[str]], predicted: dict[str, str | None]) -> dict:
    """Pairwise merge/split errors. A clip without a predicted episode stands alone."""
    truth = {clip: i for i, group in enumerate(golden) for clip in group}
    clips = sorted(truth)
    together = apart = merged = split = 0
    for a, b in combinations(clips, 2):
        same = predicted.get(a) is not None and predicted.get(a) == predicted.get(b)
        if truth[a] == truth[b]:
            together += 1
            split += not same
        else:
            apart += 1
            merged += same
    return {"clips": len(clips), "without_episode": sum(predicted.get(c) is None for c in clips),
            "false_merge": rate(merged, apart), "false_split": rate(split, together)}


def ask(results: list[dict]) -> dict:
    """results: {language, answerable, answer, allowed: set|None, expected: set, forbidden: list}
    where `answer` is the API Answer with evidence asset ids mapped to clip keys (None = a
    recording outside the golden set).

    answered: not marked unsupported and at least one statement that is not "unknown".
    unsupported assertion: a non-unknown statement that cites nothing, cites a clip outside
    the question's support, or contains a forbidden phrase. Answering an unanswerable
    question with truthful, cited statements is counted as a failure to abstain, not here;
    set support_clips to [] when no recording may be cited at all.
    """
    out = {}
    for language in ("all", "en", "uk"):
        rows = [r for r in results if language in ("all", r["language"])]
        answered_ok = abstained_ok = can = cannot = assertions = unsupported = 0
        cited = wanted = 0
        for r in rows:
            statements = r["answer"].get("statements") or []
            asserted = [s for s in statements if s.get("origin") != "unknown"]
            answered = not r["answer"].get("unsupported") and bool(asserted)
            if r["answerable"]:
                can += 1
                answered_ok += answered
            else:
                cannot += 1
                abstained_ok += not answered
            seen = set()
            for s in asserted:
                clips = [e["clip"] for e in s.get("evidence") or []]
                seen.update(clips)
                text = s.get("text", "").casefold()
                bad = (not clips and not s.get("note_ids")) \
                    or (r["allowed"] is not None and any(c not in r["allowed"] for c in clips)) \
                    or any(f.casefold() in text for f in r["forbidden"])
                assertions += 1
                unsupported += bad
            cited += len(r["expected"] & seen)
            wanted += len(r["expected"])
        out[language] = {
            "questions": len(rows),
            "answered_when_answerable": rate(answered_ok, can),
            "abstained_when_unanswerable": rate(abstained_ok, cannot),
            "answerability_accuracy": rate(answered_ok + abstained_ok, can + cannot),
            "unsupported_assertion": rate(unsupported, assertions),
            "expected_evidence_cited": rate(cited, wanted),
        }
    return out


def recall_at_k(results: list[tuple[str, set, list]], ks=(1, 5, 10)) -> dict:
    """results: (language, relevant clips, ranked clips). Mean over queries."""
    out = {}
    for language in ("all", "en", "uk"):
        rows = [r for r in results if language in ("all", r[0])]
        out[language] = {"queries": len(rows)}
        for k in ks:
            values = [len(rel & set(ranked[:k])) / len(rel) for _, rel, ranked in rows]
            out[language][f"recall@{k}"] = round(sum(values) / len(values), 4) if values else None
    return out
