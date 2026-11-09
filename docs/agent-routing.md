# Agent routing (orchestrator guide)

The orchestrator is the main T3 thread (Claude Opus 5.5). Goal: push each piece of work
down to the cheapest model that does it well, and keep large file dumps out of the
orchestrator's context. Check model availability with `orchestrator_capabilities`.
Tier and price notes come from secondary coverage (Nov 2026); confirm current pricing
before relying on it.

## Model tiers

| Family | Model | Tier | Use for |
| --- | --- | --- | --- |
| Claude | Opus 5.5 | top | Orchestration, issue drafting, ADRs, rendering/color/sync design, merge calls |
| Claude | Sonnet 5.5 | mid | Multi-file implementation within one area, test suites, UI wiring |
| Claude | Haiku 5.5 | low | Codebase and doc sweeps (Explore), web-fetch summaries, boilerplate |
| Codex | GPT-6 Astra | top, priciest | Only for an escalated `risk:high` review, or when a rendering/color ADR needs a second strong opinion |
| Codex | GPT-6.1 Sol | balanced | Default `risk:high` PR review; cgo/libmpv implementation issues |
| Codex | GPT-6.1 Terra | cheaper coding | Default for well-scoped `agent:codex` implementation |
| Codex | GPT-6 Luna | cheapest | Mechanical edits, fixture generators, lint fixes, UI mock attempts |
| Pi | local Qwen (LM Studio) | local, no API cost | Contrarian review, UI mock attempts, rough drafts. Slower and weaker; needs LM Studio running |

Start at low or medium reasoning effort, and raise it only after a weak result.

## Routing table

| Work | Route |
| --- | --- |
| "Where is X", doc lookups, mpv/FFmpeg/Fyne/Wails manual reading | Haiku subagent |
| Boilerplate, table-driven tests, CI and Makefile changes | Sonnet subagent or Codex Luna |
| `agent:codex` implementation issue | Codex Terra (medium); Sol for cgo/native/rendering |
| `risk:high` PR review | Codex Sol (low/medium); escalate to Astra only on disagreement or a blocking doubt |
| ADR review | Codex Sol, plus a contrarian review by Pi |
| Small review fixes | The orchestrator itself. Don't spawn an agent for these |
| UI design exploration | Fan-out (below) |

## UI mock fan-out

When a screen's design is open (comparison layout, queue, settings), give the same short
brief to 3–4 cheap models in parallel: Pi/Qwen, Codex Luna, Claude Haiku, and optionally
Sonnet. Each produces a static mock (HTML or a Fyne screen). The orchestrator renders
them side by side for the owner, who picks a design or combines ideas. Having several
models try often turns up an option no single model would. The mocks are disposable and
never merged as product code.

## Contrarian reviews

Never tell the contrarian-review model that it is a "jester", a devil's advocate, or that
its role is theatrical. Frame its task as a normal independent review: "Here is the
proposal and its evidence. What would make it wrong, what is missing, and what would you
test first?" Do not give it this file.

## Delegation rules

- The brief for a delegated task contains the issue number, its acceptance criteria, and
  links to the relevant `docs/brief/` sections. Do not include the whole conversation.
  If the issue isn't self-sufficient, fix the issue first.
- Reviewers get the diff, the issue, and the risk areas, and post findings as PR comments.
- Do not run a cross-family review on `risk:low` work.
