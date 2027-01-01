# ADR-0010: A day told as a story

- **Status:** Proposed
- **Date:** 2026-12-25
- **Owners:** project owner

## Context

The digest listed counts and first sightings, which is hard to read. The owner
asked for a consistent account of each day. Hundreds of clip descriptions do not
fit a local model's context.

## Decision

`hearthd` writes a story from the day's clip descriptions with a local, trusted
text model (`model_server.story_preset`), in two steps: blocks by room and time,
then parts of the day. It runs on request, and once for each past day of the last
week during the description window. Stories are revisioned rows (`day_stories`)
with processor version, model and input fingerprint.

The story is derived prose, never evidence or a fact: no belief, pattern or
answer is built from it. Each paragraph keeps its clips and is shown only while
all of them are available; erasing a clip or changing a camera's mask deletes it. Names are stored as entity references, so
forgetting somebody removes them.

## Consequences

The model can still merge or misattribute what notes say; the clips are linked so
it can be checked. It is written in English only. Changing the prompts changes
`story/N` and needs an evaluation set that does not exist yet.
