# ADR-0011: Use very strong matches as names

- **Status:** Proposed
- **Date:** 2026-12-25
- **Owners:** project owner

## Context

The owner had labelled hundreds of sightings and asked not to confirm obvious
ones. Until now an appearance match was never more than "possible".

## Decision

A face match at the existing "likely" bar, or an appearance match far above it
with a clear lead over another person, is "likely": used in text and left out of
the main review queue. It is never "confirmed", never becomes a sample or an
anchor, and is not given to two people on screen at once. It can be corrected,
and switched off by configuration (I-5: only high confidence names a person).

## Consequences

Some wrong names will be used until somebody corrects them. On this
installation's labels, matching across clips of the same hours was right about
99% of the time at these bars; that is one household over two days, not an
evaluation, and clothes shared or swapped between children would defeat it.
