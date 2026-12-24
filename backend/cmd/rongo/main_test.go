package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/trick77/ship/kit/httpx"
	"github.com/trick77/ship/kit/logging"
	"github.com/trick77/toolkit/llmwire"
	"github.com/trick77/toolkit/llmwire/llmwiretest"

	"github.com/trick77/rongo/internal/config"
	"github.com/trick77/rongo/internal/embed"
	"github.com/trick77/rongo/internal/llm"
	"github.com/trick77/rongo/internal/llm/llmtest"
	"github.com/trick77/rongo/internal/store"
	"github.com/trick77/rongo/internal/store/storetest"
)

// The container healthcheck is what Traefik routes on, and Docker never
// restarts an unhealthy container: it must report readiness, so a process
// that serves but cannot reach its database leaves rotation.
func TestHealthcheck_probesReadiness(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	ready := http.StatusServiceUnavailable
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(ready) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	addr := strings.TrimPrefix(srv.URL, "http://")

	if got := healthcheck(addr); got != 1 {
		t.Errorf("healthcheck with /readyz failing = %d, want 1", got)
	}
	ready = http.StatusOK
	if got := healthcheck(addr); got != 0 {
		t.Errorf("healthcheck with /readyz passing = %d, want 0", got)
	}
}

// The log collector reads every service's lines the same way: one ECS object
// each, the service named, a duration as a number.
func TestSetupLogging_writesECSLines(t *testing.T) {
	prev := slog.Default()
	t.Cleanup(func() { slog.SetDefault(prev) })
	var out bytes.Buffer
	if err := setupLogging(&out, "warn", nil); err != nil {
		t.Fatalf("setupLogging() err = %v", err)
	}

	slog.Info("below the level")
	slog.Warn("answers still streaming were cut short", "limit", 1500*time.Millisecond, logging.Err(errors.New("boom")))

	var line struct {
		Level   string         `json:"log.level"`
		Message string         `json:"message"`
		Service string         `json:"service.name"`
		Err     string         `json:"error.message"`
		Labels  map[string]any `json:"labels"`
	}
	// One line only: a second one would not unmarshal.
	if err := json.Unmarshal(out.Bytes(), &line); err != nil {
		t.Fatalf("not one JSON object: %v\n%s", err, out.String())
	}
	if line.Level != "warn" || line.Service != "rongo" || line.Err != "boom" ||
		line.Message != "answers still streaming were cut short" || line.Labels["limit_ms"] != 1500.0 {
		t.Errorf("line = %+v", line)
	}
}

// The collected lines leave the host: none of the process's own tokens may
// stand in one, in the message or in an attr.
func TestSetupLogging_masksOwnSecrets(t *testing.T) {
	prev := slog.Default()
	t.Cleanup(func() { slog.SetDefault(prev) })
	cfg := config.Config{LogToken: "the log token", AdminToken: "the admin token",
		OIDCClientSecret: "the client secret", SessionKey: []byte("the session key")}
	var out bytes.Buffer
	if err := setupLogging(&out, "", ownSecrets(cfg)); err != nil {
		t.Fatalf("setupLogging() err = %v", err)
	}

	for name, secret := range map[string]string{"LogToken": cfg.LogToken, "AdminToken": cfg.AdminToken,
		"OIDCClientSecret": cfg.OIDCClientSecret, "SessionKey": string(cfg.SessionKey)} {
		out.Reset()
		slog.Info("got "+secret+" here", "answer", "sent "+secret, logging.Err(errors.New("refused "+secret)))
		var line struct {
			Message string         `json:"message"`
			Err     string         `json:"error.message"`
			Labels  map[string]any `json:"labels"`
		}
		if err := json.Unmarshal(out.Bytes(), &line); err != nil {
			t.Fatalf("%s: not one JSON object: %v\n%s", name, err, out.String())
		}
		if line.Message != "got <redacted> here" || line.Labels["answer"] != "sent <redacted>" ||
			line.Err != "refused <redacted>" {
			t.Errorf("%s: line = %+v", name, line)
		}
	}
}

// A bound port logs started, a taken one returns its error and logs none.
func TestServe_logsStartedOnceBound(t *testing.T) {
	prev := slog.Default()
	t.Cleanup(func() { slog.SetDefault(prev) })
	var out bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	taken := httptest.NewServer(nil)
	t.Cleanup(taken.Close)
	// Ended already: a server that binds shuts down at once.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	err := serve(ctx, httpx.NewServer(taken.Listener.Addr().String(), nil), "password")
	if !errors.Is(err, syscall.EADDRINUSE) || out.Len() != 0 {
		t.Errorf("taken port: err = %v, log %q", err, out.String())
	}
	err = serve(ctx, httpx.NewServer("127.0.0.1:0", nil), "password")
	if err != nil || !strings.Contains(out.String(), "msg=started addr=127.0.0.1:0 auth_mode=password") {
		t.Errorf("free port: err = %v, log %q", err, out.String())
	}
}

// kit's OIDC defaults are not rongo's:its transient cookies must carry the
// app prefix, or a sibling app on the parent domain overwrites a half-finished
// login, and the scopes must not ask for groups, which an Authelia client
// without that scope refuses outright.
func TestOIDCConfig_keepsRongosCookiesAndScopes(t *testing.T) {
	got := oidcConfig(config.Config{OIDCIssuer: "https://auth.example", OIDCClientID: "rongo",
		OIDCClientSecret: "s", OIDCRedirectURL: "https://rongo.example/api/auth/callback", CookieSecure: true})

	if got.CookiePrefix != "rongo_" {
		t.Errorf("CookiePrefix = %q, want rongo_", got.CookiePrefix)
	}
	if strings.Join(got.Scopes, " ") != "openid profile email" {
		t.Errorf("Scopes = %v, want openid profile email", got.Scopes)
	}
	if !got.Secure || got.Group != "" || got.Issuer != "https://auth.example" || got.ClientID != "rongo" ||
		got.ClientSecret != "s" || got.RedirectURL != "https://rongo.example/api/auth/callback" {
		t.Errorf("config = %+v, want the environment's values, Secure, no login group", got)
	}
}

// The hosts are llmwire's profiles' and the keys are llmwire's to read from
// the environment; what main owns is refusing to boot, with the variable
// named, when a key is missing. The chat lanes run on synthetic models; the
// embedder is a constant of the build and reads the real environment.
func TestNewModelClients_namesTheMissingVariable(t *testing.T) {
	srv := llmwiretest.NewServer(t)
	cfg := config.Config{LLMModel: llmtest.Answer, LLMGateModel: llmtest.Answer}
	chat := llm.Config{Registry: llmtest.Registry(), Lookup: srv.Lookup}
	ep, err := llmwire.Default().LookupEmbedding(embed.Model)
	if err != nil {
		t.Fatal(err)
	}
	embedKey := ep.APIKeyEnv()

	t.Setenv(embedKey, "x")
	if _, _, err := newModelClients(cfg, chat); err != nil {
		t.Fatalf("both keys set: %v", err)
	}

	t.Setenv(embedKey, "")
	_, _, err = newModelClients(cfg, chat)
	var me *llmwire.MissingEnvError
	if !errors.As(err, &me) || me.Var != embedKey {
		t.Fatalf("got %v, want a MissingEnvError naming %s", err, embedKey)
	}
}

// BACKEND_LLM_REASONING reaches the answer lane, and a level the answer
// model's profile does not list stops the boot naming the accepted ones.
func TestNewModelClients_checksTheAnswerReasoningLevel(t *testing.T) {
	srv := llmwiretest.NewServer(t)
	chat := llm.Config{Registry: llmtest.Registry(), Lookup: srv.Lookup}
	ep, err := llmwire.Default().LookupEmbedding(embed.Model)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(ep.APIKeyEnv(), "x")

	cfg := config.Config{LLMModel: llmtest.Answer, LLMGateModel: llmtest.Answer, LLMReasoning: "high"}
	if _, _, err := newModelClients(cfg, chat); err != nil {
		t.Fatalf("an accepted level: %v", err)
	}

	cfg.LLMReasoning = "ultra"
	_, _, err = newModelClients(cfg, chat)
	if err == nil || !strings.Contains(err.Error(), "BACKEND_LLM_REASONING") || !strings.Contains(err.Error(), "none, low, medium, high") {
		t.Fatalf("err = %v, want a refusal naming BACKEND_LLM_REASONING and the accepted levels", err)
	}
}

// The vec0 table is created at embed.Model's width, and a file created at
// another width is refused rather than written into.
func TestMigrateForModel_refusesAFileBuiltForAnotherWidth(t *testing.T) {
	fresh, err := store.Open(filepath.Join(t.TempDir(), "fresh.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	if err := migrateForModel(fresh); err != nil {
		t.Fatalf("a fresh file: %v", err)
	}
	if built, _ := store.BuiltDim(fresh); built != embed.Dim() {
		t.Fatalf("built %d, want %d", built, embed.Dim())
	}

	other := storetest.Open(t, embed.Dim()+1)
	err = migrateForModel(other)
	if err == nil || !strings.Contains(err.Error(), embed.Model) {
		t.Fatalf("got %v, want a refusal naming the model", err)
	}
}
