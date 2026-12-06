# <Title>

@../genres/<genre>.md

<!--
Game context for <Title>. `/new-game` copies this template to context/games/<title>.md and points CLAUDE.md at the copy.
This file is committed and shared by the team. It holds decisions about this title only:
runtime facts belong in context/core/, and constructs shared across the genre belong in context/genres/.
Personal notes go in CLAUDE.local.md, which is gitignored.
If this file grows past a few hundred lines, move large sections (tuning tables, per-feature specs) into
context/games/<title>/<topic>.md and import them from here, or make them path-scoped rules in .claude/rules/.
-->

## Premise

<!-- One paragraph: setting, theme, the player's core loop. -->

## Decisions

<!-- One row for each item in the genre's "Decisions a title records before implementing" table, plus any decision made while building.
Choice is the decision, `deferred`, `placeholder: <value>`, or `n/a` for a row that is only needed by a mechanic this title doesn't use.
Features that depend on a deferred row ask before implementing. -->

| Decision | Choice | Decided by / date |
| --- | --- | --- |

## Vocabulary

<!-- The title's names for the genre's generic constructs. Code identifiers, collection names, RPC IDs, and client text use these names.
Example: currency "coins" → "gold"; reward → "tribute". For a survival-strategy title, list each resource slot (food, wood, stone, metal) and each producer with its wire ID. -->

| Genre construct | Name in this game | Identifier |
| --- | --- | --- |

## Selected features

<!-- Which genre mechanics this title uses, which it leaves out, and any title-specific mechanics. Leaving a mechanic out is a decision too. -->

| Mechanic | Status | Notes |
| --- | --- | --- |

## Tuning

<!-- Tables and formulas: costs, durations, rates, caps. Mark unsettled values as placeholders. Never invent tuning in code without a row here. -->

## Client contract

<!-- RPC IDs, notification codes, op codes, and the payload encoding, as they are implemented. Clients depend on these, so record every change. -->

| ID or code | Kind | Purpose | Payload |
| --- | --- | --- | --- |

## Client exposure policy

<!-- Built-in Nakama client APIs that stay open. Every other built-in API that touches game state is blocked with a before-hook. -->

## Open questions

<!-- Questions waiting on design or product decisions, with an owner. -->
