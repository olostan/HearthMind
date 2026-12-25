"""Propose identity thresholds from labelled similarity pairs.

Input: JSON list of {"kind": "face"|"body"|"pet", "score": cosine, "same": bool}.
A threshold is proposed only if the one-sided 95 % upper bound of the false accept
rate at it is within the target; with too few pairs no threshold can satisfy that,
and the tool says how many are needed instead of guessing.
"""

from __future__ import annotations

from math import ceil, comb, log

CONFIDENCE = 0.95
TARGETS = {"likely": 0.01, "possible": 0.05}
MIN_GENUINE = 30
# hearthd applies the *_face keys to face vectors and *_body to body and pet vectors.
KEYS = {"face": "face", "body": "body", "pet": "body"}


def upper_bound(errors: int, trials: int, confidence: float = CONFIDENCE) -> float:
    """Clopper-Pearson one-sided upper bound of a binomial proportion."""
    if errors >= trials:
        return 1.0
    low, high = 0.0, 1.0
    for _ in range(50):
        p = (low + high) / 2
        below = sum(comb(trials, k) * p**k * (1 - p) ** (trials - k) for k in range(errors + 1))
        low, high = (p, high) if below > 1 - confidence else (low, p)
    return high


def needed_impostors(target: float) -> int:
    """Pairs needed before even zero false accepts proves the target."""
    return ceil(log(1 - CONFIDENCE) / log(1 - target))


def allowed_errors(trials: int, target: float) -> int:
    """Largest number of false accepts whose upper bound is within target (-1: none)."""
    low, high = -1, trials
    while low < high:
        middle = (low + high + 1) // 2
        if upper_bound(middle, trials) <= target:
            low = middle
        else:
            high = middle - 1
    return low


def threshold_for(impostor: list[float], target: float) -> float | None:
    """Smallest threshold (accept if score >= t) meeting the target, or None."""
    errors = allowed_errors(len(impostor), target)
    if errors < 0:
        return None
    ranked = sorted(impostor, reverse=True)
    boundary = ranked[errors] if errors < len(ranked) else -1.0
    # Just above the first impostor that must be rejected, to 4 decimals.
    return (int(boundary * 10_000 // 1) + 1) / 10_000


def calibrate(pairs: list[dict]) -> dict:
    out: dict = {}
    for kind in sorted({p["kind"] for p in pairs}):
        if kind not in KEYS:
            raise ValueError(f"unknown kind: {kind}")
        rows = [p for p in pairs if p["kind"] == kind]
        if not all(isinstance(p["same"], bool) and -1.0001 <= p["score"] <= 1.0001 for p in rows):
            raise ValueError("score must be a cosine and same a boolean")
        genuine = [p["score"] for p in rows if p["same"]]
        impostor = [p["score"] for p in rows if not p["same"]]
        result: dict = {"genuine_pairs": len(genuine), "impostor_pairs": len(impostor)}
        for level, target in TARGETS.items():
            entry: dict = {"target_false_accept": target}
            need = needed_impostors(target)
            if len(impostor) < need or len(genuine) < MIN_GENUINE:
                entry["threshold"] = None
                entry["refused"] = (f"sample too small: need >= {need} different-identity and "
                                    f">= {MIN_GENUINE} same-identity pairs")
            else:
                t = threshold_for(impostor, target)
                errors = sum(s >= t for s in impostor)
                entry.update(
                    threshold=t, false_accept=round(errors / len(impostor), 4),
                    false_accept_upper95=round(upper_bound(errors, len(impostor)), 4),
                    true_accept=round(sum(s >= t for s in genuine) / len(genuine), 4),
                    config_key=f"identity.{level}_{KEYS[kind]}")
            result[level] = entry
        out[kind] = result
    notes = ["Pairs sharing images or people are not independent, so the bounds are optimistic.",
             "identity.margin is not calibrated here."]
    if "body" in out and "pet" in out:
        notes.append("body and pet share identity.*_body: use the higher of the two values.")
    return {"kinds": out, "notes": notes}


def config_yaml(result: dict) -> str:
    values: dict[str, float] = {}
    for kind in result["kinds"].values():
        for level in TARGETS:
            entry = kind[level]
            if entry["threshold"] is not None:
                key = entry["config_key"].split(".")[1]
                values[key] = max(entry["threshold"], values.get(key, -1.0))
    if not values:
        return ""
    return "identity:\n" + "".join(f"  {k}: {v}\n" for k, v in sorted(values.items()))
