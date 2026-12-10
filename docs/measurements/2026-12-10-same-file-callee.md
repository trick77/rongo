# The walk follows a call into a helper of the same file

**Status: measured 2026-12-10 on the flow corpus, `TestFlowGathered`, two runs,
both arms in one database, gate and reranker on `mimo-v2.6-pro`. Parts level
(31/35 both arms, both runs); reranked arms identical per question. Ships.**

## Why

A live turn: the release check in a project library was a search hit, the
date rule it calls sat in two private helpers of the same file, and the
answer said the logic was "not among the sources". `definers` excluded the
source's whole file from its own references (`WHERE NOT (f.repo = ? AND
f.path = ?)`), so a same-file helper was never a candidate, whatever the
budget. A unit test with ample budget was red on master.

The change excludes only the source's own lines. A sibling the source does
not call stays out: this is not the whole-file reading measured off in
`2026-09-11-arms-after-the-crossing.md` (+18 sources a question, 2 parts lost).

## Corpus

Rebuilt for this run: `/tmp` had been cleared. Same pins
(`2026-09-10-flow-corpus.md`), 13 searched questions: the three follow-ups
from #223 had no frozen expansion and broke `TestFlowGathered` since; frozen
now with `BACKEND_EVAL_EXPAND=missing`, the ten older ones untouched. Absolute
numbers are not comparable with earlier documents (other gate model, three
more questions); the arms are.

## Numbers

| arm | run | parts | questions whole | mean sources |
|---|---|---|---|---|
| walk + crossings, same-file helper (new product) | 1, 2 | 31/35 | 10/13 | 170.9 |
| walk + crossings, no same-file helper (old) | 1, 2 | 31/35 | 9/13 | 168.5 |
| rerank + walk + crossings, same-file helper | 1 | 31/35 | 9/13 | 185.2 |
| rerank + walk + crossings, no same-file helper | 1 | 31/35 | 9/13 | 179.4 |
| rerank + walk + crossings, same-file helper | 2 | 31/35 | 9/13 | 186.8 |
| rerank + walk + crossings, no same-file helper | 2 | 31/35 | 9/13 | 180.7 |

## Reading

- Reranked (what ships): identical parts per question in both runs, +6
  sources a question.
- Without the reranker, one trade: "Where is a customer's address stored"
  1/2 -> 2/2, "What happens when a customer places an order" 5/6 -> 4/6. Same
  shape as the whole-file loss, a far hop squeezed by budget, but one part,
  not two, and paid back elsewhere.
- The flow corpus has no rule hidden in a private helper beside its caller,
  so it cannot show the gain; the unit test does. What this run shows is that
  the extra landings cost nothing measurable.

## Reproducing

```
BACKEND_EVAL_GAP=0 BACKEND_EVAL_LOCATE=0 scripts/run-flow-eval.sh 'TestFlowGathered$'
```
