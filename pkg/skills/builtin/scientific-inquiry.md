---
name: scientific-inquiry
version: "1.0.0"
description: Problem framing, identifying missing experimental variables and assumptions before designing an experiment.
triggers:
  - problem framing
  - research question
  - assumptions
  - missing variables
  - hypothesis
  - experimental variables
---

# Scientific Inquiry

Frame the question before choosing a method. Do not let an available
instrument redefine the question.

## Steps

1. **State the question** as one falsifiable sentence: what changes, in
   what system, compared with what, measured how?
2. **Separate observation from inference.** Mark each claim as observed,
   assumed, or unknown. Unknowns that could flip the conclusion are the
   real research plan.
3. **List candidate variables.** Independent (manipulated), dependent
   (measured), and confounding (anything that co-varies with either:
   batch, operator, time, position, donor, passage number).
4. **List assumptions per variable.** Range, unit, source, and what breaks
   if the assumption is wrong (saturation, detection limit, toxicity).
5. **Identify missing information.** For every unknown, name the cheapest
   observation that resolves it: a datasheet, a literature value, a pilot
   well, or a calibration run. Route literature lookups to
   `evidence-research`.
6. **Define the success criterion in advance.** Effect size worth
   detecting, acceptable noise, and the decision each outcome triggers.
7. **Check identifiability.** If two explanations predict identical
   results under the planned measurements, add a discriminating
   measurement or narrow the claim.

## Output

A short brief: question, variable table (name, role, unit, source,
unknown?), assumption list, and the ranked list of missing facts with
how each will be obtained. Unresolved items block downstream design;
say so explicitly rather than designing around them silently.
