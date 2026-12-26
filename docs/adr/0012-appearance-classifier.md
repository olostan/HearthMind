# ADR-0012: A classifier over appearance, trained on the household's labels

- Status: Proposed
- Date: 2026-12-25
- Relates to: ADR-0011 (automatic names)

## Context

Recognition compared each sighting with the single most similar labelled one,
using DINOv2-small, and only within six hours. The household labelled about 800
sightings and still saw obvious misses.

## Measurement

Four adults and children, held-out sightings (whole ten-minute moments held out,
so near-identical frames never sit on both sides). "Named" is the share that can
be named at 95% precision.

| Method | Correct | Named |
|---|---|---|
| DINOv2-small, nearest sample (before) | 76% | about 0% |
| CLIP ViT-L/14, nearest sample | 85% | 67% |
| CLIP ViT-L/14, linear classifier | 90% | 77-85% |
| CLIP, SigLIP2 and DINOv2-L together | 89% | 85% |
| CLIP ViT-L/14 fine-tuned with LoRA | 90% | 80% |

Also measured: DINOv2-L, DINOv3-B, OSNet and PersonViT (re-identification
models), colour histograms and ArcFace. None did better alone. ArcFace was right
95% of the time but saw a usable face in only a quarter of sightings. On a day
with no labels of its own accuracy is about 80%; with ten labels per person from
that day it is about 90%.

## Decision

- The appearance model is CLIP ViT-L/14.
- Once two people each have eight labelled sightings, the core fits multinomial
  logistic regression to the labelled appearance vectors, in Go, and retrains it
  when they change. Its probabilities replace similarity scores for people, with
  no time window. A clear face still decides first.
- A name is used unasked at probability 0.8 or more. Similarity alone no longer
  names anybody by appearance, and pets are never named unasked.
- No fine-tuning: LoRA gained little for much more machinery.

## Consequences

- Existing clips must be identified again, then re-matched (`hearthd rematch`).
- The model is 1.2 GB and much slower than the old one without a GPU.
- Accuracy depends on the labels. Wrong labels limit it.
