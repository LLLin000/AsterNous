# Control Design Checklist

Every arm answers a specific artefact. For each control below:
state present/absent, what it detects, and what claim fails
without it. A missing control is a finding, not a footnote.

## Blank

- No sample / no reagent / medium only, processed identically.
- Detects: background signal, autofluorescence, reagent
  contamination, instrument offset. Defines the zero.

## Vehicle (solvent)

- Same solvent, same final % v/v, same addition schedule as the
  treated arm, minus the active compound.
- Detects: solvent toxicity/effects (e.g. DMSO) attributed to
  the treatment. Required whenever stock is solvent-dissolved.

## Negative

- Condition expected to give no / minimal response: untreated,
  mock-transfected, isotype, non-targeting sequence, dead /
  inactivated material, as the biology dictates.
- Detects: false positives from the procedure itself; sets the
  specificity floor for the readout.

## Positive

- Condition expected to give a known response: known agonist,
  reference compound, spiked standard, validated positive sample.
- Detects: a dead assay — failed reagents, wrong conditions,
  or instrument failure masquerading as a negative result.
- Must be independent of the treatment being tested.

## Time-matched

- Controls harvested/read at the same time points as treated
  samples, not a single convenient baseline.
- Detects: drift over time (growth, evaporation, degradation,
  circadian/batch effects) attributed to treatment duration.

## Checks before sign-off

- [ ] Each treatment arm has its matched vehicle/blank set.
- [ ] Positive control can fail independently of the result.
- [ ] Controls share plate, batch, timing, and handling.
- [ ] Control replicates are biological where the claim is.
- [ ] Missing controls are named, with the artefact they
      would have detected and the resulting limitation.
