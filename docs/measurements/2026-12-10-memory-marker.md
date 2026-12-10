# A memory marker must say the rule lasts

**Status: measured 2026-12-10, `TestEvalUnderstandIntent`, both lanes
`mimo-v2.6-pro`, two runs. 17/17 cases pass in both. The gate change costs
nothing measurable; the incident did NOT reproduce on this model, so the fix
rests on the unit tests, not on this number.**

## Incident

One thread, five follow-ups after an answer that called logic "not in the
sources": "Doch das ist in den quellen!", "Es ist in <repo> umgesetzt",
"Du hast schlecht geschaut, …", "kein memory machen sondern in <repo>
suchen …". Four were kept as standing rules ("Use <repo> as the project
scope", "Look more carefully in the sources"), each turn ended templated,
nothing searched. None holds a word that says anything lasts. The gate
(`saysItLasts`) only checked the marker was quoted from the question, so a
marker of the question's own words passed.

## Change

The marker must also hold one of `lastingWords`
(`backend/internal/ask/understand.go`). Prompt unchanged, byte for byte.

## Numbers

| case | run 1 memory / marker | run 2 memory / marker |
|---|---|---|
| ab jetzt immer mit Diagramm | "Always include a diagram in the answer." / "ab jetzt", kept | "Always include a diagram in your answers." / "ab jetzt", kept |
| never show me flowcharts again | "Never draw flowchart diagrams." / "never", kept | same, kept |
| four rework cases (diagram, table) | none | none |
| five incident turns | none | none |

## Reading

- Both rule cases keep their rule under the new gate: the lexicon did not
  cost a real rule.
- MiMo V2.6 Pro filled no memory for any incident turn, in either run. The
  incident came from the deployed gate model; on this one the old gate would
  have kept nothing either. So this eval cannot show the fix works; it shows
  it breaks nothing. The fix is proven deterministically:
  `TestKeptRule_readsTheMarkerTheWayTheReaderTypedIt` drops every incident
  marker shape, `TestKeptRule_everyMarkerThePromptShowsLasts` keeps every
  marker the prompt shows.
- The five cases stay in the eval: on a model that does fill memory for
  them, they grade the gate.
