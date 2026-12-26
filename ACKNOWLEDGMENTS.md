# Acknowledgments

AsterNous builds on open-source engineering ideas and interaction patterns pioneered across the AI agent harness and native desktop ecosystems. We gratefully acknowledge the following projects and authors for inspiring key parts of our design:

## Alma (`yetone/alma`)

- **Repository**: <https://github.com/yetone/alma>
- **Influences in AsterNous**: Go + MyGo native UI ergonomics, including typed inline `@` reference tokens, calm 2-second inline checkmark copy feedback, muted-earth context gauge with a compaction threshold tick, single-shimmer calm subagent progress capsule, per-tab session state isolation, and conversation branch/fork nesting.

## Tern (`stencil-hq/tern`)

- **Repository**: <https://github.com/stencil-hq/tern>
- **Influences in AsterNous**: Spatial economy and attention-respecting agent UX, including the compact combined `[effort | model]` selector chip, 5-state attention indicator, quiet-folding subagent tray with breadcrumb drill-down into subagent transcripts, and safe attachment preview chips.

## oh-my-pi / OMP (`can1357/oh-my-pi`)

- **Repository**: <https://github.com/can1357/oh-my-pi>
- **Influences in AsterNous**: Harness infrastructure and prompt-cache discipline, including append-only journaled `<system-reminder>` tail injection, `PrefixEpochGuard` wire-prefix immutability monitoring, Replace + Hashline atomic `edit` semantics, cache-preserving handoff and compaction, deterministic prompt-cache prefix hygiene, and the default-no-approval smooth execution workflow.
