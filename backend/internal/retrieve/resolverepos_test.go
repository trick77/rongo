package retrieve

import (
	"context"
	"database/sql"
	"slices"
	"testing"

	"github.com/trick77/rongo/internal/store/storetest"
)

// addMember inserts a repository that belongs to a project.
func addMember(t *testing.T, db *sql.DB, name, project string) {
	t.Helper()
	addMemberPart(t, db, name, project, "")
}

// addMemberPart inserts a project member with its declared part.
func addMemberPart(t *testing.T, db *sql.DB, name, project, part string) {
	t.Helper()
	if _, err := db.Exec(
		`INSERT INTO repo_state (name, clone_url, branch, project, part) VALUES (?,?,?,?,?)`,
		name, "file:///"+name, "master", project, part); err != nil {
		t.Fatalf("insert %s: %v", name, err)
	}
}

func TestResolveRepos(t *testing.T) {
	type member struct{ name, project, part string }
	for _, tc := range []struct {
		name        string
		repos       []member
		guesses     []string
		question    string
		wantKnown   []string
		wantUnknown []string
	}{{
		// The repeat "peeqs" is one repository, not two; only the name nothing
		// resembles is reported.
		name:        "splits indexed from missing",
		repos:       []member{{"peeq", "", ""}, {"rongo", "", ""}},
		guesses:     []string{"rongo", "loom", "peeq", "peeqs"},
		wantKnown:   []string{"peeq", "rongo"},
		wantUnknown: []string{"loom"},
	}, {
		// The measured guesses: possessive, mishearing, case, owner prefix.
		// Reporting any as missing puts a false sentence in front of the reader.
		// The mishearing is dropped in silence: it narrows nothing.
		name:    "misspelling is not missing",
		repos:   []member{{"peeq", "", ""}, {"sqlite-vec", "", ""}},
		guesses: []string{"peeqs", "Peek", "PEEQ", "asg017/sqlite-vec"},
	}, {
		// A comparison the understanding step failed to guess still reads as
		// one, because the reader typed both names.
		name:      "follows the question's own words",
		repos:     []member{{"peeq", "", ""}, {"rongo", "", ""}},
		question:  "How do peeq and rongo differ in session handling?",
		wantKnown: []string{"peeq", "rongo"},
	}, {
		// A thread narrows, never widens: naming a member is about that member.
		name:      "naming a member stays narrow",
		repos:     []member{{"shop-backend", "shop", ""}, {"shop-ui", "shop", ""}},
		guesses:   []string{"shop-ui"},
		wantKnown: []string{"shop-ui"},
	}, {
		// commonWords guards projects the same way it guards repositories.
		name:     "common-word project is not read from the question",
		repos:    []member{{"svc-a", "backend", ""}, {"svc-b", "backend", ""}},
		question: "how does the backend read its config?",
	}, {
		// The model split transmission-ui; the reader never typed "transmission".
		name:      "invented hyphen half is not reported",
		repos:     []member{{"transmission-ui", "transmission-ui", ""}},
		guesses:   []string{"transmission-ui", "transmission"},
		question:  "what does transmission-ui do?",
		wantKnown: []string{"transmission-ui"},
	}, {
		name:        "hyphen segment the question names is reported",
		repos:       []member{{"transmission-ui", "transmission-ui", ""}},
		guesses:     []string{"transmission-ui", "transmission"},
		question:    "how does transmission-ui talk to transmission?",
		wantKnown:   []string{"transmission-ui"},
		wantUnknown: []string{"transmission"},
	}, {
		// The understanding step glued the repository and its declared part.
		name:      "repo plus its part is that repo",
		repos:     []member{{"shop-service", "shop", "backend"}, {"shop-ui", "shop", "ui"}},
		guesses:   []string{"shop-service-backend"},
		question:  "wie wird im shop-service backend der Check umgangen?",
		wantKnown: []string{"shop-service"},
	}, {
		// The part is declared, never guessed.
		name:        "only the declared part is read",
		repos:       []member{{"shop-service", "shop", "consumer"}},
		guesses:     []string{"shop-service-backend"},
		wantUnknown: []string{"shop-service-backend"},
	}, {
		// orders-api is a repository of its own, not orders plus its part.
		name:      "no part glued onto an indexed name",
		repos:     []member{{"orders", "orders", "api"}, {"orders-api", "orders-api", "backend"}},
		guesses:   []string{"orders-api"},
		wantKnown: []string{"orders-api"},
	}, {
		// German writes "das Shop-Frontend": no member is called that, so the
		// word names the product.
		name:      "project in a hyphenated compound",
		repos:     []member{{"shop-backend", "shop", ""}, {"shop-ui", "shop", ""}, {"legacy-crm", "legacy-crm", ""}},
		question:  "wie funktioniert das Shop-Frontend?",
		wantKnown: []string{"shop-backend", "shop-ui"},
	}, {
		// Reading the hyphen as a boundary searched all seven members of a
		// product for a question about one of them.
		name:      "hyphenated member in the question stays narrow",
		repos:     []member{{"shop-backend", "shop", ""}, {"shop-ui", "shop", ""}},
		question:  "wie funktioniert shop-ui?",
		wantKnown: []string{"shop-ui"},
	}} {
		t.Run(tc.name, func(t *testing.T) {
			db := storetest.Open(t, dim)
			for _, m := range tc.repos {
				addMemberPart(t, db, m.name, m.project, m.part)
			}
			known, unknown, err := New(db, nil).ResolveRepos(context.Background(), tc.guesses, tc.question)
			if err != nil {
				t.Fatalf("ResolveRepos: %v", err)
			}
			slices.Sort(known)
			slices.Sort(unknown)
			if !slices.Equal(known, tc.wantKnown) {
				t.Errorf("known = %v, want %v", known, tc.wantKnown)
			}
			if !slices.Equal(unknown, tc.wantUnknown) {
				t.Errorf("unknown = %v, want %v", unknown, tc.wantUnknown)
			}
		})
	}
}
