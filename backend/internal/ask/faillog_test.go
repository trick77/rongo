package ask

import (
	"context"
	"testing"

	"github.com/trick77/rongo/internal/llm"
	"github.com/trick77/rongo/internal/store/storetest"
)

// unreadableModels lists a process model it cannot read.
type unreadableModels struct{ fakeModels }

func (unreadableModels) Models(context.Context, string) ([]ModelRef, error) {
	return []ModelRef{{Path: "workflow/gone.bpmn", SHA: "abc1234"}}, nil
}

// TestPipeline_answersWithoutWhatItCannotReadAndSaysSo: the turn goes on, so
// the line with the thread and the cause is the only trace of what it lacked.
func TestPipeline_answersWithoutWhatItCannotReadAndSaysSo(t *testing.T) {
	db := storetest.Open(t, 4)
	if err := db.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}
	read := captureLog(t)
	p := &Pipeline{router: &Router{db: db}, models: unreadableModels{}}
	ctx := llm.WithThreadID(context.Background(), 42)

	if got := p.describeProjects(ctx, Scope{Known: []string{"shop"}}); got.Structure != "" {
		t.Errorf("Structure = %q from a closed database", got.Structure)
	}
	if got := p.describeProcesses(ctx, []Source{{Repo: "shop", Path: "workflow/gone.bpmn"}}); got != "" {
		t.Errorf("describeProcesses() = %q, want nothing", got)
	}

	records := read()
	for _, msg := range []string{
		"stages unavailable, answering without them",
		"projects unavailable, answering without the structure block",
		"process model unreadable",
	} {
		rec := only(t, records, msg)
		if rec["thread"] != "42" || rec["err"] == nil {
			t.Errorf("%q = %v, want the thread and the cause", msg, rec)
		}
	}
}
