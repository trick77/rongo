package edges

import (
	"context"
	"testing"
)

// stepOf returns how a file was reached, or "" if it was not.
func stepOf(got []Reached, repo, path string) Step {
	for _, r := range got {
		if r.Repo == repo && r.Path == path {
			return r.Step
		}
	}
	return ""
}

func TestReachTakesOneStepInlandBeforeCrossing(t *testing.T) {
	// Given: the controller mentions its configuration class, and only the
	// configuration class carries the route.
	db := edgeDB(t, "orders", "payment")
	seedFileWithTokens(t, db, "orders", "OrdersController.java",
		"class OrdersController { OrdersConfigurationProperties config; }",
		[]string{"OrdersController"}, nil)
	seedFileWithTokens(t, db, "orders", "OrdersConfigurationProperties.java",
		"class OrdersConfigurationProperties { paymentUri }",
		[]string{"OrdersConfigurationProperties"},
		[]Token{{Kind: KindRoute, Value: "/paymentAuth", Line: 12}})
	seedFileWithTokens(t, db, "payment", "transport.go",
		"func MakeHTTPHandler() { }",
		[]string{"MakeHTTPHandler"},
		[]Token{{Kind: KindRoute, Value: "/paymentAuth", Line: 29}})

	// When
	got, err := Reach(context.Background(), db, "orders", "OrdersController.java")
	if err != nil {
		t.Fatalf("Reach: %v", err)
	}

	// Then: the config file as an in-repo hop, and the far service across it.
	if s := stepOf(got, "orders", "OrdersConfigurationProperties.java"); s != StepInRepoBefore {
		t.Errorf("the configuration class was reached as %q, want %q", s, StepInRepoBefore)
	}
	if s := stepOf(got, "payment", "transport.go"); s != StepEdge {
		t.Errorf("the far service was reached as %q, want %q", s, StepEdge)
	}
}

func TestReachTakesOneStepInlandAfterCrossing(t *testing.T) {
	// Given: the far side's literal is in a configuration class, and the file
	// that does the work carries none — it is only named by that class.
	db := edgeDB(t, "shipping", "queue-master")
	seedFileWithTokens(t, db, "shipping", "ShippingController.java", "convertAndSend", nil,
		[]Token{{Kind: KindDestination, Value: "shipping-task", Line: 40}})
	seedFileWithTokens(t, db, "queue-master", "ConsumerConfiguration.java",
		"class ConsumerConfiguration { ShippingTaskHandler handler; }",
		[]string{"ConsumerConfiguration"},
		[]Token{{Kind: KindDestination, Value: "shipping-task", Line: 15}})
	seedFileWithTokens(t, db, "queue-master", "ShippingTaskHandler.java",
		"class ShippingTaskHandler { handleMessage }",
		[]string{"ShippingTaskHandler"}, nil)

	// When
	got, err := Reach(context.Background(), db, "shipping", "ShippingController.java")
	if err != nil {
		t.Fatalf("Reach: %v", err)
	}

	// Then
	if s := stepOf(got, "queue-master", "ConsumerConfiguration.java"); s != StepEdge {
		t.Errorf("the crossing landed as %q, want %q", s, StepEdge)
	}
	if s := stepOf(got, "queue-master", "ShippingTaskHandler.java"); s != StepInRepoAfter {
		t.Errorf("the handler was reached as %q, want %q", s, StepInRepoAfter)
	}
}

func TestReachRecordsTheTokenItCrossedOn(t *testing.T) {
	// Given: one boundary.
	db := edgeDB(t, "a", "b")
	seedFileWithTokens(t, db, "a", "A.java", "a", nil,
		[]Token{{Kind: KindDestination, Value: "orders-events", Line: 3}})
	seedFileWithTokens(t, db, "b", "B.java", "b", nil,
		[]Token{{Kind: KindDestination, Value: "orders-events", Line: 9}})

	// When
	got, err := Reach(context.Background(), db, "a", "A.java")
	if err != nil {
		t.Fatalf("Reach: %v", err)
	}

	// Then: the trail says what carried it, which is what an answer has to be
	// able to explain.
	for _, r := range got {
		if r.Repo == "b" {
			if r.Via != "orders-events" || r.Kind != KindDestination || r.Through != "A.java" {
				t.Fatalf("the trail is not readable: %+v", r)
			}
			return
		}
	}
	t.Fatal("the boundary was not crossed")
}
