package ask

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/trick77/rongo/internal/projects"
	"github.com/trick77/rongo/internal/retrieve"
)

// seedTokenIn records an integration token on a file that already exists,
// the way the indexer does for a queue name or a route literal.
func seedTokenIn(t *testing.T, db *sql.DB, repo, path, kind, value string, line int) {
	t.Helper()
	var fileID int64
	if err := db.QueryRow(`SELECT id FROM files WHERE repo=? AND path=?`, repo, path).Scan(&fileID); err != nil {
		t.Fatalf("look up file for token: %v", err)
	}
	if _, err := db.Exec(
		`INSERT INTO integration_tokens (file_id, kind, value, line) VALUES (?, ?, ?, ?)`,
		fileID, kind, value, line); err != nil {
		t.Fatalf("seed token: %v", err)
	}
}

func sourceIn(sources []Source, repo, path string) (Source, bool) {
	for _, s := range sources {
		if s.Repo == repo && s.Path == path {
			return s, true
		}
	}
	return Source{}, false
}

// TestGather_crossesAQueueNameIntoTheConsumersRepository is the flagship
// shape of the flow corpus: shipping sends to "shipping-task", queue-master
// listens on it, and the two files share no import, no type and no symbol.
// The symbol walk cannot cross that; the integration token can, and the
// crossing lands on the chunk holding the literal, not on the whole file.
func TestGather_crossesAQueueNameIntoTheConsumersRepository(t *testing.T) {
	db := gatherDB(t)
	seedRepo(t, db, "shipping")
	seedRepo(t, db, "queue-master")
	hitID := seedChunkIn(t, db, "shipping", "ShippingController.java", 0, 1, 20, "post",
		`rabbitTemplate.convertAndSend("shipping-task", shipment)`)
	seedTokenIn(t, db, "shipping", "ShippingController.java", "destination", "shipping-task", 10)
	// The far side: a configuration class naming the queue on line 30, in
	// its second chunk, plus an unrelated first chunk that must NOT arrive.
	seedChunkIn(t, db, "queue-master", "ShippingConsumerConfiguration.java", 0, 1, 20, "imports",
		"import org.springframework.amqp;")
	seedChunkIn(t, db, "queue-master", "ShippingConsumerConfiguration.java", 1, 21, 40, "queue",
		`Queue queue() { return new Queue("shipping-task"); } MessageListenerAdapter adapter(ShippingTaskHandler h)`)
	seedTokenIn(t, db, "queue-master", "ShippingConsumerConfiguration.java", "destination", "shipping-task", 30)
	// One step inland on the far side: the handler the configuration wires
	// up, which carries no literal at all.
	seedChunkIn(t, db, "queue-master", "ShippingTaskHandler.java", 0, 1, 10, "ShippingTaskHandler",
		"class ShippingTaskHandler { void handleMessage(Shipment s) {} }")
	seedSymbolIn(t, db, "queue-master", "ShippingTaskHandler.java", "ShippingTaskHandler", 1)

	got, err := NewGatherer(db, GatherOptions{MaxHops: 2, TokenBudget: 10000}).
		Gather(context.Background(), []retrieve.Hit{hitInFor(t, db, hitID)})
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}

	cfg, ok := sourceIn(got, "queue-master", "ShippingConsumerConfiguration.java")
	if !ok {
		t.Fatalf("sources = %v, want the consumer's configuration reached across the queue name", repoPaths(got))
	}
	if cfg.StartLine != 21 {
		t.Errorf("crossing landed on lines %d-%d, want the chunk holding the literal (21-40)", cfg.StartLine, cfg.EndLine)
	}
	if !strings.HasPrefix(cfg.Reason, "edge:destination shipping-task") {
		t.Errorf("reason = %q, want it to name the queue the crossing followed", cfg.Reason)
	}
	if cfg.Hop != 1 {
		t.Errorf("hop = %d, want 1: a crossing from a search hit is one hop away", cfg.Hop)
	}
	for _, s := range got {
		if s.Repo == "queue-master" && s.Path == "ShippingConsumerConfiguration.java" && s.StartLine == 1 {
			t.Errorf("the configuration's unrelated first chunk arrived; only the chunk at the literal should")
		}
	}
	if h, ok := sourceIn(got, "queue-master", "ShippingTaskHandler.java"); !ok {
		t.Errorf("sources = %v, want the handler reached one symbol hop past the crossing", repoPaths(got))
	} else if h.Hop != 2 {
		t.Errorf("handler hop = %d, want 2", h.Hop)
	}
}

// TestGather_readsTestFilesAfterTheMechanism: a test that references the
// service is a correct hop and a poor waypoint. Within one hop the sources
// that are not tests are taken first, so a tight budget spends itself on
// the mechanism rather than on its harness.
func TestGather_readsTestFilesAfterTheMechanism(t *testing.T) {
	db := gatherDB(t)
	hitID := seedChunk(t, db, "handler.go", 0, 1, 10, "handle", "func handle() { Authorise(); Decline() }")
	// Alphabetically first, and a test.
	seedChunk(t, db, "a_test.go", 0, 1, 10, "TestAuthorise", "func Authorise() {}")
	seedSymbol(t, db, "a_test.go", "Authorise", 1)
	seedChunk(t, db, "service.go", 0, 1, 10, "Decline", "func Decline() {}")
	seedSymbol(t, db, "service.go", "Decline", 1)

	got, err := NewGatherer(db, GatherOptions{MaxHops: 1, TokenBudget: 10000}).
		Gather(context.Background(), []retrieve.Hit{hitFor(t, db, hitID)})
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}
	want := []string{"handler.go", "service.go", "a_test.go"}
	if strings.Join(paths(got), ",") != strings.Join(want, ",") {
		t.Errorf("order = %v, want %v", paths(got), want)
	}
}

// TestGather_crossesAPropertyKeyIntoEveryStageOfTheInfraRepository: the
// job reads "${acme.cron.send-digest}", the service's own defaults set it,
// and the infrastructure repository sets it once per stage. One key, three
// landings in the far repository — one chunk per stage file — which is what
// lets an answer state the value for every stage rather than for one.
func TestGather_crossesAPropertyKeyIntoEveryStageOfTheInfraRepository(t *testing.T) {
	db := gatherDB(t)
	seedRepo(t, db, "acme-service")
	seedRepo(t, db, "acme-infra")
	hitID := seedChunkIn(t, db, "acme-service", "src/main/java/acme/JobSendDigest.java", 0, 1, 20, "JobSendDigest",
		`@Scheduled(cron = "${acme.cron.send-digest}") public void run() {}`)
	seedTokenIn(t, db, "acme-service", "src/main/java/acme/JobSendDigest.java", "property", "acme.cron.send-digest", 4)
	// The code's default, in the SAME repository, which no symbol reaches.
	seedChunkIn(t, db, "acme-service", "src/main/resources/application-default.properties", 0, 1, 10, "",
		"acme.cron.send-digest=0/20 * * ? * * *\nacme.mail.processor=x\n")
	seedTokenIn(t, db, "acme-service", "src/main/resources/application-default.properties", "property", "acme.cron.send-digest", 1)
	for i, stage := range []string{"syst", "intg", "prod"} {
		p := stage + "/intranet/application.properties"
		seedChunkIn(t, db, "acme-infra", p, 0, 1, 10, "",
			"# stage "+stage+"\nacme.cron.send-digest=0 "+string(rune('0'+i))+" * ? * * *\nacme.mail.processor=x\n")
		seedTokenIn(t, db, "acme-infra", p, "property", "acme.cron.send-digest", 2)
	}
	// A symbol the properties files happen to name. The far side of a
	// property landing takes no symbol hop, so it must not arrive.
	seedChunkIn(t, db, "acme-service", "src/main/java/acme/Processor.java", 0, 1, 10, "processor",
		"class processor {}")
	seedSymbolIn(t, db, "acme-service", "src/main/java/acme/Processor.java", "processor", 1)

	got, err := NewGatherer(db, GatherOptions{MaxHops: 1, TokenBudget: 10000}).
		Gather(context.Background(), []retrieve.Hit{hitInFor(t, db, hitID)})
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}

	if d, ok := sourceIn(got, "acme-service", "src/main/resources/application-default.properties"); !ok {
		t.Errorf("sources = %v, want the repository's own defaults file reached on the key", repoPaths(got))
	} else if !strings.HasPrefix(d.Reason, "edge:property") {
		t.Errorf("defaults reason = %q", d.Reason)
	}
	if _, ok := sourceIn(got, "acme-service", "src/main/java/acme/Processor.java"); ok {
		t.Error("a property landing took a symbol hop into Processor.java")
	}

	for _, stage := range []string{"syst", "intg", "prod"} {
		s, ok := sourceIn(got, "acme-infra", stage+"/intranet/application.properties")
		if !ok {
			t.Errorf("sources = %v, want the %s stage reached across the property key", repoPaths(got), stage)
			continue
		}
		if !strings.HasPrefix(s.Reason, "edge:property acme.cron.send-digest from acme-service/") {
			t.Errorf("reason = %q, want the property key named", s.Reason)
		}
		if s.Hop != 1 {
			t.Errorf("%s hop = %d, want 1", stage, s.Hop)
		}
	}
}

// TestGatherWithin_landsOnlyInTheAskedStage: the same fixture under "in
// production". The search was narrowed to prod/; the crossing must be too,
// or the answer reports every stage after all.
func TestGatherWithin_landsOnlyInTheAskedStage(t *testing.T) {
	db := gatherDB(t)
	seedRepo(t, db, "acme-service")
	seedRepo(t, db, "acme-infra")
	hitID := seedChunkIn(t, db, "acme-service", "src/main/java/acme/JobSendDigest.java", 0, 1, 20, "JobSendDigest",
		`@Scheduled(cron = "${acme.cron.send-digest}") public void run() {}`)
	seedTokenIn(t, db, "acme-service", "src/main/java/acme/JobSendDigest.java", "property", "acme.cron.send-digest", 4)
	for _, stage := range []string{"syst", "intg", "prod"} {
		p := stage + "/intranet/application.properties"
		seedChunkIn(t, db, "acme-infra", p, 0, 1, 10, "", "acme.cron.send-digest=0 0 * ? * * *\n")
		seedTokenIn(t, db, "acme-infra", p, "property", "acme.cron.send-digest", 1)
	}

	got, err := NewGatherer(db, GatherOptions{MaxHops: 1, TokenBudget: 10000}).
		GatherWithin(context.Background(), []retrieve.Hit{hitInFor(t, db, hitID)}, retrieve.StagePrefixes{"acme-infra": "prod/"})
	if err != nil {
		t.Fatalf("GatherWithin: %v", err)
	}

	if _, ok := sourceIn(got, "acme-infra", "prod/intranet/application.properties"); !ok {
		t.Errorf("sources = %v, want the prod stage reached", repoPaths(got))
	}
	for _, other := range []string{"syst", "intg"} {
		if _, ok := sourceIn(got, "acme-infra", other+"/intranet/application.properties"); ok {
			t.Errorf("the %s stage arrived under a prod restriction", other)
		}
	}
}

func TestCrossings_orderRoutesAndDestinationsBeforeProperties(t *testing.T) {
	// The reserve was measured with routes and destinations alone; a file
	// naming twenty properties must not spend it before a queue's far side
	// is reached.
	db := gatherDB(t)
	seedRepo(t, db, "a")
	seedRepo(t, db, "b")
	fromID := seedChunkIn(t, db, "a", "A.java", 0, 1, 10, "A", "x")
	seedTokenIn(t, db, "a", "A.java", "property", "k.one", 1)
	seedTokenIn(t, db, "a", "A.java", "property", "k.two", 2)
	seedTokenIn(t, db, "a", "A.java", "destination", "q", 3)
	seedTokenIn(t, db, "a", "A.java", "route", "/r", 4)
	for _, f := range []struct{ path, kind, value string }{
		{"one.properties", "property", "k.one"},
		{"two.properties", "property", "k.two"},
		{"Consumer.java", "destination", "q"},
		{"Controller.java", "route", "/r"},
	} {
		seedChunkIn(t, db, "b", f.path, 0, 1, 10, "", f.value)
		seedTokenIn(t, db, "b", f.path, f.kind, f.value, 1)
	}
	g := NewGatherer(db, GatherOptions{MaxHops: 1, TokenBudget: 10000})
	from := Source{ChunkID: fromID, Repo: "a", Path: "A.java"}

	far, err := g.crossings(context.Background(), from)
	if err != nil {
		t.Fatalf("crossings: %v", err)
	}

	want := []string{"Controller.java", "Consumer.java", "one.properties", "two.properties"}
	if len(far) != len(want) {
		t.Fatalf("landings = %v, want %v", paths(far), want)
	}
	for i := range want {
		if far[i].Path != want[i] {
			t.Errorf("landing %d = %s, want %s (order %v)", i, far[i].Path, want[i], paths(far))
		}
	}
}

// configToConfig is an infra properties file that the search hit, sharing a
// framework key with a service's properties file: the shape that filled a live
// turn's budget with crossings nobody asked about.
func configToConfig(t *testing.T) (*sql.DB, int64) {
	t.Helper()
	db := gatherDB(t)
	seedRepo(t, db, "acme-service")
	seedRepo(t, db, "acme-infra")
	hitID := seedChunkIn(t, db, "acme-infra", "prod/intranet/application.properties", 0, 1, 10, "",
		"spring.h2.console.enabled=false\n")
	seedTokenIn(t, db, "acme-infra", "prod/intranet/application.properties", "property", "spring.h2.console.enabled", 1)
	seedChunkIn(t, db, "acme-service", "src/main/resources/application.properties", 0, 1, 10, "",
		"spring.h2.console.enabled=true\n")
	seedTokenIn(t, db, "acme-service", "src/main/resources/application.properties", "property", "spring.h2.console.enabled", 1)
	return db, hitID
}

// Config crosses to config only on a word of the question: a key sharing no
// word with it is not a reason to read another repository's settings.
func TestGather_configCrossesToConfigOnlyOnAQuestionWord(t *testing.T) {
	for _, c := range []struct {
		name     string
		question string
		want     bool
	}{
		{"a question about something else", "how is the pet count sent to the ledger", false},
		{"a question naming the key's word", "is the h2 console enabled in production", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			db, hitID := configToConfig(t)
			got, err := NewGatherer(db, GatherOptions{MaxHops: 1, TokenBudget: 10000}).
				withTerms(c.question).Gather(context.Background(), []retrieve.Hit{hitInFor(t, db, hitID)})
			if err != nil {
				t.Fatalf("Gather: %v", err)
			}
			if has := hasIn(got, "acme-service", "src/main/resources/application.properties"); has != c.want {
				t.Errorf("crossed = %v, want %v: %v", has, c.want, repoPaths(got))
			}
		})
	}
}

// Code reading a key crosses as before, whatever the question says: that is
// the measured digest case, and the code is the reason.
func TestGather_codeReadingAKeyCrossesWithoutAQuestionWord(t *testing.T) {
	db := gatherDB(t)
	seedRepo(t, db, "acme-service")
	seedRepo(t, db, "acme-infra")
	hitID := seedChunkIn(t, db, "acme-service", "src/main/java/acme/Job.java", 0, 1, 20, "Job",
		`@Scheduled(cron = "${acme.cron.send-digest}") public void run() {}`)
	seedTokenIn(t, db, "acme-service", "src/main/java/acme/Job.java", "property", "acme.cron.send-digest", 1)
	seedChunkIn(t, db, "acme-infra", "prod/intranet/application.properties", 0, 1, 10, "",
		"acme.cron.send-digest=0 5 * ? * * *\n")
	seedTokenIn(t, db, "acme-infra", "prod/intranet/application.properties", "property", "acme.cron.send-digest", 1)

	got, err := NewGatherer(db, GatherOptions{MaxHops: 1, TokenBudget: 10000}).
		withTerms("how is the pet count sent to the ledger").Gather(context.Background(), []retrieve.Hit{hitInFor(t, db, hitID)})
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}
	if !hasIn(got, "acme-infra", "prod/intranet/application.properties") {
		t.Errorf("sources = %v, want the stage file the code reads", repoPaths(got))
	}
}

// eightKeys is a near side reading or setting eight keys, each set in its own
// infra stage file of about 300 tokens: more than the crossing reserve holds.
func eightKeys(t *testing.T, nearPath string, asConfig bool) (*sql.DB, int64) {
	t.Helper()
	db := gatherDB(t)
	seedRepo(t, db, "acme-service")
	seedRepo(t, db, "acme-infra")
	var body strings.Builder
	for i := 0; i < 8; i++ {
		if asConfig {
			fmt.Fprintf(&body, "acme.key%d=1\n", i)
		} else {
			fmt.Fprintf(&body, `"${acme.key%d}" `, i)
		}
	}
	hitID := seedChunkIn(t, db, "acme-service", nearPath, 0, 1, 20, "", body.String())
	for i := 0; i < 8; i++ {
		key := fmt.Sprintf("acme.key%d", i)
		seedTokenIn(t, db, "acme-service", nearPath, "property", key, 1)
		path := fmt.Sprintf("stage%d/application.properties", i)
		seedChunkIn(t, db, "acme-infra", path, 0, 1, 10, "", key+"="+strings.Repeat("x ", 300)+"\n")
		seedTokenIn(t, db, "acme-infra", path, "property", key, 1)
	}
	return db, hitID
}

// propertySpent is what the property landings among got cost.
func propertySpent(got []Source) int {
	spent := 0
	for _, s := range got {
		if isPropertyEdge(s.Reason) {
			spent += estimateTokens(s.Text)
		}
	}
	return spent
}

// Config-to-config landings spend at most the crossing reserve: on a live
// turn they took 22.9k of 24k tokens.
func TestGather_configToConfigLandingsStopAtTheCrossingReserve(t *testing.T) {
	const budget = 6000
	db, hitID := eightKeys(t, "src/main/resources/application.properties", true)
	got, err := NewGatherer(db, GatherOptions{MaxHops: 1, TokenBudget: budget}).
		withTerms("which acme key").Gather(context.Background(), []retrieve.Hit{hitInFor(t, db, hitID)})
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}
	spent := propertySpent(got)
	if spent == 0 {
		t.Fatal("no property landing at all; the fixture no longer crosses")
	}
	if limit := budget / crossingReserve; spent > limit {
		t.Errorf("config-to-config landings spent %d tokens, want at most the reserve %d", spent, limit)
	}
}

// Run hands the search texts' words to the gatherer, not the raw question
// alone: a German question never shares a word with an English key, and the
// understanding's code terms do.
func TestPipeline_theUnderstandingsWordsReachTheCrossing(t *testing.T) {
	db, hitID := configToConfig(t)
	if _, err := db.Exec(`UPDATE repo_state SET project = 'acme'`); err != nil {
		t.Fatalf("set project: %v", err)
	}
	pm, err := projects.Load(context.Background(), db)
	if err != nil {
		t.Fatalf("projects.Load: %v", err)
	}
	reply := strings.Replace(appleTVReply, `"repos": ["peeq"]`, `"repos": []`, 1)
	reply = strings.Replace(reply, `"AirPlay"`, `"consoleEnabled"`, 1)
	p := newTestPipeline(t, withUpstream(twoStepUpstream(t, reply, "So [1].")),
		withDB(db), withSearch(&fakeSearch{hits: []retrieve.Hit{hitInFor(t, db, hitID)}}), withRouter(&fakeRouter{projects: pm}))

	answer, _, err := p.Run(context.Background(), "Ist die Konsole in Produktion aktiviert?", //nolint:misspell // German question
		AudienceDev, LanguageEN, Thread{}, Events{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	crossed := false
	for _, s := range answer.Sources {
		if s.Repo == "acme-service" {
			crossed = true
		}
	}
	if !crossed {
		t.Error("the code terms name the key's words, and the crossing was still refused")
	}
}
