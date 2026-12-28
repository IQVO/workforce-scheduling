package a2a

import (
	"encoding/json"
	"flag"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
)

const testAgentURL = "http://workforce-scheduling-a2a.warehouse-systems.svc.cluster.local:8093/"

var update = flag.Bool("update", false, "rewrite testdata/agent_card.golden.json")

func testCard() *a2a.AgentCard { return Card(Config{AgentURL: testAgentURL, Version: "1.0.0"}) }

// The skill ids are a contract other contexts program against: this is the whole list, in this order. A third id, a renamed
// one or a publish skill fails here before anything else does.
// publishVerb finds the verb in a description; "published" and "publishedHeads" are facts of the roster and are not it.
var publishVerb = regexp.MustCompile(`(?i)\bpublish(es)?\b`)

var wantSkillIDs = []string{"coverage_status", "attendance_status"}

func TestCardShape(t *testing.T) {
	card := testCard()
	if card.Name != "workforce-scheduling" {
		t.Errorf("card name = %q", card.Name)
	}
	if len(card.SupportedInterfaces) != 1 {
		t.Fatalf("card has %d interfaces, want 1", len(card.SupportedInterfaces))
	}
	if iface := card.SupportedInterfaces[0]; iface.URL != testAgentURL || iface.ProtocolBinding != a2a.TransportProtocolJSONRPC {
		t.Errorf("interface = %+v, want JSONRPC at the configured agent URL", iface)
	}
	if card.Capabilities.Streaming || card.Capabilities.PushNotifications {
		t.Error("streaming and push must not be advertised: this is a message-only agent")
	}
	if card.SecuritySchemes != nil || card.SecurityRequirements != nil {
		t.Error("the card declares no security schemes: every endpoint of the fleet is unauthenticated")
	}
	if card.Provider == nil || card.Provider.Org != "IQVO" {
		t.Errorf("provider = %+v, want IQVO", card.Provider)
	}
}

// The public URL is the one the composition root was given, whatever it is: the card never invents one and never falls back
// to a local address.
func TestCardAdvertisesTheConfiguredURLAndNeverALocalOne(t *testing.T) {
	for _, u := range []string{
		testAgentURL, "https://agents.example.com/api/a2a/workforce-scheduling", "http://workforce-scheduling-a2a.other-ns.svc.cluster.local:8093/a2a",
	} {
		card := Card(Config{AgentURL: u, Version: "9"})
		if got := card.SupportedInterfaces[0].URL; got != u {
			t.Errorf("card URL = %q, want %q", got, u)
		}
		if card.Version != "9" {
			t.Errorf("card version = %q", card.Version)
		}
		raw, _ := json.Marshal(card)
		for _, local := range []string{"localhost", "127.0.0.1", "0.0.0.0", "[::1]"} {
			if strings.Contains(string(raw), local) {
				t.Errorf("the card for %s mentions %s", u, local)
			}
		}
	}
	if _, err := url.Parse(testCard().SupportedInterfaces[0].URL); err != nil {
		t.Fatal(err)
	}
}

func TestCardSkillIDsAreStableAndCurated(t *testing.T) {
	var got []string
	for _, s := range testCard().Skills {
		got = append(got, s.ID)
	}
	if !slices.Equal(got, wantSkillIDs) {
		t.Fatalf("skill ids = %v, want %v (curated: two goal-shaped skills, not one per endpoint)", got, wantSkillIDs)
	}
}

// No skill of the card can change anything: each is tagged read, none write, none carries a verb of a command in its id or
// name, and every example is valid under the strict decoder the executor uses and names its own skill.
func TestCardCarriesNoWriteSkillAndItsExamplesAreTruthful(t *testing.T) {
	for _, s := range testCard().Skills {
		if !containsTag(s.Tags, "read") || containsTag(s.Tags, "write") {
			t.Errorf("skill %q must be tagged read and never write, tags = %v", s.ID, s.Tags)
		}
		checkNoCommandVerb(t, s)
		if s.Name == "" || s.Description == "" || len(s.Examples) == 0 {
			t.Errorf("skill %q lacks a name, description or example", s.ID)
		}
		for _, ex := range s.Examples {
			checkExample(t, s.ID, ex)
		}
	}
}

// checkNoCommandVerb fails when the id or the name of a skill holds the verb of a command, or its description says it publishes.
func checkNoCommandVerb(t *testing.T, s a2a.AgentSkill) {
	t.Helper()
	writeVerbs := []string{
		"publish", "assign", "unassign", "approve", "decline", "accept", "close", "open", "cancel", "request", "define", "register", "grant", "revoke",
		"declare", "create", "update", "delete", "set", "put", "post", "propose", "reschedule", "schedule",
	}
	for _, word := range strings.FieldsFunc(strings.ToLower(s.ID+"_"+s.Name), func(r rune) bool { return r == '_' || r == ' ' || r == '-' }) {
		if slices.Contains(writeVerbs, word) {
			t.Errorf("skill %q carries the verb %q of a command", s.ID, word)
		}
	}
	if publishVerb.MatchString(s.Description) {
		t.Errorf("skill %q describes a publication: %s", s.ID, s.Description)
	}
}

// checkExample fails when an example is not valid under the strict decoder, names another skill or carries arguments the skill refuses.
func checkExample(t *testing.T, id, example string) {
	t.Helper()
	var req skillRequest
	if err := decodeStrict([]byte(example), &req); err != nil {
		t.Errorf("skill %q example is not valid under the strict decoder: %v", id, err)
		return
	}
	if req.Skill != id {
		t.Errorf("skill %q example names skill %q", id, req.Skill)
	}
	if err := decodeArgsFor(id, req.Arguments); err != nil {
		t.Errorf("skill %q example arguments are rejected by its own decoder: %v", id, err)
	}
}

func decodeArgsFor(skill string, raw json.RawMessage) error {
	switch skill {
	case skillCoverageStatus:
		return decodeStrict(raw, &coverageStatusArgs{})
	case skillAttendanceStatus:
		return decodeStrict(raw, &attendanceStatusArgs{})
	}
	return nil
}

func containsTag(tags []string, want string) bool { return slices.Contains(tags, want) }

func TestCardSerializable(t *testing.T) {
	raw, err := json.Marshal(testCard())
	if err != nil {
		t.Fatalf("marshal card: %v", err)
	}
	var back a2a.AgentCard
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatalf("card JSON does not round-trip: %v", err)
	}
	if back.Name != "workforce-scheduling" || len(back.Skills) != len(wantSkillIDs) {
		t.Errorf("round-tripped card = %q with %d skills", back.Name, len(back.Skills))
	}
}

// The card is pinned byte for byte (the fleet card index reads it): `go test ./internal/adapters/inbound/a2a -run Golden
// -update` rewrites it, and the diff is the review.
func TestCardMatchesItsGolden(t *testing.T) {
	raw, err := json.MarshalIndent(testCard(), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	raw = append(raw, '\n')
	const path = "testdata/agent_card.golden.json"
	if *update {
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v (run with -update)", path, err)
	}
	if string(want) != string(raw) {
		t.Fatalf("the card changed; review the diff and run with -update:\n%s", raw)
	}
}

// The seam of the agent is the reads and nothing else: every method of Reads is a Get or a List, so no use case that changes
// state can be named through it, and the set is exactly this one.
func TestTheReadsSeamHoldsOnlyGetsAndLists(t *testing.T) {
	want := []string{"GetFlexOffer", "GetSchedule", "GetTimeOff", "ListAdherence", "ListCoverage", "ListFlexOffers", "ListTimeOff"}
	typ := reflect.TypeFor[Reads]()
	var got []string
	for i := range typ.NumMethod() {
		name := typ.Method(i).Name
		got = append(got, name)
		if !strings.HasPrefix(name, "Get") && !strings.HasPrefix(name, "List") {
			t.Errorf("Reads.%s is not a read", name)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("Reads = %v, want %v", got, want)
	}
	if reflect.TypeFor[Deps]().NumField() != 1 {
		t.Fatalf("Deps holds %d fields: the reads are the one dependency", reflect.TypeFor[Deps]().NumField())
	}
}
