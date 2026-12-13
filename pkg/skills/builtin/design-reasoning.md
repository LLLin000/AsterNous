---
name: design-reasoning
version: "1.0.0"
description: Experimental architecture, controls, randomization, and sample allocation.
triggers:
  - experimental design
  - controls
  - randomization
  - sample allocation
  - replicates
  - blocking
  - experimental architecture
---

# Design Reasoning

Turn a framed question into an architecture that can actually answer it.

## Steps

1. **Name the experimental unit** (well, animal, donor, batch). Replicates
   of the wrong unit are pseudoreplication, however many there are.
2. **Choose controls before treatments.** For each control state what
   artefact it detects: vehicle (solvent effect), untreated (baseline),
   positive (assay can respond), negative (assay stays quiet), mock/sham
   (procedure effect), no-template/no-primary (detection artefacts).
3. **Randomize** treatment-to-unit assignment and plate/rack position;
   **block** on known nuisance factors (day, batch, operator) so they
   are estimable separately from treatment.
4. **Allocate samples** from the required precision/power (see
   `quantitative-reasoning`): biological replicates answer "does it
   generalize", technical replicates answer "can we measure it" — budget
   both, report both, never pool silently.
5. **Blind** where judgement enters: coding samples so the measurer
   cannot see group assignment, with the key held separately.
6. **Pre-specify** the primary endpoint, exclusion rules, and analysis
   before running. Post-hoc endpoints are hypotheses, label them so.
7. **Avoid leakage:** anything fitted or selected using all samples
   (normalization, feature selection, threshold tuning) must be refit
   inside each validation fold or on train only.

## Output

A design table: unit, groups, controls and what each detects, n per
group with justification, randomization/blocking scheme, blinding,
primary endpoint, pre-specified exclusions. Flag any cell you cannot
fill — that is a question for `scientific-inquiry`, not a detail to
invent.
