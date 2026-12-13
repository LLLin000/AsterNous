---
name: experimental-design
version: "1.0.0"
description: Wet-lab design — Reconstruction Gate, 5 core lab parameters, controls, replicates, randomization, time windows, candidate trade-offs.
triggers:
  - experimental design
  - protocol design
  - microplate layout
  - controls randomization
  - replicates
  - time window
  - reconstruction gate
---

# Experimental Design

Design before detail. No layout, dilution, or schedule is drawn
until the Reconstruction Gate passes and the 5 core parameters
below are pinned or explicitly flagged unknown.

## Reconstruction Gate

First, restate in your own words and get user confirmation on:

- the research question and the claim it must support;
- the analysis unit (well, culture, animal, donor, batch);
- T0 and every fixed time point / deadline;
- the primary endpoint and how it will be read.

If the restatement is wrong, every downstream choice is wrong.
Pause for confirmation whenever any item is ambiguous.

## 5 core lab parameters

Diagnose each; mark missing ones `Unknown`, never invent them:

1. **Object & baseline** — system, strain/cell line, passage,
   baseline state, inclusion criteria.
2. **Groups & controls** — treatment arms plus matched controls
   (see `skill://experimental-design/references/control-design-checklist.md`).
3. **Carrier & replicates** — vessel/plate, independent biological
   replicates `n`, technical replicates distinguished from them.
4. **Timeline** — T0, incubation windows, cross-day constraints,
   read times, time-matched harvesting.
5. **Readout** — primary endpoint, instrument, saturation range,
   normalization denominator.

## Design rules

- Controls: blank, vehicle, negative, positive, and time-matched
  where the biology requires them. Name what artefact each detects.
- Replicates: biological `n` is the unit of the claim; wells or
  reads within one biological replicate are technical, not `n`.
- Randomization: randomize or block position, plate, batch, day,
  and operator; never confound treatment with position or time.
- Time windows: check every step against fixed windows and
  deadlines; a design that cannot be executed as written fails.
- Layout: symmetrical, position-balanced layouts; for plates see
  `skill://experimental-design/references/microplate-layout-rules.md`.

## Candidate trade-offs

When parameters are sparse or competing, present 1–2 candidate
designs, each with its explicit trade-offs (power vs cost,
duration vs resolution, robustness vs simplicity) and the core
assumption the user must accept. Wait for the user to pick the
assumption before detailing volumes, layouts, or schedules.
Never bury a consequential assumption inside a finished protocol.
