---
name: scientific-critique
version: "1.0.0"
description: Adversarial design review — Fatal vs Fixable severity, smallest feasible fix, Floor-then-Ceiling subtraction pass.
triggers:
  - scientific critique
  - design critique
  - fatal fixable
  - missing controls
  - validity review
  - protocol review
---

# Scientific Critique

Review plans adversarially: assume the design is wrong and find
where. Critique the plan, never the person. Do not soften a
fatal finding into a suggestion.

## Severity grading

Classify every finding before proposing any fix:

- **Fatal** — the result cannot support the claim as designed:
  missing key control, unit/dimension error, infeasible time
  window, confounding of treatment with position/batch/time,
  biological and technical replicates conflated, wrong analysis
  unit, leakage (fitting or selecting on test/all data).
- **Fixable** — the claim survives but quality or robustness
  suffers: insufficient evaporation margin, suboptimal step
  order, weak randomization, redundant arms, loose timing.
- **Note** — cosmetic or clarity issues only. Rare; use sparingly.

Order findings Fatal → Fixable → Note. A fatal finding ends
the verdict: "not interpretable as designed" until fixed.

## Smallest feasible fix

For each finding give the smallest change that removes the flaw:

- one control, one randomization/blocking change, one corrected
  computation via `calc`, one rescheduled step — not a redesign.
- State the artefact the flaw permits (false positive, drift,
  evaporation gradient, batch effect) and how the fix blocks it.
- If no feasible fix exists within the user's constraints, say
  so and name the constraint that would have to change.

## Floor-then-Ceiling pass

1. **Floor (correctness):** confirm the deterministic minimum —
   no fabricated numbers/citations, controls present, units and
   arithmetic verified, replicates match the claim, schedule
   executable. Nothing below the floor ships.
2. **Ceiling (subtraction):** once correct, subtract. Delete
   redundant arms, defensive caveats that change nothing, and
   steps that produce no decision-relevant readout. The result
   must be executable at the bench exactly as written.

## Output

Per finding: severity, evidence (quote or computed value), the
artefact it permits, smallest feasible fix. End with a verdict:
sound / sound-with-fixes / not interpretable as designed.
