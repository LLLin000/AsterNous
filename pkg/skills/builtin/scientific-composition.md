---
name: scientific-composition
version: "1.0.0"
description: Structuring .asterml hybrid documents and AsterViz v2 interactive scenes.
triggers:
  - .asterml
  - .asterml document
  - AsterViz
  - document structure
  - visualization scene
  - hybrid document
---

# Scientific Composition

Compose results as .asterml hybrid documents: narrative, structured
data, and interactive visualization in one versionable artifact.

## .asterml structure

1. **Frontmatter/metadata:** title, question, design reference,
   protocol reference, evidence references, date, version.
2. **Narrative sections** in reading order: question, design, method,
   results, interpretation, limitations. Prose interprets; it does not
   duplicate tables cell by cell.
3. **Structured blocks:** machine-readable tables/values (units typed,
   not buried in prose), each with provenance — which run, which
   protocol version, which analysis.
4. **Figures as AsterViz scenes** (below), referenced by ID, never
   pasted as opaque images when the underlying data exists.
5. **Deviations and exclusions** declared in the document where they
   happened, cross-referenced to the run record.

## AsterViz v2 scenes

- Declare data series with explicit units and source references.
- Encode uncertainty visually (intervals/bands), not in a caption only.
- Every interactive control (toggle, slider, filter) must have a sane
  default state that tells the main story without interaction.
- Axis limits chosen a priori or disclosed; truncated axes flagged.
- Scene must remain interpretable when exported statically: defaults
  rendered, annotations baked into the scene description.

## Rules

- Numbers in prose must match structured blocks exactly; generate one
  from the other, never hand-copy.
- Claims link to the figure/table/evidence row supporting them.
- Keep the document valid with figures removed: captions and tables
  carry the quantitative story alone.

## Output

A .asterml document skeleton (or completed document) with metadata,
sectioned narrative, typed data blocks, and AsterViz v2 scene
declarations whose defaults render the primary result.
