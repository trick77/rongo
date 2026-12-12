package threads

import (
	"testing"

	"github.com/trick77/rongo/internal/ask"
)

func TestSetFeedback_aSecondVerdictReplacesTheFirst(t *testing.T) {
	s, ctx, th, _ := newThreadStore(t)
	answeredTurn(t, s, th, "How?", "Like so.", ask.Citation{Marker: 1, Repo: "r", Path: "a.go", StartLine: 1, EndLine: 2})

	if ok, err := s.SetFeedback(ctx, testSubject, th, 1, ""); err != nil || !ok {
		t.Fatalf("SetFeedback up: ok=%v err=%v", ok, err)
	}
	if ok, err := s.SetFeedback(ctx, testSubject, th, -1, "Name the handler."); err != nil || !ok {
		t.Fatalf("SetFeedback down: ok=%v err=%v", ok, err)
	}

	fb, found, err := s.Feedback(ctx, testSubject, th)
	if err != nil || !found {
		t.Fatalf("Feedback: found=%v err=%v", found, err)
	}
	if fb.Verdict != -1 || fb.Expected != "Name the handler." {
		t.Errorf("feedback = %+v, want the second verdict", fb)
	}
}

func TestSetFeedback_anotherReadersThreadIsNotFound(t *testing.T) {
	s, ctx, th, _ := newThreadStore(t)
	answeredTurn(t, s, th, "How?", "Like so.", ask.Citation{Marker: 1, Repo: "r", Path: "a.go", StartLine: 1, EndLine: 2})

	ok, err := s.SetFeedback(ctx, "bob", th, 1, "")
	if err != nil {
		t.Fatalf("SetFeedback: %v", err)
	}
	if ok {
		t.Error("bob rated anna's thread")
	}
	if _, found, _ := s.Feedback(ctx, "bob", th); found {
		t.Error("bob read anna's feedback")
	}
}

// The verdict covers the turns that were there when it was given; the next
// one moves it along.
func TestSetFeedback_coversTheNewestFinishedAnswer(t *testing.T) {
	s, ctx, th, _ := newThreadStore(t)
	first := answeredTurn(t, s, th, "How?", "Like so.", ask.Citation{Marker: 1, Repo: "r", Path: "a.go", StartLine: 1, EndLine: 2})
	if _, err := s.SetFeedback(ctx, testSubject, th, 1, ""); err != nil {
		t.Fatalf("SetFeedback: %v", err)
	}
	second := answeredTurn(t, s, th, "How?", "Like so.", ask.Citation{Marker: 1, Repo: "r", Path: "a.go", StartLine: 1, EndLine: 2})
	failed, _ := s.AddQuestion(ctx, th, "ba", "en", "And?", 0)
	_ = s.Fail(ctx, failed.ID, "boom")

	fb, _, _ := s.Feedback(ctx, testSubject, th)
	if fb.UpToMessageID != first {
		t.Errorf("up to = %d, want %d — a later turn must not move a verdict nobody re-gave", fb.UpToMessageID, first)
	}

	if _, err := s.SetFeedback(ctx, testSubject, th, 1, ""); err != nil {
		t.Fatalf("SetFeedback: %v", err)
	}
	fb, _, _ = s.Feedback(ctx, testSubject, th)
	if fb.UpToMessageID != second {
		t.Errorf("up to = %d, want %d, the newest finished answer and not the failure after it", fb.UpToMessageID, second)
	}
}

func TestClearFeedback_takesTheVerdictAway(t *testing.T) {
	s, ctx, th, _ := newThreadStore(t)
	answeredTurn(t, s, th, "How?", "Like so.", ask.Citation{Marker: 1, Repo: "r", Path: "a.go", StartLine: 1, EndLine: 2})
	_, _ = s.SetFeedback(ctx, testSubject, th, 1, "")

	if ok, err := s.ClearFeedback(ctx, "bob", th); err != nil || ok {
		t.Fatalf("bob cleared anna's verdict: ok=%v err=%v", ok, err)
	}
	if ok, err := s.ClearFeedback(ctx, testSubject, th); err != nil || !ok {
		t.Fatalf("ClearFeedback: ok=%v err=%v", ok, err)
	}
	if _, found, _ := s.Feedback(ctx, testSubject, th); found {
		t.Error("verdict still there after clearing")
	}
	// Clearing what is not there is the same outcome, not an error.
	if ok, err := s.ClearFeedback(ctx, testSubject, th); err != nil || !ok {
		t.Errorf("second clear: ok=%v err=%v", ok, err)
	}
}

// The table holds the rule: a thumbs down without what was expected is
// refused, and the verdict that was there stays.
func TestSetFeedback_aThumbsDownWithNoTextIsRefused(t *testing.T) {
	s, ctx, th, _ := newThreadStore(t)
	answeredTurn(t, s, th, "How?", "Like so.", ask.Citation{Marker: 1, Repo: "r", Path: "a.go", StartLine: 1, EndLine: 2})
	if _, err := s.SetFeedback(ctx, testSubject, th, 1, ""); err != nil {
		t.Fatalf("SetFeedback up: %v", err)
	}

	if _, err := s.SetFeedback(ctx, testSubject, th, -1, ""); err == nil {
		t.Error("a thumbs down with no text was stored")
	}

	fb, found, _ := s.Feedback(ctx, testSubject, th)
	if !found || fb.Verdict != 1 || fb.Expected != "" {
		t.Errorf("feedback = %+v found=%v, want the thumbs up untouched", fb, found)
	}
}
