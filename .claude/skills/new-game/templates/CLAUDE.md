# <Title> server

@context/games/<title>.md

This repository is the Nakama Go server for **<Title>**, a <genre> game. It was created from the Nakama Go game template. The import above loads the game document, which imports the <genre> genre document, which imports the core Nakama document.

## Where things are decided

- **This game's decisions** go in `context/games/<title>.md`: premise, decisions, vocabulary, selected features, tuning, client contract, and exposure policy. Record every design decision the team approves there in the same change that implements it. Don't invent names, numbers, or rules the game document doesn't contain: ask, or add a clearly marked placeholder row.
- **The client contract is the game document's Client contract table.** Update it whenever an RPC ID, payload, notification code, or op code changes.
- **Template-owned layers:** `context/core/`, `context/genres/`, `context/games/_template.md`, and `.claude/` (skills, workflows, agents, rules, settings) come from the template. Don't edit them here. If one is wrong or missing something, tell the user and suggest the fix for the template repository. Game repositories receive template changes with `git fetch template && git merge template/master`. This file and `README.md` are game-owned: on a merge conflict, keep the game's version.

## Working on a feature

Use the `nakama-build` workflow for a whole feature, or follow the `nakama-feature` skill and the genre's skills directly. Work on a `feature/<name>` branch, and pass `make check` before calling a change done (see the engineering rule). Offer `/nakama-verify` for runtime verification rather than starting containers.
