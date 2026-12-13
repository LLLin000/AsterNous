---
name: evidence-research
version: "1.0.0"
description: Querying literature, RRIDs, PubChem, and datasheets via source URIs; quote-before-synthesis evidence discipline.
triggers:
  - literature search
  - RRID
  - PubChem
  - datasheet
  - source
  - citation
  - evidence
---

# Evidence Research

Find primary evidence, not summaries of summaries. Prefer the paper,
the datasheet, and the registry record over secondary commentary.

## Access pattern

Fetch sources through `source://` URIs, for example a PubMed page, a
PubChem compound record, a SciCrunch RRID resolver page, or a vendor
datasheet PDF. Read the `read` output for that URI; do not guess URLs.

## Quote-before-Synthesis

1. **Quote first.** Copy the exact supporting sentence(s) verbatim into
   your working notes, with source URI and locator (page, section).
2. **Then synthesize.** Paraphrase only after the quote is recorded.
   Never present a paraphrase as if it were the source's words.
3. **Never invent.** If a value, RRID, concentration, or condition was
   not in a fetched source, mark it `[NEEDS SOURCE]` and stop using it
   as a premise.

## What to extract

- **Reagents/antibodies:** catalogue number, RRID, clone, working
  dilution, storage, datasheet version.
- **Compounds:** PubChem CID, canonical SMILES/InChI, molecular weight,
  solubility, stock solvent limits.
- **Methods:** organism/strain, dose, duration, temperature, readout,
  sample size, statistics, and stated limitations.
- **Disagreement:** when sources conflict, record both quotes and the
  conditions differing between them; do not silently pick one.

## Output

An evidence table: claim, verbatim quote, source URI, locator,
confidence (direct / indirect / conflicting). Downstream skills cite
rows of this table, not memory.
