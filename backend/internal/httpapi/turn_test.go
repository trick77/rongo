package httpapi

import (
	"context"
	"strings"
	"testing"
)

// TestFinishEmptyAnswerRecordsFailure: a row with an empty answer and no
// error is what an unfinished turn looks like. The share ceiling stops below
// it, and FailOrphaned rewrites it at the next boot — so the browser was told
// "done" about a turn the record later calls failed. Failed now, plainly.
func TestFinishEmptyAnswerRecordsFailure(t *testing.T) {
	deps, st := askDeps(t, &fakeAsker{tokens: []string{" \n"}})

	body := postAsk(t, deps, `{"question":"how is sign-in done?","audience":"ba"}`).Body.String()

	if !strings.Contains(body, "event: error") || strings.Contains(body, "event: done") {
		t.Fatalf("want the turn failed, got:\n%s", body)
	}
	list, err := st.List(context.Background(), testSubject)
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %+v %v", list, err)
	}
	msgs, err := st.Messages(context.Background(), testSubject, list[0].ID)
	if err != nil || len(msgs) != 1 {
		t.Fatalf("messages: %+v %v", msgs, err)
	}
	if msgs[0].Error == "" || msgs[0].Answer != "" {
		t.Errorf("row = %+v, want it recorded as failed", msgs[0])
	}
}
