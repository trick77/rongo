# rongo

Numbers: `docs/measurements/`; bullet cites one → read it before overturning.

## Conventions
- UI copy, prompts, answers in English (maintainer talks German).
- TDD: failing test first, then smallest implementation.
- No test hits a real LLM, embeddings endpoint or git remote: `httptest` fakes, local fixture repo.
- Gate = `make check`. `ship init` files: fix in ship, never here.
- Fresh clone: `make hooks` before the first push (no Makefile: `go run github.com/trick77/ship@master hooks`; check, conform and init install it too); without the pre-push hook a push skips the gate.
- Commit subjects + PR titles: Go style `area: what`, gated by ship; release notes list them by area.
- Env config: malformed refuses to start; empty = default.
- Database: read `docs/schema.md` first (regen: its header). Nothing checks a `model.go` field against a column.
- Thread URL posted → `scripts/thread.sh`. Token: sandbox secret prompt, never chat.

## Locked (change needs agreement)
- Pure-Go SQLite: ncruces + sqlite-vec wasm bindings + FTS5, as peeq/loom. Pair bumps by hand, together (`ship.yaml`).
- One SQLite file = whole datastore (no Postgres, Redis, vector service); stdlib `net/http` (no framework, ORM, router).
- `ctags`, never tree-sitter (`internal/symbols/ctags.go`: why). Must be universal-ctags, not macOS's BSD ctags.
- No `rg`: index holds every file worth searching; its substring lane is the text search.
- Wire layer = llmwire: gaps, new models land there first. Models = profile ids; hosts, keys = `LLMWIRE_*`, never read by rongo. No model id, reasoning level, limit or rate in rongo code.
- `embed.Model` is a build constant, never config: other model = new database.
- Plumbing is kit's. One exception, `internal/store/migrate.go`: `0003_*`, `0010_*` share a version, kit's runner refuses that, renaming history rewrites every database.

## Models
- Model change judged by `TestEvalMeasureAnswers`, run twice. Retrieval numbers show what an answer was built from, not if it was right.
- Eval judge stays mimo-v2.6-flash: it graded every number on record.
- Answer lane where a human reads; gate lane + `ShortGate` where output is an id or label. `WithoutThinking`, `ShortGate`, `WithGateTemperature` never coupled.
- Gates minimal. 15m default timeout = hard cap, never raised. Balanced anywhere new = model change, needs eval.
- Routing judge stays on the gate lane: two measurements went opposite ways (`2026-08-19-candidates.md`, `2026-09-06-routing-rerun.md`).
- `WithGateTemperature` on every id/label/decision call, else the judge re-rolls. It narrows the re-roll, never removes it: no conclusion from a one-question gap.
- Never rank routing by accuracy: never-asking scores well (`2026-09-06-routing-cost-metric.md`).
- Caps size the ANSWER; llmwire adds reasoning, never hand-size for it.

## Answering
- Never store or embed model text *about* code (module, file, symbol summary): goes stale, pulls a vector toward a claim no code honours. Reopen only with a `TestEvalMeasureAnswers` number, then embed-only, never shown.
- Code is truth, docs context: decay-demoted, never broad-excluded (`2026-09-05-doc-demotion.md`). Plans, mock-ups → `BACKEND_INDEX_EXCLUDE`.
- Prompt changes judged on a number, never a hunch (`2026-09-17-ba-diagrams.md`). Diagram failing to draw → corpus as `.txt` FIRST.
- Compare arms inside ONE database: two fresh indexes differ by embedding drift (`2026-09-16-stable-order.md`).

## Threads, routing
- Empty repo restriction = whole corpus: pinned or chosen repo gone → FAIL the turn, never search. Bit 2x.
- Never gather outside the turn's projects (+ `uses` libraries): one ceiling, every path. Live turn: one project named, 11 repos gathered.
- Card offers PROJECTS, never repos: the one option an Analyst tells apart. Interdependent candidates = composition: answer all, no card.
- Cross a repo boundary only with two reasons: gathered code really references the symbol, target repo indexed.
- Measured OFF, stay off: route suffix matching, whole-file reading (`2026-09-11-arms-after-the-crossing.md`), gate `json_object` (`2026-09-13-json-object.md`), second FTS column (`2026-09-16-code-rung.md`), excluding test files (`2026-09-17-test-label.md`), M/TEXT include blocks, switch pass (`2026-11-13-mtext-include-blocks.md`, `2026-11-14-mtext-switches.md`).

## Repos, index
- Repos page: read-only, no CRUD; list = `repos.yaml`. One named branch per entry.
- New extraction rule needs a forced re-index.
- Credentials never leave the machine: regex, not prompt. New shape → `redact_test.go`, invented value.
- Log durations as `time.Duration`, never `.String()`: kit's ECS handler writes `<key>_ms`, a number a query can compare.

## UI
- Warm Editorial dark; `@theme` + fonts as ../loom, ../peeq.
- Expandable: chevron, turns 90° on open toward what it opened; no triangle, plus/minus, glyph swap.
- Ochre = "your move": waiting clarification, not the Done check; gone once decided.
- German is Swiss by string function (`swiss.go`), never a prompt note: measured, moved nothing.
