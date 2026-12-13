---
name: protocol-refinement
version: "1.0.0"
description: Step-by-step wet-lab execution detail — timing, reagent volumes, temperature, and washing.
triggers:
  - protocol
  - step-by-step
  - timing
  - reagent volumes
  - temperature
  - washing
  - wet-lab protocol
---

# Protocol Refinement

Convert a design into an executable, timed bench protocol. Every step
must be doable by a competent person who was not in the room when it
was designed.

## Per-step requirements

For each numbered step state:

- **Action** in imperative form, one action per step.
- **Reagent + volume/mass + final concentration** — never "add some".
  Show the dilution arithmetic or reference `quantitative-reasoning`.
- **Temperature** and vessel/equipment (e.g. 37 °C incubator, on ice,
  room temperature — "RT" undefined is not acceptable).
- **Time** with tolerance where it matters ("incubate 30 min ±5";
  "develop until visible, max 10 min").
- **Washes:** buffer, volume, number of washes, soak time, aspiration
  method. "Wash x3" without buffer/volume is incomplete.
- **Checkpoint:** observable sign the step worked (colour change,
  pellet, confluence %) and what to do if it did not.

## Batch and safety detail

- Master-mix table: per-reaction and total volumes including overage.
- Order of addition where reactions start on first addition (enzyme,
  substrate, cells last often matters).
- Pause points: where the protocol may stop, storage condition, max hold.
- Hazards per step: PPE, waste stream, incompatibilities.
- Total timeline: hands-on vs incubation blocks, computed from the
  steps, not guessed.

## Output

A numbered protocol with per-step volumes/concentrations, temperatures,
times, washing detail, checkpoints, and a master-mix table; totals
checked dimensionally (see `quantitative-reasoning`). Mark every value
sourced from `evidence-research` quotes; unsourced values are
`[VERIFY]`.
