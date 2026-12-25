from hmeval import metrics


def track(category, start=0, end=1000, identities=()):
    return {"category": category, "start_ms": start, "end_ms": end,
            "identities": list(identities)}


def ref(entity, certainty, confidence=0.9):
    return {"entity_id": entity, "certainty": certainty, "confidence": confidence}


def test_rate_without_trials_is_unknown():
    assert metrics.rate(0, 0) == {"value": None, "n": 0, "count": 0}
    assert metrics.rate(1, 4)["value"] == 0.25


def test_track_matching_is_one_to_one_and_respects_time():
    objects = [{"category": "person"}, {"category": "person", "start_ms": 5000, "end_ms": 6000},
               {"category": "dog"}]
    tracks = [track("person", 0, 3000), track("person", 4800, 6000), track("cat")]
    pairs, extra = metrics.match_tracks(objects, tracks)
    assert [t and t["start_ms"] for _, t in pairs] == [0, 4800, None]
    assert [t["category"] for t in extra] == ["cat"]
    report = metrics.detection([(pairs, extra)])
    assert report["recall"] == {"value": 0.6667, "n": 3, "count": 2}
    assert report["by_category"]["dog"]["value"] == 0.0 and report["unexpected_tracks"] == 1


def test_possible_is_not_a_claim_unless_asked():
    t = track("person", identities=[ref("a", "possible", 0.99), ref("b", "likely", 0.6)])
    assert metrics.claimed(t) == "b" and metrics.claimed(t, count_possible=True) == "a"
    assert metrics.claimed(track("person", identities=[ref("a", "possible")])) is None
    assert metrics.claimed(track("person", identities=[ref(None, "confirmed")])) is None


def test_identity_rates_per_class():
    report = metrics.identity([
        ("person", "a", "a"),  # correct
        ("person", "a", None),  # false reject
        ("person", "b", "a"),  # wrong name: false accept and false reject
        ("person", None, "a"),  # stranger accepted
        ("person", None, None),  # stranger stays unknown
        ("pet", "m", "m"),
    ])
    person = report["person"]
    assert person["false_accept"] == {"value": 0.4, "n": 5, "count": 2}
    assert person["false_accept_of_unknowns"] == {"value": 0.5, "n": 2, "count": 1}
    assert person["false_reject"] == {"value": 0.6667, "n": 3, "count": 2}
    assert person["unknown"] == {"value": 0.4, "n": 5, "count": 2}
    assert report["pet"]["false_accept_of_unknowns"]["value"] is None


def test_episode_merge_and_split_rates():
    golden = [["a", "b"], ["c"], ["d"]]
    report = metrics.episodes(golden, {"a": "1", "b": "2", "c": "3", "d": "3"})
    assert report["false_split"] == {"value": 1.0, "n": 1, "count": 1}
    assert report["false_merge"] == {"value": 0.2, "n": 5, "count": 1}
    # two clips without any episode are not thereby merged
    alone = metrics.episodes([["a"], ["b"]], {"a": None, "b": None})
    assert alone["false_merge"]["value"] == 0 and alone["without_episode"] == 2


def question(language="en", answerable=True, statements=(), unsupported=None, allowed=("c1",),
             expected=("c1",), forbidden=()):
    return {"language": language, "answerable": answerable,
            "allowed": None if allowed is None else set(allowed), "expected": set(expected),
            "forbidden": list(forbidden),
            "answer": {"statements": list(statements), "unsupported": unsupported}}


def statement(*clips, origin="observed", text="x", notes=()):
    return {"origin": origin, "text": text, "evidence": [{"clip": c} for c in clips],
            "note_ids": list(notes)}


def test_ask_answerability_and_unsupported_assertions():
    report = metrics.ask([
        question(statements=[statement("c1"), statement("c2")]),  # one outside support
        question(statements=[statement(origin="unknown")]),  # abstained although answerable
        question("uk", answerable=False, statements=[statement(origin="unknown")],
                 allowed=None, expected=()),
        question("uk", answerable=False, statements=[statement()], allowed=None, expected=()),
        question("uk", statements=[statement(notes=["n"]), statement("c1", text="Сірий КІТ")],
                 forbidden=["сірий кіт"], allowed=None, expected=()),
        question(statements=[statement("c1")], unsupported="no", expected=()),
    ])
    assert report["en"]["answered_when_answerable"] == {"value": 0.3333, "n": 3, "count": 1}
    assert report["uk"]["abstained_when_unanswerable"] == {"value": 0.5, "n": 2, "count": 1}
    assert report["en"]["unsupported_assertion"] == {"value": 0.3333, "n": 3, "count": 1}
    assert report["uk"]["unsupported_assertion"] == {"value": 0.6667, "n": 3, "count": 2}
    assert report["all"]["expected_evidence_cited"] == {"value": 0.5, "n": 2, "count": 1}


def test_recall_at_k_is_averaged_per_query_and_language():
    report = metrics.recall_at_k([
        ("en", {"a", "b"}, ["a", "x", "b"]), ("uk", {"c"}, [None, "c"])], ks=(1, 3))
    assert report["all"] == {"queries": 2, "recall@1": 0.25, "recall@3": 1.0}
    assert report["en"]["recall@1"] == 0.5
    assert metrics.recall_at_k([], ks=(1,))["uk"] == {"queries": 0, "recall@1": None}
