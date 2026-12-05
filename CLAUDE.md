# Project context

@context/core/nakama-go.md

The import above selects the active context. Keep one import here. A genre document imports the core, and a game document imports its genre. Runtime facts belong to the core, shared genre constructs to the genre, and a title's vocabulary, tuning, and chosen features to the game.

**This is the template repository. It holds no game.** Work here improves the core context, the genre documents, the game stub (`context/games/_template.md`), the reference plugin code, and the Claude Code assets. Don't create a game document here. A game team creates a repository from this template and runs `/new-game <title> <genre>` in it. That turns the instance into a game repository: it creates `context/games/<title>.md` from the stub, replaces this file and the README with the game-level versions in `.claude/skills/new-game/templates/`, and sets the game's module path and container names.

Keep those game-level templates in step with changes to the template's layers and assets, because they're what every game repository starts from.

Keep each fact in one layer: no genre content in the core, and no title-specific names or numbers in a genre. When you add a skill, workflow, agent, or rule, list it in the core document's "Claude Code assets" table or in the genre's skills table.

Claude Code assets live in `.claude/`:

- `skills/`: procedures.
- `workflows/`: multi-agent build and review.
- `agents/`: a runtime expert and a reviewer, both with project memory in `agent-memory/`.
- `rules/`: the engineering workflow (always loaded), plus path-scoped guidance for pinned files and protobuf definitions.
- `settings.json`: permissions, plus a gofmt hook.
