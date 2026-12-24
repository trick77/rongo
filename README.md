![Rongo](rongo-wide.jpg)

Turns a codebase into something the rest of the company can ask. Plain-language
questions, answers in domain terms, a diagram where the shape is the point.

Rongo is a web app. It runs on a server, clones the repositories you list,
indexes them, and answers questions about them in a browser. No install, no
checkout, no terminal, no coding agent: the people who have to know what the
software does ask in their own words, and the answer comes back in theirs. The
name comes from Rongorongo, the Easter Island script that nobody has deciphered.

![A question answered in the Analyst voice, with the flowchart it produced and
the places the answer was read from](rongo-app.png)

## What a reader gets

**An answer, not a search result.** Ask why an order can be cancelled twice, or
what happens to a customer record on close, and Rongo reads the code that matched
and explains the mechanism.

**A diagram where the shape is the answer.** A process worth following step by step
comes back as a flowchart, an exchange between services as a sequence diagram, a
set of states as a state machine, a data model as an entity diagram, and which
event feeds which topic as a mapping.

**Somewhere to look.** Every claim shows where it was read, and one click opens
that file inside Rongo, at the state it was indexed at.

**A question back, when the question could mean several things.** Rongo asks which
product or which reading was meant instead of answering the wrong one, and when a
question spans more of the estate than one answer can carry, it asks which
repositories to narrow to.

**Your language.** A thread is answered in the language its first question was
asked in.

**A link to send on.** Any thread can be shared as a read-only page, frozen where
you shared it, and revoked later.

Developers can switch a thread to the Developer voice, which explains how the code
does it and shows the code inline.

## How it works

One Go binary, one SQLite file (FTS5 for text, sqlite-vec for embeddings), React UI
embedded in the binary. Symbols come from universal-ctags, checkouts from git. Chat goes to the models named by `BACKEND_LLM_MODEL` and
`BACKEND_LLM_GATE_MODEL` (both required, no default), embeddings to `text-embedding-3-small`;
hosts, keys and an optional LiteLLM gateway in front are llmwire's variables,
see `.env.example`.

Projects are listed in `repos.yaml`, each holding the repositories it is built
from; a library several products share is declared once under `libraries:`,
named with `uses:` from any of them, and searched as part of each. Credentials
never live in that file, they come from `BACKEND_*` environment variables, one
per forge host. Any git remote works: GitHub and Bitbucket Data Center are the
ones exercised, over https with a token or over ssh with a mounted key.

## Running it

This part is for whoever sets it up. Everybody else gets a link and their usual
company login.

`make dev` runs it locally with hot reload. Needs Go, Node.js, `git` and
universal-ctags (the BSD ctags macOS ships doesn't work and Rongo says so at
startup).

`compose.yaml` runs it in production behind a TLS-terminating reverse proxy with
OIDC login, which is how the rest of the company gets in. The comment at the top of
that file covers the first run. Without an identity provider,
`BACKEND_AUTH_MODE=password` signs one admin in through a login form; the
password is stored as a bcrypt hash made with `rongo -hash-password`, see
`.env.example`. Either way the session is a signed cookie under
`BACKEND_SESSION_SECRET`: nothing is stored server-side, and rotating the
secret signs everyone out. Logs are one ECS JSON object per line on stderr
(text on a terminal outside a container); successful requests show at
`BACKEND_LOG_LEVEL=debug`.

Everything from info up is also kept in the database for 14 days (about
50,000 records at most), credentials masked, and served by `GET /api/logs` to
the bearer of `BACKEND_LOG_TOKEN`, which opens nothing else but one thread at a
time (below). No session reads either path, not even an admin's: behind an
authenticating proxy both have to skip its login for the bearer to arrive,
and there `X-Forwarded-User` is whatever the client sent.

```sh
curl -H "Authorization: Bearer $RONGO_LOG_TOKEN" 'https://rongo.example.com/api/logs?level=warn&q=clone'
```

The answer is `{records: [{id, at, level, msg, attrs}], more}`, newest first;
`before=<id>` pages back. `after=<id>` turns it around, oldest first: page
forward from the last id seen until `more` is false to follow the log.
`limit` is 200 by default and at most 500; `level` is `info`, `warn` or
`error`, that level and above; `q` matches the message or any attr value.

The same token reads one thread in full by its address, for diagnosing a
thread a reader rated: `GET /api/logs/threads/<id>`, where `<id>` is the last
segment of the thread's URL `/thread/<id>`. No session reads it, not even an
admin's.

```sh
curl -H "Authorization: Bearer $RONGO_LOG_TOKEN" https://rongo.example.com/api/logs/threads/<id>
```

The answer is `{thread, messages, feedback, logs}`: the questions and answers
verbatim, the reader's verdict with what they expected (`null` when none),
and the thread's newest 500 log records, oldest first, `more` when older ones
were left out. `scripts/thread.sh <thread-url>` wraps it, with `RONGO_URL`
(the instance's origin; the token goes nowhere else) beside `RONGO_LOG_TOKEN`.

## Development

```
make hooks       # once per clone: ship's pre-push gate
make check       # the whole gate CI runs (ship, configured in ship.yaml)
make test        # Go tests
make fe-test     # typecheck and frontend tests
make build       # bin/rongo with the UI embedded
```

Design decisions and invariants: [`AGENTS.md`](AGENTS.md). The measurements behind
them: [`docs/measurements/`](docs/measurements). Checks that need a real browser:
[`docs/manual-verification.md`](docs/manual-verification.md).
