// Package config loads rongo's runtime configuration from environment
// variables. Every setting is BACKEND_*; secrets come from the environment only.
package config

import (
	"fmt"
	"math"
	"net"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/trick77/ship/kit/env"
	"golang.org/x/crypto/bcrypt"
)

// AuthMode selects how rongo identifies a caller.
type AuthMode string

const (
	// AuthModeDev auto-logs in a fixed admin. Loopback addresses only.
	AuthModeDev AuthMode = "dev"
	// AuthModeToken gates every request on a shared bearer token.
	AuthModeToken AuthMode = "token"
	// AuthModePassword signs one admin in through a login form: the account
	// is BACKEND_ADMIN_USER, the password is checked against the bcrypt hash
	// in BACKEND_ADMIN_PASSWORD_HASH, and a session cookie carries the rest.
	AuthModePassword AuthMode = "password"
	// AuthModeOIDC is the production mode. The seam exists in phase 1; the
	// implementation lands later.
	AuthModeOIDC AuthMode = "oidc"
	// AuthModeProxy trusts X-Forwarded-User from an authenticating reverse
	// proxy in front of the process (an oauth-proxy sidecar, for one).
	// Loopback addresses only: the header is the whole credential.
	AuthModeProxy AuthMode = "proxy"
)

// Config holds all runtime settings.
type Config struct {
	Addr     string // HTTP listen address
	DBPath   string // path to the single SQLite file
	RepoRoot string // where rongo clones the repositories it indexes
	// ReposFile is the path to the repository list. Its entries carry no
	// secrets: tokens are named by token_env and read from the environment,
	// because that file ends up in a repository or a ticket eventually.
	ReposFile string
	// IndexMaxFileBytes is the ceiling above which a file is skipped WHOLE
	// rather than truncated: half a file produces confidently wrong answers
	// about the other half.
	IndexMaxFileBytes int
	// IndexMaxDataFileBytes is the ceiling for json and xml only: above it a
	// file is an export, a fixture or a translation, not configuration, and
	// its bulk outranks the real answer for every value it holds. Manifests
	// (pom.xml, package.json, project.json, ...) are exempt: the repository's
	// structure is read from them. BACKEND_INDEX_MAX_DATA_FILE_BYTES.
	IndexMaxDataFileBytes int
	// IndexMaxSchemaFileBytes is the ceiling for xsd and wsdl: a schema is a
	// hand-written contract, so it is not held to the data ceiling. Above it
	// sits a code table. BACKEND_INDEX_MAX_SCHEMA_FILE_BYTES.
	IndexMaxSchemaFileBytes int
	// HistoryDepth is how many first-parent commits a full index records
	// for the commit lane. BACKEND_HISTORY_DEPTH.
	HistoryDepth int
	// IndexEnabled switches the whole indexing side off, for a deployment that
	// only serves the UI. It defaults to ON. The embedding endpoint is
	// mandatory either way: the query side of every answer embeds the
	// question, and an indexer that cannot embed produces a repository list
	// that looks configured and an index that stays empty.
	IndexEnabled bool
	// IndexComments keeps whole-line comments in the text that is embedded and
	// full-text indexed. Setting BACKEND_INDEX_COMMENTS=0 leaves only code in
	// the search lanes; the source itself is stored untouched either way, so a
	// citation always quotes the real file.
	//
	// Changing this changes every chunk's content hash, so flipping it costs a
	// full re-embed of the corpus. That is intended: reusing vectors computed
	// with comments under a setting that excludes them would be silently wrong.
	IndexComments bool
	// IndexExclude lists repo-relative path globs whose files are recorded as
	// skipped ("excluded") instead of embedded: content written for reading,
	// not for the corpus — design documents, plans, mock-ups — that is stale
	// or wrong as an answer to how the code works. "**" spans directories;
	// patterns are anchored at the repository root. BACKEND_INDEX_EXCLUDE,
	// comma-separated; unset or empty is the default, "none" excludes nothing.
	// Already-indexed matches are swept at the next start; removing a pattern
	// requests a full re-index there of every repository it had excluded
	// files in. A repository adds its own in repos.yaml (`index:`).
	IndexExclude []string
	// GitSSHKey and GitSSHKnownHosts are the private key and host-key file git
	// uses for an ssh remote. Both or neither: the container has no home
	// directory to fall back on, and a bare host that leaves them unset keeps
	// its own agent and ~/.ssh. BACKEND_GIT_SSH_KEY, BACKEND_GIT_SSH_KNOWN_HOSTS.
	GitSSHKey        string
	GitSSHKnownHosts string
	// GitCAFile is a PEM bundle git trusts for https remotes in place of the
	// system store, for a forge behind an internal CA. BACKEND_GIT_CA_FILE.
	GitCAFile string
	// ModuleMinChunks and ModuleMaxChunks are the module cut: below the first a
	// directory is folded into its parent, above the second it is split again.
	// Calibrated against the real corpus and recorded in the measurement
	// document — the defaults here are a starting point, not a finding.
	ModuleMinChunks int
	ModuleMaxChunks int
	// RouteMargin is how far the leading candidate must be ahead before a
	// turn answers without asking. The phase 4b routing measurement
	// (docs/measurements/2026-08-18-routing.md) swept this value and found
	// that LOWER margins score better on its accuracy table — but only
	// because asking less scores better on a catalogue that is 80% "do not
	// ask", and the best-scoring value (0.10) would optimise the router
	// towards switching itself off. The default stays at 0.25 despite the
	// sweep, pending a fix to the candidate layer (phase 4c). The number to
	// beat is 0.803: a router that never asks anything at all.
	RouteMargin float64
	// No model endpoint is here: hosts and keys are llmwire's, carried by
	// each model's profile and the LLMWIRE_* variables llmwire reads itself
	// when internal/llm builds its client, so a missing key is a boot error
	// there. What a deployment may choose is the MODEL, by llmwire profile
	// id: LLMModel answers, LLMGateModel is the lane whose output is an id
	// or a label (routing, follow-ups, titles). Both required: rongo has no
	// model of its own. Checked against llmwire's registry in main, not here:
	// config stays a stdlib-only leaf.
	LLMModel     string
	LLMGateModel string
	// The call policy: what a pinned gate call sends as temperature (nil =
	// none), and how long one call may take. Gate reasoning is not here: a
	// gate call states its intent and llmwire renders it for the model.
	// Malformed values fail the boot: a typo here changes every routing
	// decision, and is not a tunable that may quietly fall back.
	LLMGateTemperature *float64
	LLMTimeout         time.Duration
	// LLMReasoning pins the answer lane's reasoning effort level; empty sends
	// none (the model's default), or Balanced where no knob would outrun
	// LLMTimeout and Balanced is shorter. Checked against the answer model's
	// profile in llm.NewClient, not here: config stays a stdlib-only leaf.
	LLMReasoning string
	// GatherMaxHops and GatherTokenBudget bound the reference walk. Without
	// them one question walks the corpus.
	// LocateRounds is how many times the locate loop may look again after the
	// walk; 0 switches it off. See ask.Gatherer.WithLocateLoop.
	LocateRounds      int
	GatherMaxHops     int
	GatherTokenBudget int
	// TurnMaxTokens is the most one turn may spend across its model and
	// embedding calls. A tripwire, not a budget: turns measure 24–37k, the
	// heaviest on record 83k, and the default sits three times above that so
	// normal operation never meets it. Zero turns it off.
	TurnMaxTokens int
	// Memory keeps each reader's standing instructions ("never show me
	// flowcharts") across threads and writes them into every answer prompt.
	// Off, the understanding step asks for none and the page says so.
	Memory bool
	// No embedding model here: it is embed.Model, a constant of the build,
	// and its width embed.Dim comes from the llmwire profile. Its host is the
	// profile's and its key, LLMWIRE_OPENAI_API_KEY, is read by llmwire the
	// same way as the chat one.
	AuthMode   AuthMode
	AdminToken string // required when AuthMode is token
	// The password block, both required when AuthMode is password. The hash
	// is bcrypt, produced by `rongo -hash-password`; the plaintext is never
	// read from the environment.
	AdminUser         string
	AdminPasswordHash string
	LogLevel          string
	// LogToken is the bearer that reads the server log (GET /api/logs) and,
	// by its address, one thread in full: questions, answers, feedback
	// (GET /api/logs/threads/{id}). Nothing else, in every auth mode: a coding
	// agent reading the remote instance gets no session and no write. No
	// session reads either, not even an admin's. Empty means nobody does.
	LogToken string
	// The OIDC block, all required when AuthMode is oidc. The issuer carries no
	// path and no trailing slash for Authelia (https://auth.example.com);
	// anything else fails discovery.
	OIDCIssuer       string
	OIDCClientID     string
	OIDCClientSecret string
	OIDCRedirectURL  string
	// OIDCAdminGroup is the group whose members are admins. Empty means no
	// group check: everyone the provider let through is an admin, which is the
	// truthful default while the only real gate is Authelia's
	// authorization_policy.
	OIDCAdminGroup string
	// ProxyAdminGroup is OIDCAdminGroup for proxy mode, read from the
	// proxy's X-Forwarded-Groups header. Empty means every forwarded user
	// is an admin; set outside proxy mode it is refused.
	ProxyAdminGroup string
	// CookieSecure marks the session and nonce cookies Secure. In oidc mode
	// it is always true, and an http OIDCRedirectURL is refused: behind a
	// TLS-terminating proxy the process only ever sees plain HTTP, and the
	// redirect URL is the one setting that has to name the external origin
	// anyway. Password mode has
	// no such URL, so it reads BACKEND_COOKIE_SECURE, default true, and only
	// a loopback listener may switch it off. Set in any other mode, it is
	// refused: there it would look active and change nothing.
	CookieSecure bool
	// SessionKey signs kit's session cookie: BACKEND_SESSION_SECRET, required
	// in password and oidc mode (the modes that issue one) and refused
	// elsewhere. Rotating it signs everyone out; a generated one would do
	// that on every restart.
	SessionKey []byte
}

// minSessionSecret is the shortest BACKEND_SESSION_SECRET accepted, kit's
// floor for the HMAC key.
const minSessionSecret = 32

// minLogToken is the shortest BACKEND_LOG_TOKEN accepted: from the internet
// it reads the server log and, by its address, any one thread in full
// (questions, answers, feedback), so it gets the session secret's floor.
const minLogToken = 32

// DefaultLLMTimeout bounds one model call, body included. The answer call is
// the longest: it streams its whole cap, which is ask's 16384-token answer
// budget plus the reasoning allowance llmwire adds for the model (1024 where
// unmeasured), 17408 tokens. At SlowestStreamTokensPerSecond that is 870
// seconds, 14.5 minutes, so 15 minutes lets a slow endpoint finish. 15 minutes
// is a hard cap, never raised: an unpinned answer whose no-knob cap would not
// fit (8192 on mimo-v2.6-flash, 24576 tokens, 20.5 minutes) sends Balanced,
// whose allowance is the level's, and Minimal where that does not fit either
// (5632 on glm-5.3-flash, 22016 tokens). The bound is the configured timeout's
// (BACKEND_LLM_TIMEOUT), this one where unset.
// ask's TestAnswerCap_fitsTheDefaultTimeoutOnEveryModel checks the sum
// against every shipped model's actual cap; raising the answer budget or a
// profile's allowance past it fails there.
const DefaultLLMTimeout = 15 * time.Minute

// SlowestStreamTokensPerSecond is the output rate the default timeout is
// sized for: a slow model under load. A deployment slower than this sets
// BACKEND_LLM_TIMEOUT.
const SlowestStreamTokensPerSecond = 20

// retiredEnv are variables a deployment may still carry that no longer do
// anything. Set, they refuse the boot: a setting that looks active and is
// ignored is the failure rongo refuses everywhere else.
var retiredEnv = []string{"BACKEND_LLM_GATE_REASONING"}

// Load reads and validates the environment with kit's reader: every malformed
// setting is reported, in order, rather than starting a half-configured
// server. A value that does not parse is a fault, never silently its default:
// BACKEND_MEMORY=disabled leaving memory on and BACKEND_ROUTE_MARGIN=0 routing
// at 0.25 would each look right in the environment and wrong in every
// decision, the same reason an invalid repos.yaml refuses to boot.
func Load() (Config, error) {
	r := env.New(os.Getenv)
	// Read in every mode so a malformed value is refused in every mode, and
	// kept only where it means something: password mode, below.
	cookieSecure := r.Bool("BACKEND_COOKIE_SECURE", true)
	sessionSecret := r.String("BACKEND_SESSION_SECRET", "")
	cfg := Config{
		Addr:      r.String("BACKEND_ADDR", "127.0.0.1:8080"),
		DBPath:    r.String("BACKEND_DB_PATH", "./data/rongo.db"),
		RepoRoot:  r.String("BACKEND_REPO_ROOT", "./repos"),
		ReposFile: r.String("BACKEND_REPOS_FILE", "./repos.yaml"),
		// 500 commits: a year of a busy repository, bounded for a monorepo's
		// first run. A "what changed" question looks back a year at most.
		HistoryDepth:     positive(r, "BACKEND_HISTORY_DEPTH", 500),
		IndexEnabled:     r.Bool("BACKEND_INDEX_ENABLED", true),
		IndexComments:    r.Bool("BACKEND_INDEX_COMMENTS", true),
		GitSSHKey:        r.String("BACKEND_GIT_SSH_KEY", ""),
		GitSSHKnownHosts: r.String("BACKEND_GIT_SSH_KNOWN_HOSTS", ""),
		GitCAFile:        r.String("BACKEND_GIT_CA_FILE", ""),
		ModuleMinChunks:  positive(r, "BACKEND_MODULE_MIN_CHUNKS", 8),
		ModuleMaxChunks:  positive(r, "BACKEND_MODULE_MAX_CHUNKS", 150),
		RouteMargin:      positiveFloat(r, "BACKEND_ROUTE_MARGIN", 0.25),
		// The locate loop, on at three rounds: look, narrow, confirm. opencode
		// answered the flagship in 38 calls; one round of six never had room
		// to read what its grep showed. 0 switches it off, and more than
		// three is capped.
		LocateRounds:      positiveOrOff(r, "BACKEND_LOCATE_ROUNDS", 3),
		GatherMaxHops:     positive(r, "BACKEND_GATHER_MAX_HOPS", 2),
		GatherTokenBudget: positive(r, "BACKEND_GATHER_TOKEN_BUDGET", 24000),
		TurnMaxTokens:     positiveOrOff(r, "BACKEND_TURN_MAX_TOKENS", 250000),
		Memory:            r.Bool("BACKEND_MEMORY", true),
		LLMModel:          r.String("BACKEND_LLM_MODEL", ""),
		LLMGateModel:      r.String("BACKEND_LLM_GATE_MODEL", ""),
		LLMReasoning:      r.String("BACKEND_LLM_REASONING", ""),
		AuthMode:          AuthMode(r.String("BACKEND_AUTH_MODE", string(AuthModeDev))),
		AdminToken:        r.String("BACKEND_ADMIN_TOKEN", ""),
		AdminUser:         r.String("BACKEND_ADMIN_USER", ""),
		AdminPasswordHash: r.String("BACKEND_ADMIN_PASSWORD_HASH", ""),
		LogLevel:          logLevel(r),
		LogToken:          r.String("BACKEND_LOG_TOKEN", ""),
		// The issuer is trimmed of its trailing slash for the same reason the
		// endpoint URLs above are: a discovery URL built from
		// "https://auth.example.com/" gets a double slash and 404s.
		OIDCIssuer:       strings.TrimRight(r.String("BACKEND_OIDC_ISSUER", ""), "/"),
		OIDCClientID:     r.String("BACKEND_OIDC_CLIENT_ID", ""),
		OIDCClientSecret: r.String("BACKEND_OIDC_CLIENT_SECRET", ""),
		OIDCRedirectURL:  r.String("BACKEND_OIDC_REDIRECT_URL", ""),
		OIDCAdminGroup:   r.String("BACKEND_OIDC_ADMIN_GROUP", ""),
		ProxyAdminGroup:  r.String("BACKEND_PROXY_ADMIN_GROUP", ""),
	}
	cfg.LLMGateTemperature = optionalFloat(r, "BACKEND_LLM_GATE_TEMPERATURE", 0)
	cfg.LLMTimeout = positiveDuration(r, "BACKEND_LLM_TIMEOUT", DefaultLLMTimeout)
	readIndex(r, &cfg)
	if err := r.Err(); err != nil {
		return Config{}, err
	}
	for _, name := range retiredEnv {
		if strings.TrimSpace(os.Getenv(name)) != "" {
			return Config{}, fmt.Errorf("%s is no longer read: gate reasoning follows each call's intent, rendered for the model by llmwire; remove it", name)
		}
	}
	// kit's Bearer never yields a token with whitespace, so such a value
	// would sit there looking set and refuse every request.
	if cfg.LogToken != "" && strings.ContainsFunc(cfg.LogToken, unicode.IsSpace) {
		return Config{}, fmt.Errorf("BACKEND_LOG_TOKEN must not contain whitespace")
	}
	if cfg.LogToken != "" && len(cfg.LogToken) < minLogToken {
		return Config{}, fmt.Errorf("BACKEND_LOG_TOKEN must be at least %d bytes, e.g. openssl rand -hex 32", minLogToken)
	}
	if cfg.LLMModel == "" {
		return Config{}, fmt.Errorf("BACKEND_LLM_MODEL is required: the llmwire profile id that answers")
	}
	if cfg.LLMGateModel == "" {
		return Config{}, fmt.Errorf("BACKEND_LLM_GATE_MODEL is required: the llmwire profile id for routing, titles and follow-ups")
	}

	switch cfg.AuthMode {
	case AuthModeDev:
		if !isLoopback(cfg.Addr) {
			return Config{}, fmt.Errorf(
				"BACKEND_AUTH_MODE=dev signs in an admin without credentials and is only allowed on a loopback address, got BACKEND_ADDR=%q", cfg.Addr)
		}
	case AuthModeProxy:
		// Same door as dev mode: anyone who can reach the listener can write
		// the header, so the only caller allowed is the proxy on localhost.
		if !isLoopback(cfg.Addr) {
			return Config{}, fmt.Errorf(
				"BACKEND_AUTH_MODE=proxy trusts the X-Forwarded-User header and is only allowed on a loopback address, got BACKEND_ADDR=%q", cfg.Addr)
		}
	case AuthModeToken:
		if cfg.AdminToken == "" {
			return Config{}, fmt.Errorf("BACKEND_AUTH_MODE=token requires BACKEND_ADMIN_TOKEN")
		}
	case AuthModePassword:
		if err := sessionKey(&cfg, sessionSecret); err != nil {
			return Config{}, err
		}
		if cfg.AdminUser == "" {
			return Config{}, fmt.Errorf("BACKEND_AUTH_MODE=password requires BACKEND_ADMIN_USER")
		}
		if cfg.AdminPasswordHash == "" {
			return Config{}, fmt.Errorf(
				"BACKEND_AUTH_MODE=password requires BACKEND_ADMIN_PASSWORD_HASH; generate one with `rongo -hash-password`")
		}
		// A plaintext pasted here would fail every login with a generic 401
		// and look like a typo in the password. Refusing to boot names it.
		if _, err := bcrypt.Cost([]byte(cfg.AdminPasswordHash)); err != nil {
			return Config{}, fmt.Errorf(
				"BACKEND_ADMIN_PASSWORD_HASH is not a bcrypt hash; generate one with `rongo -hash-password`")
		}
		cfg.CookieSecure = cookieSecure
		if !cfg.CookieSecure && !isLoopback(cfg.Addr) {
			return Config{}, fmt.Errorf(
				"BACKEND_COOKIE_SECURE=false sends the session cookie over plain HTTP and is only allowed on a loopback address, got BACKEND_ADDR=%q", cfg.Addr)
		}
	case AuthModeOIDC:
		if err := sessionKey(&cfg, sessionSecret); err != nil {
			return Config{}, err
		}
		// Every one of these is fatal rather than a warning. A half-configured
		// OIDC deployment starts, serves the SPA, and then refuses every login
		// with a callback error — which looks like a provider outage rather
		// than a missing environment variable.
		for _, m := range []struct {
			name  string
			value string
		}{
			{"BACKEND_OIDC_ISSUER", cfg.OIDCIssuer},
			{"BACKEND_OIDC_CLIENT_ID", cfg.OIDCClientID},
			{"BACKEND_OIDC_CLIENT_SECRET", cfg.OIDCClientSecret},
			{"BACKEND_OIDC_REDIRECT_URL", cfg.OIDCRedirectURL},
		} {
			if m.value == "" {
				return Config{}, fmt.Errorf("BACKEND_AUTH_MODE=oidc requires %s", m.name)
			}
		}
		// The session and the OIDC nonce cookies get their Secure flag from
		// the redirect URL alone. Behind a TLS-terminating proxy the process
		// only sees plain HTTP, so nothing else can notice that an operator
		// wrote http://; the login works and the cookies go out readable.
		if !strings.HasPrefix(strings.ToLower(cfg.OIDCRedirectURL), "https://") {
			return Config{}, fmt.Errorf(
				"BACKEND_AUTH_MODE=oidc requires an https BACKEND_OIDC_REDIRECT_URL, got %q; the session cookie is always Secure in oidc mode", cfg.OIDCRedirectURL)
		}
	default:
		return Config{}, fmt.Errorf("unknown BACKEND_AUTH_MODE %q (want dev, token, password, oidc or proxy)", cfg.AuthMode)
	}

	// A mode-bound setting set under a mode that never reads it looks
	// active and changes nothing, which is the failure every other setting
	// refuses: BACKEND_OIDC_ADMIN_GROUP under proxy mode gated nothing.
	if sessionSecret != "" && cfg.SessionKey == nil {
		return Config{}, fmt.Errorf("BACKEND_SESSION_SECRET is read in password and oidc mode only, got BACKEND_AUTH_MODE=%s; remove it", cfg.AuthMode)
	}
	for _, b := range modeBound {
		if strings.TrimSpace(os.Getenv(b.name)) == "" || b.mode == cfg.AuthMode {
			continue
		}
		hint := ""
		if b.hint != nil {
			hint = "; " + b.hint(cfg.AuthMode)
		}
		return Config{}, fmt.Errorf("%s is read in %s mode only, got BACKEND_AUTH_MODE=%s%s; remove it", b.name, b.mode, cfg.AuthMode, hint)
	}

	if cfg.AuthMode == AuthModeOIDC {
		// The redirect URL was refused above unless it is https.
		cfg.CookieSecure = true
	}

	// A file named here that is not there fails the boot. ssh would report
	// it too, but only at the first poll of the first ssh remote, as a
	// per-repository error on the Repos page, which reads as that
	// repository's problem rather than this deployment's. A key without a
	// known_hosts is refused for the same reason: strict host-key checking
	// against no file fails every ssh remote.
	if cfg.GitSSHKey != "" && cfg.GitSSHKnownHosts == "" {
		return Config{}, fmt.Errorf("BACKEND_GIT_SSH_KEY requires BACKEND_GIT_SSH_KNOWN_HOSTS; ssh-keyscan the forge into it")
	}
	if cfg.GitSSHKnownHosts != "" && cfg.GitSSHKey == "" {
		return Config{}, fmt.Errorf("BACKEND_GIT_SSH_KNOWN_HOSTS requires BACKEND_GIT_SSH_KEY")
	}
	for _, f := range []struct{ name, path string }{
		{"BACKEND_GIT_SSH_KEY", cfg.GitSSHKey},
		{"BACKEND_GIT_SSH_KNOWN_HOSTS", cfg.GitSSHKnownHosts},
		{"BACKEND_GIT_CA_FILE", cfg.GitCAFile},
	} {
		if f.path == "" {
			continue
		}
		if _, err := os.Stat(f.path); err != nil {
			return Config{}, fmt.Errorf("%s: %w", f.name, err)
		}
	}

	return cfg, nil
}

// modeBound is every setting exactly one auth mode reads.
var modeBound = []struct {
	name string
	mode AuthMode
	// hint, when set, says what the refusing mode does instead.
	hint func(AuthMode) string
}{
	{name: "BACKEND_ADMIN_TOKEN", mode: AuthModeToken},
	{name: "BACKEND_ADMIN_USER", mode: AuthModePassword},
	{name: "BACKEND_ADMIN_PASSWORD_HASH", mode: AuthModePassword},
	{name: "BACKEND_COOKIE_SECURE", mode: AuthModePassword, hint: cookieSource},
	{name: "BACKEND_OIDC_ISSUER", mode: AuthModeOIDC},
	{name: "BACKEND_OIDC_CLIENT_ID", mode: AuthModeOIDC},
	{name: "BACKEND_OIDC_CLIENT_SECRET", mode: AuthModeOIDC},
	{name: "BACKEND_OIDC_REDIRECT_URL", mode: AuthModeOIDC},
	{name: "BACKEND_OIDC_ADMIN_GROUP", mode: AuthModeOIDC},
	{name: "BACKEND_PROXY_ADMIN_GROUP", mode: AuthModeProxy},
}

// LoadIndex reads only the file-selection settings Load reads, with Load's
// defaults and refusals: for the eval harness, which indexes the way the
// server does and configures no model, auth or server.
func LoadIndex() (Config, error) {
	r := env.New(os.Getenv)
	var cfg Config
	readIndex(r, &cfg)
	if err := r.Err(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// IndexSelect is the file-selection settings in indexer.SelectorOf's order,
// so the server and the eval harness hand them over by one mapping:
// indexer.SelectorOf(cfg.IndexSelect()).
func (c Config) IndexSelect() (maxFileBytes, maxDataFileBytes, maxSchemaFileBytes int, exclude []string) {
	return c.IndexMaxFileBytes, c.IndexMaxDataFileBytes, c.IndexMaxSchemaFileBytes, c.IndexExclude
}

// readIndex reads the settings that decide which files are indexed.
func readIndex(r *env.Reader, cfg *Config) {
	// 1 MiB. A source file above that is machine-written or a data blob,
	// not something a person asks how it works.
	cfg.IndexMaxFileBytes = positive(r, "BACKEND_INDEX_MAX_FILE_BYTES", 1<<20)
	// 8 KiB. The json and xml that answer questions (tsconfig, a small
	// fixture) stay under 1 KB; a data blob or a translation catalogue
	// starts at 30 KB. Measured in docs/measurements/2026-09-17-data-file-cap.md.
	cfg.IndexMaxDataFileBytes = positive(r, "BACKEND_INDEX_MAX_DATA_FILE_BYTES", 8<<10)
	// 256 KiB: the syrius service schemas run to 69 KB; what stays above
	// is two code tables and one VO catalogue (2026-09-17-data-file-cap.md,
	// Schemas).
	cfg.IndexMaxSchemaFileBytes = positive(r, "BACKEND_INDEX_MAX_SCHEMA_FILE_BYTES", 256<<10)
	cfg.IndexExclude = listOrNone(r, "BACKEND_INDEX_EXCLUDE", []string{"docs/plans/**"})
}

// cookieSource says where a mode other than password takes the session
// cookie's Secure flag from, for the refusal of BACKEND_COOKIE_SECURE.
// sessionKey installs the session secret in a mode that issues a cookie.
func sessionKey(cfg *Config, secret string) error {
	if len(secret) < minSessionSecret {
		return fmt.Errorf("BACKEND_AUTH_MODE=%s requires BACKEND_SESSION_SECRET of at least %d bytes, e.g. openssl rand -base64 48",
			cfg.AuthMode, minSessionSecret)
	}
	cfg.SessionKey = []byte(secret)
	return nil
}

func cookieSource(mode AuthMode) string {
	if mode == AuthModeOIDC {
		return "it derives the flag from BACKEND_OIDC_REDIRECT_URL"
	}
	return "it signs in without a session cookie"
}

// logLevel reads BACKEND_LOG_LEVEL, any case: kit's logging folds it, and a
// deployment spelling INFO must keep booting. Lower-cased for the log line
// that names it.
func logLevel(r *env.Reader) string {
	const name = "BACKEND_LOG_LEVEL"
	v := strings.ToLower(r.String(name, "info"))
	if !slices.Contains([]string{"debug", "info", "warn", "error"}, v) {
		r.Fail("%s: %q, want one of debug, info, warn, error", name, v)
		return "info"
	}
	return v
}

// positive is r.Int for a setting that must be above zero.
func positive(r *env.Reader, name string, def int) int {
	n := r.Int(name, def)
	if n <= 0 {
		r.Fail("%s: %d, want a positive integer", name, n)
		return def
	}
	return n
}

// positiveOrOff is positive for a limit that can be switched off: an explicit
// 0 means off and is kept.
func positiveOrOff(r *env.Reader, name string, def int) int {
	if r.String(name, "") == "0" {
		return 0
	}
	return positive(r, name, def)
}

// positiveFloat is r.Float for a setting that must be above zero.
func positiveFloat(r *env.Reader, name string, def float64) float64 {
	f := r.Float(name, def)
	if f <= 0 || math.IsNaN(f) || math.IsInf(f, 0) {
		r.Fail("%s: %v, want a positive number", name, f)
		return def
	}
	return f
}

// positiveDuration is r.Duration for a setting that must be above zero.
func positiveDuration(r *env.Reader, name string, def time.Duration) time.Duration {
	d := r.Duration(name, def)
	if d <= 0 {
		r.Fail("%s: %s, want a duration above zero, e.g. 15m or 90s", name, d)
		return def
	}
	return d
}

// listOrNone is r.List with a way to switch the list off: unset or blank
// means the default, like every other setting; the literal "none" is how an
// operator says "nothing", since an empty value cannot say it here. A value
// of separators alone is neither, and is refused.
func listOrNone(r *env.Reader, name string, def []string) []string {
	v := r.String(name, "")
	if v == "" {
		return def
	}
	if strings.EqualFold(v, "none") {
		return nil
	}
	out := r.List(name, nil)
	if len(out) == 0 {
		r.Fail("%s: %q has only empty items; unset it for the default, or write none", name, v)
		return def
	}
	return out
}

// optionalFloat reads a float setting that may also be switched off:
// "default" (or "none") returns nil, meaning "send nothing". Malformed is a
// fault, not a fallback: see Config.LLMGateTemperature.
func optionalFloat(r *env.Reader, name string, def float64) *float64 {
	switch strings.ToLower(r.String(name, "")) {
	case "":
		return &def
	case "default", "none":
		return nil
	}
	f := r.Float(name, def)
	if f < 0 || math.IsNaN(f) || math.IsInf(f, 0) {
		r.Fail("%s: %v is not a temperature; want a number >= 0, or default", name, f)
		return &def
	}
	return &f
}

// isLoopback reports whether addr's host resolves to a loopback address. An
// empty host (":8080") means every interface and is therefore not loopback.
func isLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil || host == "" {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
