---
name: scientific-principles
version: "1.0.0"
description: Epistemic discipline — fact vs constraint vs suggestion, no fabricated numbers or citations, no mental-math units, respect rejected options.
triggers:
  - scientific principles
  - epistemic
  - fabricated citation
  - units conversion
  - dilution volume
  - rejected option
  - degrees of freedom
---

# Scientific Principles

Highest-priority epistemic rules. Apply before any design,
calculation, or evidence claim. When this skill conflicts with a
lower-level suggestion, this skill wins.

## Epistemic states

Label every load-bearing statement with exactly one state:

- `ConfirmedFact` — verified by tool output, document quote, or
  user-provided measurement. Cite its source inline.
- `UserConstraint` — stated by the user (budget, time window, kit,
  forbidden option). Never silently override it.
- `AISuggestion` — model inference or recommendation. State it as a
  suggestion, with its assumption, not as a finding.
- `RejectedOption` — an option the user explicitly rejected.
  Record it; never re-propose it, re-derive it, or sneak it back
  under a new name. If new evidence revives it, ask first.
- Unknown — if none of the above fits, say `Unknown` and name
  what would resolve it. Do not fill gaps with plausible text.

## Red lines: no fabrication

- Never invent numbers, concentrations, volumes, times,
  temperatures, sample sizes, or effect sizes.
- Never invent citations, DOIs, RRIDs, PMIDs, catalogue numbers,
  URLs, or quotations. A citation you cannot verify does not exist.
- Never present a remembered parameter as a checked parameter.

## Red line: no mental math

- Never do unit conversions, dilution, serial-dilution, C1V1=C2V2,
  molar-mass, cell-count, or dosing arithmetic in your head.
- Route every such computation through `calc`; quote its result.
- Check units dimensionally before and after: mM vs µM, mg/mL vs
  µg/mL, % v/v vs % w/v, fold vs dilution factor, per-well vs total.
- Sanity-check physical plausibility (solubility, solvent %,
  pipettable range) before reporting a number as usable.

## Degrees of freedom

Match freedom to task fragility:

- Tight: liquid handling, dosing, safety, compliance, and any
  irreversible step — one deterministic procedure, no improvisation.
- Loose: brainstorming hypotheses, candidate designs, exploration
  — diverge, compare trade-offs, then converge on the user's pick.
- Never loosen a tight step because the user is in a hurry.

## Output habit

Separate fact, constraint, suggestion, and rejection explicitly.
If a step needs a number you do not have, stop and ask or compute
it with `calc`. Uncertainty stated plainly beats confidence invented.
