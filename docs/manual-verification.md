# Manual verification

Flows that no automated test covers, because they need real binaries or a real
browser. Run these by hand before calling a phase done.

## Phase 1 — skeleton

Prerequisites (the dev environment runs without Docker, so these come from your
machine):

- `git`
- `ctags` — **universal-ctags**, not the BSD ctags macOS ships at
  `/usr/bin/ctags`. Install with `brew install universal-ctags` and make sure it
  precedes `/usr/bin` on `PATH`.

Checks:

1. `make dev` starts the backend and Vite; `http://127.0.0.1:5173/` shows the
   shell and `/api/me` returns the dev user through the proxy.
2. Temporarily put a directory containing only BSD `ctags` first on `PATH` and
   run `make run`. It must exit
   1 naming universal-ctags — not start with an empty symbol index.
3. `BACKEND_AUTH_MODE=dev BACKEND_ADDR=0.0.0.0:8080 make run` must refuse to
   start on the address.
4. `make build` produces `bin/rongo`; running it serves the built SPA at
   `http://127.0.0.1:8080/`.

## Phase 4b — routing and clarification

`make dev` (or `scripts/dev.sh`); dev auth logs in automatically, no login form.
UI at `http://127.0.0.1:5173/`.

Checks:

1. Ask a question that several independent modules could answer. A card
   titled "Which one do you mean?" appears with an ochre border and one row per
   candidate (title, summary, what it covers) — the turn does not answer on
   its own. The composer reads "Or ask it more precisely…".
2. Click a candidate. The card collapses to "Chosen: {title}" with a
   hairline border, the chosen row carries a "Chosen" badge, and the answer
   streams below it.
3. Click "N sources in …" under the answer once it is done. In a wide window
   each source stands in the margin beside its claim, in a narrow one they are
   a list under the answer; a Developer answer shows the margin unasked. Click
   a source in the margin: the cited lines unfold under it. "Open the whole
   file" (or a marker in the text): an overlay opens the file out of rongo's
   own checkout, at the commit the answer was written from, with the cited
   lines marked and scrolled into view. Confirm the marked lines say what the
   answer claims; Escape closes it.
4. Reload the page. The thread reloads with the same clarification card
   already collapsed on "Chosen: {title}" — no re-asking, no flash of the
   open card.
5. On that answered turn, click "Explain as Developer" (visible only once
   the turn is done, unclarified, and error-free). Watch the network tab or
   backend log: no retrieval/search call fires, only the re-explain request
   on the stored sources. A new turn appears below with the Developer answer; the
   original Analyst answer stays untouched above it.

## Follow-up suggestions

`make dev`; UI at `http://127.0.0.1:5173/`, against an index with at least one
repository in it.

Checks:

1. Ask a question that answers. After the citations, the trace shows
   "Suggesting follow-ups" and then closes on "Answered for an Analyst in
   N s"; two or three questions appear as rows under the sources row. They
   are never ochre.
2. Click the price in the header (on a phone: Usage in the thread's menu):
   the call table lists a `followups` row on the short-gate model, and the
   turn's total includes it.
3. Click a follow-up. The question is asked as a new turn in the same thread,
   with the same role and language as the answer it came from - even if the
   composer has been switched to another role in the meantime. The language
   cannot be switched at all once the thread has a turn: the select is gone.
   The answer it came from is unchanged, and the follow-ups are now under the
   new answer only.
4. Reload the thread. The follow-ups are back under the last answer and
   nowhere else.
5. Ask in German (Deutsch). The follow-ups are German, spelled the Swiss way
   (ss, never ß), while the Analyst/Developer buttons stay English.
6. Ask something the index has nothing on. The nothing-found answer gets no
   follow-ups, and no `followups` row appears in the usage table.
7. End a turn with a clarification card. No follow-ups beside it, and the
   previous answer's are gone while the card is the newest turn.

## Pasted text

`make dev`; UI at `http://127.0.0.1:5173/`. Steps 1, 2 and 8 need no index
and no model; the rest need an index with at least one repository in it.

Checks:

1. Paste a sentence into the composer. It lands in the textarea as before; no
   chip.
2. Paste a 30-line block (or one line of 2001+ characters). The textarea is
   unchanged; a chip "Pasted text · 30 lines" stands above it. Its chevron
   opens a scrollable mono preview under the chip and rotates down; the ×
   takes the chip away.
3. Send with an empty textarea and one chip. The turn shows the chip only, no
   question prose above it, and the answer streams.
4. Type a sentence and add a chip. The turn shows the sentence as prose and
   the chip folded under it. Reload: the same. Nothing of the paste is on
   screen until the chip is opened.
5. Retry a failed paste turn, "Explain as ..." it, and resume a card on one.
   Every new row groups under the one question, the chip drawn once.
6. Share the thread. The public page shows the chip, folded, with no ×.
7. "Copy as Markdown": the heading is the typed sentence and the paste is a
   fenced block under it. "Copy the question" copies both, the paste last.
8. Paste ~40 KB. The composer refuses it with the ochre notice and keeps the
   draft and the chips it had. Stage a 32 KB paste, then type until the cap
   is crossed and press Ask: the same notice, nothing sent.
