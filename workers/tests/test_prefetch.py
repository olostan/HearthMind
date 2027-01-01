import pytest

pytest.importorskip("cv2")

from hm_workers.processors.common import prefetch  # noqa: E402


def test_prefetch_keeps_order():
    assert list(prefetch(iter(range(50)), size=2)) == list(range(50))


def test_prefetch_raises_the_producers_error():
    def items():
        yield 1
        raise ValueError("boom")

    out = prefetch(items())
    assert next(out) == 1
    with pytest.raises(ValueError, match="boom"):
        next(out)


def test_prefetch_closes_the_source_when_abandoned():
    closed = []

    def items():
        try:
            yield from range(1000)
        finally:
            closed.append(True)

    out = prefetch(items(), size=2)
    assert next(out) == 0
    out.close()
    assert closed == [True]
