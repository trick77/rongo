package repos

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeYAML(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "repos.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write repos.yaml: %v", err)
	}
	return path
}

func TestLoad_readsEntries(t *testing.T) {
	// Given
	path := writeYAML(t, `
projects:
  - name: shop
    repositories:
      - name: shop-backend
        clone_url: https://forge.example.invalid/acme/shop-backend.git
        branch: master
        token_env: BACKEND_FORGE_TOKEN
  - name: commons-mail
    repositories:
      - name: commons-mail
        clone_url: https://forge.example.invalid/acme/commons-mail.git
`)

	// When
	specs, err := Load(path)

	// Then
	if err != nil {
		t.Fatalf("Load() err = %v, want nil", err)
	}
	if len(specs) != 2 {
		t.Fatalf("len(specs) = %d, want 2", len(specs))
	}
	if specs[0].Branch != "master" {
		t.Errorf("specs[0].Branch = %q, want %q", specs[0].Branch, "master")
	}
	// An omitted branch stays EMPTY here. Resolving it needs the remote, which
	// this package must not touch; the git layer resolves it later.
	if specs[1].Branch != "" {
		t.Errorf("specs[1].Branch = %q, want empty (resolved from the remote later)", specs[1].Branch)
	}
	if !specs[1].Enabled {
		t.Error("specs[1].Enabled = false, want true by default")
	}
}

// TestLoad_acceptsSSHRemotes: git@host:org/repo.git and Bitbucket Data
// Center's ssh:// with a port are ordinary remotes and must stay accepted —
// over-rejecting pushes people back toward embedding tokens in https URLs.
func TestLoad_acceptsSSHRemotes(t *testing.T) {
	for _, url := range []string{
		"git@github.com:acme/repo.git",
		"ssh://git@bitbucket.example.invalid:7999/shop/backend.git",
	} {
		path := writeYAML(t, `
projects:
  - name: shop
    repositories:
      - name: shop-backend
        clone_url: "`+url+`"
`)
		if _, err := Load(path); err != nil {
			t.Errorf("Load(%s) err = %v, want nil", url, err)
		}
	}
}

// TestLoad_refuses: every shape here would otherwise load as something the
// file does not say. Credentials are refused so the file never carries a
// secret (token_env exists for that); unknown or migrated keys, because an
// ignored key is a repository that silently is not what it says; names and
// edges, because a name is a directory, a citation and a card button.
func TestLoad_refuses(t *testing.T) {
	entry := func(fields string) string {
		return `
projects:
  - name: shop
    repositories:
      - name: shop-backend
` + fields + "\n"
	}
	cases := map[string]string{
		"inline secret":                 entry(`        clone_url: https://user:ghp_realtokenvalue@forge.example.invalid/acme/shop.git`),
		"inline secret without scheme":  entry(`        clone_url: "user:pass@github.com/acme/shop.git"`),
		"oauth2 token without scheme":   entry(`        clone_url: "oauth2:ghp_realtoken@github.com:acme/shop.git"`),
		"bare token as scp user":        entry(`        clone_url: "ghp_realtoken@github.com:acme/shop.git"`),
		"token pasted as token_user":    entry("        clone_url: https://bitbucket.example.invalid/scm/shop/backend.git\n        token_env: BACKEND_FORGE_TOKEN\n        token_user: ghp_realtokenvalue"),
		"token_env on an ssh remote":    entry("        clone_url: \"git@github.com:acme/repo.git\"\n        token_env: BACKEND_FORGE_TOKEN"),
		"bearer with a username":        entry("        clone_url: https://bitbucket.example.invalid/scm/shop/backend.git\n        token_env: BACKEND_FORGE_TOKEN\n        token_auth: bearer\n        token_user: x-token-auth"),
		"the old kind key":              entry("        clone_url: https://forge.example.invalid/acme/shop-ui.git\n        kind: ui"),
		"a padded name":                 "\nprojects:\n  - name: shop\n    repositories:\n      - name: \"shop-billing \"\n        clone_url: https://forge.example.invalid/acme/shop-billing.git\n",
		"a name escaping the repo root": "\nprojects:\n  - name: shop\n    repositories:\n      - name: ../escape\n        clone_url: https://example.invalid/a.git\n",
		"an empty project":              "\nprojects:\n  - name: shop\n    repositories: []\n",
		"uses an unknown repository":    entry("        clone_url: https://forge.example.invalid/acme/shop-ui.git\n        uses: [nowhere]"),
		// Across projects, not only inside one: the name is a directory under
		// BACKEND_REPO_ROOT and the repository half of every citation.
		"duplicate names": `
projects:
  - name: shop
    repositories:
      - name: shop-backend
        clone_url: https://example.invalid/a.git
  - name: legacy-crm
    repositories:
      - name: shop-backend
        clone_url: https://example.invalid/b.git
`,
		"one project in two blocks": `
projects:
  - name: shop
    repositories:
      - name: shop-ui
        clone_url: https://forge.example.invalid/acme/shop-ui.git
  - name: shop
    repositories:
      - name: shop-backend
        clone_url: https://forge.example.invalid/acme/shop-backend.git
`,
		// Project and repository names share one namespace, because a card
		// button carries one of each.
		"a project named after another repository": `
projects:
  - name: legacy-crm
    repositories:
      - name: shop-ui
        clone_url: https://forge.example.invalid/acme/shop-ui.git
  - name: legacy-crm-suite
    repositories:
      - name: legacy-crm
        clone_url: https://forge.example.invalid/acme/legacy-crm.git
`,
		// Naming the repository would expand the search to shop-ui: a thread
		// that named the narrower thing would widen.
		"a project named after one of several members": `
projects:
  - name: shop
    repositories:
      - name: shop
        clone_url: https://forge.example.invalid/acme/shop.git
      - name: shop-ui
        clone_url: https://forge.example.invalid/acme/shop-ui.git
`,
		// Coupling across products is repo_deps' business, never a uses edge.
		"uses into another project": `
projects:
  - name: shop
    repositories:
      - name: shop-ui
        clone_url: https://forge.example.invalid/acme/shop-ui.git
        uses: [legacy-crm]
  - name: legacy-crm
    repositories:
      - name: legacy-crm
        clone_url: https://forge.example.invalid/acme/legacy-crm.git
`,
		// One named branch per entry: two cards must never differ only by branch.
		"two branches of one repository in a project": `
projects:
  - name: shop
    repositories:
      - name: shop-backend
        clone_url: https://forge.example.invalid/acme/shop-backend.git
        branch: master
      - name: shop-backend-release
        clone_url: https://forge.example.invalid/acme/shop-backend.git
        branch: release-2024.3
`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(writeYAML(t, body)); err == nil {
				t.Fatal("Load() err = nil, want a refusal")
			}
		})
	}
}

func TestLoad_aListThatNamesNothingIsAnError(t *testing.T) {
	// This is the floor under the purge: a repository absent from the list loses
	// its index and its checkout, so a file that parses to no entries would wipe
	// the corpus on the next boot. An error puts the caller on its "list
	// unavailable" path instead, which changes nothing.
	//
	// Three shapes reach it without anything looking wrong: a truncated file,
	// `repos:` typed for `projects:`, and the flat `repositories:` this file
	// used before projects nested. Each must be an error rather than an empty
	// corpus, whichever check catches it.
	for _, body := range []string{
		"",
		"projects:\n",
		"repos:\n  - name: shop\n    repositories:\n      - name: shop\n        clone_url: https://forge.example.invalid/acme/shop.git\n",
		"repositories:\n  - name: shop\n    clone_url: https://forge.example.invalid/acme/shop.git\n    project: shop\n",
	} {
		if _, err := Load(writeYAML(t, body)); err == nil {
			t.Errorf("Load(%q) err = nil, want a refusal of a list naming no repository", body)
		}
	}
}

// TestLoad_rejectsAHalfMigratedFile is the dangerous one, and the reason the
// old key is declared rather than ignored. A nested block written above a flat
// list not yet moved parses clean, yaml.v3 says nothing about the key it does
// not know, and Load would return only the nested half — after which SyncSpecs
// purges every repository missing from it: rows, chunks, both mirrors and the
// checkouts. The mistake has to be loud, because its quiet form deletes data.
func TestLoad_rejectsAHalfMigratedFile(t *testing.T) {
	// Given: shop moved under a project, loom and netra left where they were.
	path := writeYAML(t, `
projects:
  - name: shop
    repositories:
      - name: shop-ui
        clone_url: https://forge.example.invalid/acme/shop-ui.git

repositories:
  - name: loom
    clone_url: https://github.com/trick77/loom.git
    project: loom
  - name: netra
    clone_url: https://github.com/trick77/netra.git
    project: netra
`)

	// When
	_, err := Load(path)

	// Then
	if err == nil {
		t.Fatal("Load() err = nil, want a refusal — the flat half would be purged in silence")
	}
	if !strings.Contains(err.Error(), "repositories:") {
		t.Errorf("Load() err = %v, want it to name the leftover top-level key", err)
	}
}

func TestLoad_readsProjectStructure(t *testing.T) {
	// Given: one product in three repositories, with the wiring declared.
	path := writeYAML(t, `
projects:
  - name: shop
    repositories:
      - name: shop-ui
        clone_url: https://forge.example.invalid/acme/shop-ui.git
        part: ui
        description: Customer-facing storefront, React.
        uses: [shop-backend]
      - name: shop-backend
        clone_url: https://forge.example.invalid/acme/shop-backend.git
        part: backend
        description: Storefront API and checkout.
      - name: shop-events
        clone_url: https://forge.example.invalid/acme/shop-events.git
        part: consumer
`)

	// When
	specs, err := Load(path)

	// Then
	if err != nil {
		t.Fatalf("Load() err = %v, want nil", err)
	}
	for _, s := range specs {
		if s.Project != "shop" {
			t.Errorf("%s.Project = %q, want shop from the enclosing block", s.Name, s.Project)
		}
	}
	if specs[0].Part != "ui" {
		t.Errorf("specs[0].Part = %q, want ui", specs[0].Part)
	}
	if specs[0].Description != "Customer-facing storefront, React." {
		t.Errorf("specs[0].Description = %q", specs[0].Description)
	}
	if len(specs[0].Uses) != 1 || specs[0].Uses[0] != "shop-backend" {
		t.Errorf("specs[0].Uses = %v, want [shop-backend]", specs[0].Uses)
	}
	// part and description are optional, and so is uses: a consumer reached
	// from a queue declares no sibling at all.
	if len(specs[2].Uses) != 0 {
		t.Errorf("specs[2].Uses = %v, want empty", specs[2].Uses)
	}
}

func TestLoad_allowsProjectNamedAfterItsOnlyMember(t *testing.T) {
	// Given: the ordinary single-repository setup, and rongo's own.
	path := writeYAML(t, `
projects:
  - name: rongo
    repositories:
      - name: rongo
        clone_url: https://github.com/trick77/rongo.git
`)

	// When
	specs, err := Load(path)

	// Then
	if err != nil {
		t.Fatalf("Load() err = %v, want nil: a project of one is named after its member", err)
	}
	if specs[0].Project != "rongo" {
		t.Errorf("specs[0].Project = %q, want rongo", specs[0].Project)
	}
}

func TestLoad_allowsUsesCycleInsideAProject(t *testing.T) {
	// Given: two backends calling each other is real, and layoutFlow removes
	// back edges by DFS, so a cycle is drawable rather than fatal.
	path := writeYAML(t, `
projects:
  - name: shop
    repositories:
      - name: shop-orders
        clone_url: https://forge.example.invalid/acme/shop-orders.git
        uses: [shop-billing]
      - name: shop-billing
        clone_url: https://forge.example.invalid/acme/shop-billing.git
        uses: [shop-orders]
`)

	// When
	_, err := Load(path)

	// Then
	if err != nil {
		t.Fatalf("Load() err = %v, want nil: a cycle between siblings is allowed", err)
	}
}

// TestLoad_theExampleFileLoads keeps repos.example.yaml honest: it is the only
// documentation of the shape anyone reads, and a stale one sends every new
// operator to an error the file itself taught them to write.
func TestLoad_theExampleFileLoads(t *testing.T) {
	specs, err := Load("../../../repos.example.yaml")
	if err != nil {
		t.Fatalf("Load(repos.example.yaml) err = %v, want nil", err)
	}
	if len(specs) == 0 {
		t.Fatal("the example file must ship at least one active entry")
	}
	if !strings.HasPrefix(specs[0].CloneURL, "https://") {
		t.Errorf("specs[0].CloneURL = %q, want the public remote", specs[0].CloneURL)
	}
}

func TestLoad_carriesTokenUserAndBearer(t *testing.T) {
	// Given: a Bitbucket project token, accepted only under x-token-auth, and
	// a Data Center entry sending the token as a header.
	path := writeYAML(t, `
projects:
  - name: shop
    repositories:
      - name: shop-backend
        clone_url: https://bitbucket.example.invalid/scm/shop/backend.git
        token_env: BACKEND_FORGE_TOKEN_BITBUCKET
        token_user: " x-token-auth "
      - name: shop-ui
        clone_url: https://bitbucket.example.invalid/scm/shop/ui.git
        token_env: BACKEND_FORGE_TOKEN_BITBUCKET
        token_auth: bearer
`)

	specs, err := Load(path)

	if err != nil {
		t.Fatalf("Load() err = %v", err)
	}
	if specs[0].TokenUser != "x-token-auth" {
		t.Errorf("TokenUser = %q, want %q", specs[0].TokenUser, "x-token-auth")
	}
	if specs[1].TokenAuth != "bearer" {
		t.Errorf("TokenAuth = %q, want %q", specs[1].TokenAuth, "bearer")
	}
}
