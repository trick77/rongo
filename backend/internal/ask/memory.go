package ask

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/trick77/rongo/internal/llm"
	"github.com/trick77/rongo/internal/memory"
)

// IntentMemory is the understanding's intent for a question that is only a
// standing instruction: "never show me flowcharts again", nothing asked.
const IntentMemory = "memory"

// propose offers the directive the understanding read, if any, through the
// caller's OnProposal: rongo never keeps a rule on its own, the reader says
// Remember or No on the card under the turn. The pipeline has no reader and
// no store, the handler has both. Ids are resolved against the reader's
// rules on the context; what is left once the strays go may be nothing.
// Reports whether something was offered: memory off, no directive, nothing
// left, no caller to offer it (a "No" asked again, a resume) all say false.
//
// alone is a turn that was only the instruction. An offer that could not be
// stored is never the QUESTION's failure: it leaves a trace line and the
// question runs on. A turn that was only the offer has nothing else to
// deliver, so Run fails it.
func (p *Pipeline) propose(ctx context.Context, u Understanding, ev Events, alone bool) (memory.Proposal, bool, error) {
	h := memory.From(ctx)
	if h == nil || ev.OnProposal == nil || u.Directive().Empty() {
		return memory.Proposal{}, false, nil
	}
	prop := memory.Propose(u.Directive(), h.Rows())
	if prop.Empty() {
		return memory.Proposal{}, false, nil
	}
	prop.Marker, prop.Alone = u.MemoryMarker, alone
	ev.status("proposing")
	prop, err := ev.OnProposal(prop)
	if err != nil {
		ev.detail("proposing", map[string]any{"refused": "failed"})
		return memory.Proposal{}, false, fmt.Errorf("offer the instruction: %w", err)
	}
	slog.Info("instruction offered", "thread", llm.ThreadID(ctx), "memory", prop.Text, "marker", prop.Marker,
		"scope", prop.Scope, "replaces", len(prop.Replaces), "removes", len(prop.Removes))
	ev.detail("proposing", proposingDetail(prop))
	return prop, true, nil
}

// proposingDetail is what the step found: the rule offered, what it would
// replace, what the reader asked to forget. marker is the reader's word the
// rule was read off: the one thing that says why it was offered.
func proposingDetail(p memory.Proposal) map[string]any {
	d := map[string]any{}
	if p.Text != "" {
		d["memory"] = p.Text
		d["marker"] = p.Marker
		if p.Scope != "" {
			d["scope"] = p.Scope
		}
		if p.ScopeDropped != "" {
			d["scope_dropped"] = p.ScopeDropped
		}
	}
	if len(p.Replaced) > 0 {
		d["replaced"] = p.Replaced
	}
	if len(p.Removed) > 0 {
		d["removed"] = p.Removed
	}
	return d
}

// memoryText is the fixed wording of a turn that was only an instruction,
// per language. Templated like nothingFound: no sources, so never a model
// call. The rule itself is quoted in English, the language it is kept in.
// German is written Swiss by hand.
type memoryText struct {
	keep, forget, replaces, removes, scoped, scopeDropped, full string
}

var memoryTexts = map[Language]memoryText{
	LanguageEN: {
		keep:         "Should I remember \"%s\" for every answer from now on?",
		forget:       "Should I forget %s?",
		replaces:     "It would replace %s.",
		removes:      "And forget %s.",
		scoped:       "It would apply to %s.",
		scopeDropped: "No project or repository called \"%s\" is indexed, so it would apply everywhere.",
		full:         "Memory is full: %d instructions are saved. Delete one on the Memory page to add this one.",
	},
	LanguageDE: {
		keep:         "Soll ich mir \"%s\" für jede weitere Antwort merken?",
		forget:       "Soll ich %s vergessen?",
		replaces:     "Das ersetzt %s.",
		removes:      "Und vergisst %s.",
		scoped:       "Es gilt für %s.",
		scopeDropped: "Kein Projekt oder Repository namens \"%s\" ist indexiert, deshalb gälte es überall.",
		full:         "Das Memory ist voll: %d Anweisungen sind gespeichert. Lösche eine auf der Seite Memory, um diese hinzuzufügen.",
	},
	LanguageFR: {
		keep:         "Dois-je retenir \"%s\" pour chaque réponse à partir de maintenant ?",
		forget:       "Dois-je oublier %s ?",
		replaces:     "Cela remplacerait %s.",
		removes:      "Et oublierait %s.",
		scoped:       "Cela s'appliquerait à %s.",
		scopeDropped: "Aucun projet ou dépôt nommé \"%s\" n'est indexé, donc cela s'appliquerait partout.",
		full:         "La mémoire est pleine : %d instructions sont enregistrées. Supprimez-en une sur la page Memory pour ajouter celle-ci.",
	},
	LanguageIT: {
		keep:         "Devo ricordare \"%s\" per ogni risposta da ora in poi?",
		forget:       "Devo dimenticare %s?",
		replaces:     "Sostituirebbe %s.",
		removes:      "E dimenticherebbe %s.",
		scoped:       "Varrebbe per %s.",
		scopeDropped: "Nessun progetto o repository chiamato \"%s\" è indicizzato, quindi varrebbe ovunque.",
		full:         "La memoria è piena: sono salvate %d istruzioni. Eliminane una nella pagina Memory per aggiungere questa.",
	},
}

// ProposalAnswer is the answer of a turn that was only an instruction: the
// question the card under it asks, in words. The card is where it is
// decided; the answer is what a reload, a copy and a share still read, so it
// never points at a card that is gone once decided and never on a link.
func ProposalAnswer(lang Language, p memory.Proposal) string {
	t := memoryTexts[ParseLanguage(string(lang))]
	var parts []string
	if p.Text != "" {
		parts = append(parts, fmt.Sprintf(t.keep, unstopped(p.Text)))
		if p.Scope != "" {
			parts = append(parts, fmt.Sprintf(t.scoped, p.Scope))
		}
		if p.ScopeDropped != "" {
			parts = append(parts, fmt.Sprintf(t.scopeDropped, p.ScopeDropped))
		}
		if len(p.Replaced) > 0 {
			parts = append(parts, fmt.Sprintf(t.replaces, quoted(p.Replaced)))
		}
		if len(p.Removed) > 0 {
			parts = append(parts, fmt.Sprintf(t.removes, quoted(p.Removed)))
		}
	} else {
		parts = append(parts, fmt.Sprintf(t.forget, quoted(append(append([]string{}, p.Replaced...), p.Removed...))))
	}
	return strings.Join(parts, " ")
}

// MemoryFull is the refusal of Remember on a memory that holds MaxRows.
func MemoryFull(lang Language) string {
	return fmt.Sprintf(memoryTexts[ParseLanguage(string(lang))].full, memory.MaxRows)
}

// quoted wraps each text in plain double quotes. Not %q: a rule holding a
// quote of its own ("do not mention \"x\"") would show the reader Go escapes.
func quoted(texts []string) string {
	q := make([]string, len(texts))
	for i, t := range texts {
		q[i] = "\"" + unstopped(t) + "\""
	}
	return strings.Join(q, ", ")
}

// unstopped drops a rule's own full stop before it is quoted inside a
// sentence that ends with one: "Noted: "Never draw flowcharts."." is two.
func unstopped(text string) string {
	return strings.TrimRight(strings.TrimSpace(text), ".")
}

// answerProposal ends a turn that was only an instruction: no search, no
// routing, no model call. The scope carries the intent so the record knows
// the turn for what it was — a follow-up skips it as an antecedent, a
// re-explain refuses it like any turn without sources, the page labels the
// attempt after a "No" an answer.
func answerProposal(lang Language, p memory.Proposal) Answer {
	return Answer{
		Text:  ProposalAnswer(lang, p),
		Scope: Scope{Intent: IntentMemory},
	}
}
