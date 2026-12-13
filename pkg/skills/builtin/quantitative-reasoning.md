---
name: quantitative-reasoning
version: "1.0.0"
description: Dimensional algebra, C1V1=C2V2 dilutions, and replicates plus overage planning via calc and scimath.
triggers:
  - dilution calculation
  - dilution volume
  - C1V1=C2V2
  - dimensional analysis
  - overage
  - master mix
  - replicates planning
  - unit conversion
---

# Quantitative Reasoning

Every number gets units, a derivation, and a sanity check. Use the
`calc`/`scimath` tools for arithmetic; never hand-compute silently.

## Dimensional algebra

1. Write every quantity as value × unit; cancel units explicitly.
2. Convert via stated factors (1 mL = 1000 µL, MW from source) — keep
   the factor visible in the working.
3. Final answer carries a unit; a bare number is unfinished.

## Dilutions: C1V1 = C2V2

- C1·V1 = C2·V2, with V1 the stock volume, C1 stock concentration,
  C2 final concentration, V2 final volume.
- Serial dilutions: multiply factors; state per-step and cumulative.
- % v/v, % w/v, ppm, fold-dilution (1:10 = 1 part in 10 total) — define
  which convention before computing.
- Sanity: V1 ≤ V2 always; final solvent % below the assay's tolerance;
  result within solubility limits. A V1 > V2 means an inverted input.

## Replicates and overage planning

1. Start from required n per group (biological units of the claim).
2. technical replicates = units × reps-per-unit; total reactions
   includes controls, blanks, and calibration points.
3. **Overage:** add 10–20% (state the %) for pipetting loss, dead
   volume, and one repeat of the critical step. Master-mix total =
   per-reaction volume × (n + overage count), rounded up to a pipettable
   volume.
4. Check limiting reagent: the scarcest stock determines how many
   reactions are actually possible; recompute backwards from it.

## Output

A calculation block per derived number: inputs with units and sources,
the equation, tool-computed result, and the sanity check performed.
Flag any input that is `[NEEDS SOURCE]`.
