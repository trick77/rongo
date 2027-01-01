package ask

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/trick77/toolkit/llmwire"
	"github.com/trick77/toolkit/llmwire/llmwiretest"

	"github.com/trick77/rongo/internal/config"
	"github.com/trick77/rongo/internal/llm"
)

// The default call timeout must let the answer call write its whole cap at
// the slowest stream rate rongo plans for. The cap on the wire is the answer
// plus the reasoning allowance llmwire adds for the model, so this is checked
// against what each shipped model is actually sent, not against
// answerMaxTokens alone: a profile with a larger allowance must fail here, not
// cut an answer off in production.
func TestAnswerCap_fitsTheDefaultTimeoutOnEveryModel(t *testing.T) {
	reg := llmwire.Default()
	gates := reg.ChatModels(llmwire.Needs{Tools: true})
	if len(gates) == 0 {
		t.Fatal("no chat model with tools to stand in for the gate lane")
	}
	budget := int(config.DefaultLLMTimeout / time.Second * config.SlowestStreamTokensPerSecond)
	answers := reg.ChatModels(llmwire.Needs{Streaming: true})
	if len(answers) == 0 {
		t.Fatal("no streaming chat model")
	}
	for _, model := range answers {
		t.Run(model, func(t *testing.T) {
			srv := llmwiretest.NewServer(t)
			c, err := llm.NewClient(llm.Config{BaseURL: srv.URL, APIKey: "k", Answer: model, Gate: gates[0]}, srv.Server.Client())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := c.Stream(context.Background(), []llm.Message{{Role: "user", Content: "x"}}, func(string) {},
				llm.WithMaxAnswerTokens(answerMaxTokens), llm.WithStep("answer")); err != nil {
				t.Fatal(err)
			}
			sent, ok := srv.Last().MaxTokens()
			if !ok {
				t.Fatal("the answer call carried no cap")
			}
			if sent > budget {
				t.Errorf("cap on the wire = %d tokens, but %v at %d tok/s writes only %d",
					sent, config.DefaultLLMTimeout, config.SlowestStreamTokensPerSecond, budget)
			}
		})
	}
}

// On every shipped model the unpinned answer call sends exactly what an
// answer call with no knob sends. Balanced only where that no-knob cap, as
// llmwire plans it, would not stream inside config.DefaultLLMTimeout, and the
// model's lowest level only where Balanced's would not either.
func TestAnswerReasoning_isNoKnobUnlessItOutrunsTheDefaultTimeout(t *testing.T) {
	reg := llmwire.Default()
	gate := reg.ChatModels(llmwire.Needs{Tools: true})[0]
	budget := int(config.DefaultLLMTimeout / time.Second * config.SlowestStreamTokensPerSecond)
	for _, model := range reg.ChatModels(llmwire.Needs{Streaming: true}) {
		t.Run(model, func(t *testing.T) {
			srv := llmwiretest.NewServer(t)
			wire := llmwire.New(llmwire.Config{BaseURL: srv.URL, APIKey: "k", HTTPClient: srv.Server.Client()})
			n := answerMaxTokens
			s, _, err := wire.ChatStream(context.Background(), llmwire.ChatRequest{Model: model,
				Messages: []llmwire.Message{llmwire.User("x")}, MaxAnswerTokens: &n})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Collect(func(string) {}); err != nil {
				t.Fatal(err)
			}
			_ = s.Close()
			noKnob := srv.Last()
			noKnobCap, _ := noKnob.MaxTokens()

			c, err := llm.NewClient(llm.Config{BaseURL: srv.URL, APIKey: "k", Answer: model, Gate: gate}, srv.Server.Client())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := c.Stream(context.Background(), []llm.Message{{Role: "user", Content: "x"}}, func(string) {},
				llm.WithMaxAnswerTokens(answerMaxTokens), llm.WithStep("answer")); err != nil {
				t.Fatal(err)
			}
			sent := srv.Last()
			if noKnobCap <= budget {
				if !reflect.DeepEqual(sent.Body, noKnob.Body) {
					t.Errorf("no-knob cap %d fits %d, want the no-knob body\n got %v\nwant %v", noKnobCap, budget, sent.Body, noKnob.Body)
				}
				return
			}
			p, err := reg.Lookup(model)
			if err != nil {
				t.Fatal(err)
			}
			want := p.Reasoning.Balanced
			if answerMaxTokens+p.Reasoning.Overhead[want] > budget {
				want = p.Reasoning.EffortValues[0]
			}
			if got := sent.Reasoning(); got == "" || got != want {
				t.Errorf("no-knob cap %d outruns %d: reasoning = %q, want %q", noKnobCap, budget, got, want)
			}
			if got, _ := sent.MaxTokens(); got > budget {
				t.Errorf("%s cap = %d, still past %d", want, got, budget)
			}
			t.Logf("no-knob cap %d outruns %d: sends %s", noKnobCap, budget, want)
		})
	}
}
