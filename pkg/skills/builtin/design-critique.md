---
name: design-critique
version: "1.0.0"
description: Scientific-validity review — missing controls, unit and dilution sanity checks, leakage and bias.
triggers:
  - controls critique
  - design critique
  - validity review
  - missing controls
  - sanity check
  - leakage
  - bias
  - dilution check
---

# Design Critique

Review a design or protocol adversarially: assume it is wrong and find
where. Critique the plan, never the person.

## Checklist

1. **Controls:** enumerate expected controls (vehicle, positive,
   negative, mock, no-template). For each missing one, name the artefact
   that now goes undetected and whether the claim survives it.
2. **Units and dilution sanity:** recompute every C1V1 = C2V2; check
   mM vs µM, mg/mL vs µg/mL, % v/v vs % w/v, fold-dilutions; confirm
   final solvent % and working concentrations are physically sane and
   below solubility/toxicity limits.
3. **Leakage:** any fitting, normalization, feature selection, or
   threshold choice using test/all data contaminates the result.
   Check train/test and plate/batch separation.
4. **Bias and confounding:** randomization present? Position effects,
   batch/day/operator blocking, blinding of measurement, selective
   exclusion, survivorship in readouts.
5. **Identifiability:** could a mundane alternative (edge effect,
   evaporation, carryover, autofluorescence) produce the expected
   pattern? Is there a measurement that separates them?
6. **Replication:** is the unit of replication the unit of the claim?
   Technical replicates masquerading as biological ones is fatal.
7. **Statistics:** primary endpoint pre-specified? Multiplicity handled?
   n justified by variance and effect size, not habit?
8. **Feasibility:** volumes, timing collisions, equipment limits —
   a design that cannot be executed as written will be executed as
   something else.

## Output

Findings ordered fatal → major → minor, each with: evidence (quote or
arithmetic), the artefact it permits, and the concrete fix.
End with a verdict: sound / sound-with-fixes / not interpretable as
designed. Do not soften a fatal finding into a suggestion.
