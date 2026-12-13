---
name: evidence-verification
version: "1.0.0"
description: Quote-before-synthesis evidence checks — retraction and preprint flags, species and application matching, paywall honesty.
triggers:
  - evidence verification
  - quote before synthesis
  - retracted preprint
  - species application match
  - verify citation
  - paywalled source
---

# Evidence Verification

No external claim enters a design, calculation, or conclusion
without a retrieved source. Memory is not a source.

## Quote-before-Synthesis

Before using any concentration, incubation time, antibody dilution,
MIC, or product parameter from an external source:

1. Retrieve it (`source://`, `doi://`, `rrid://`, `pubchem://`,
   or an uploaded document) — never quote from memory.
2. Extract the verbatim supporting fragment first.
3. Only then synthesize your conclusion, citing that fragment.

If you cannot produce the fragment, the claim is `Unknown`, not
"probably". Synthesis without a quote is fabrication risk.

## Integrity checks

For every source, check and state explicitly:

- **Retraction:** `retracted: true` if the work was retracted.
  Never cite a retracted result as support; flag it if found.
- **Preprint:** `is_preprint: true` for non-peer-reviewed work;
  note that findings may change before publication.
- **Version/status:** corrected, expression of concern, or
  superseded — use the current version, not the first hit.

## Applicability checks

A real result can still be the wrong result. Verify match on:

- **Species / host / strain** — human vs mouse data, cell line
  identity, host organism for vectors and antibodies.
- **Application** — IF vs WB vs IHC vs flow vs ELISA; a reagent
  validated for one application is not validated for another.
- **Identifier** — RRID, catalogue number, clone, lot-independent
  properties; confirm the exact product, not a same-name product.
- **Conditions** — concentration, time, temperature, matrix;
  do not transplant numbers across incompatible conditions.

## Paywalls and missing full text

- If only an abstract, landing page, or paywall is reachable,
  say so plainly; do not reconstruct the full text from memory.
- Ask the user to provide the PDF, datasheet, or a screenshot /
  image of the relevant page, then verify against that document.
- Distinguish "abstract supports it" from "full text supports it".

## Output habit

Per claim: verbatim quote → source identifier → integrity flags
(retracted/preprint) → applicability verdict (match / mismatch /
unknown). Unverifiable claims stay out of the design.
