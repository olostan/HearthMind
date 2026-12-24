# Missing Ideas and Suggested Functionality

Suggestions, not commitments. "R1" means it is already in the [plan](IMPLEMENTATION_PLAN.md).

## Trust

| Idea | Why | When |
|---|---|---|
| Coverage gaps: what the home could not see | Absence of evidence is not evidence of absence | R1 |
| "Why do you think that?" on every answer | Makes provenance visible | R1 |
| Privacy pause: named pause states | Family acceptance | R1 ([contract](contracts/POLICY_AND_DELETION.md) §3) |
| Forget a clip, a time range or a person | Control of the memory | R1 |
| Privacy mask zones (neighbours, street) | Do not analyse what is not yours | R1 |
| Household transparency page: what is processed, per camera | Consent | R1 |
| Scheduled pause and guest mode | Convenience | Later (optional) |

Minimum pause, masks and transparency are now part of the proposed plan; their enforcement precedes real-data processing. Defaults are pending decision P1.

## Daily usefulness

| Idea | Why | When |
|---|---|---|
| Review inbox ("who is this?") | Cheapest way to improve accuracy and build the corpus | R1 |
| Morning/evening digest | Value without asking | R1 |
| Standing questions: "tell me if a package stays outside an hour" | Turns chat into a watch, compiled to a reviewable rule | Later |
| Save and share a moment (export with timestamps) | Memories and evidence | Later |
| Household vocabulary: nicknames, inflected Ukrainian forms, "the blue box" | Chat that understands your home | R1 (aliases) |
| "On this day" and family highlights | Delight; opt-in | Later |
| Weather and school/holiday calendar as context | Fewer false "changes" | Later |

## Other inputs

| Idea | Why | When |
|---|---|---|
| Receipts and manual notes | Food cannot work without them | R1 |
| Voice note from phone ("I put the passports in the desk") | Excellent for "where is it" | Later, small |
| Ring doorbell press and alarm events | Cheap, precise signals | R1 if the library exposes them |
| Home Assistant sensors (doors, presence) | Better truth than video | Later |
| Frigate / RTSP adapter | Local cameras, no vendor cloud | Later |

## Ecosystem and operations

| Idea | Why | When |
|---|---|---|
| Change feed / webhooks | Apps follow events | Later (manifest covers files now) |
| MCP server over the same read tools as chat | Ask from other assistants; needs the policy gateway, since answers leave the box | Later |
| Model upgrade diff: old vs new answers on the same clips | Safe upgrades | R1 (basic) |
| Label tool that exports the golden corpus | Evaluation without extra work | R1 |
| Demo mode with synthetic data | Open-source contributors never need private video | Later |

## Deliberately not suggested

Real-time alarms, automated actions (locks, purchases), emotion or behaviour scoring of family members, and tracking of individuals outside the home.
