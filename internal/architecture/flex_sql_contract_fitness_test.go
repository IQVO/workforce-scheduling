package architecture

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// The sensors of the flex offers read the Go layers (flex_independence_fitness_test.go); these read what Go cannot show them: the
// migration, the SQL of the Postgres adapter and the property names of the two contracts. No wage, cost, score or performance
// column, statement or property exists in the flex offers, whatever the layer that says it.

var sqlComment = regexp.MustCompile(`(?m)--.*$|(?m)//.*$`)

// bannedWords returns the banned words that the text names as whole words (an underscore or any non-letter ends a word, so
// `performance_score` holds two and `separate` none), with the comments of SQL and Go left out.
func bannedWords(name, text string) []string {
	var found []string
	words := map[string]bool{}
	for _, w := range regexp.MustCompile(`[a-zA-Z]+`).FindAllString(sqlComment.ReplaceAllString(text, ""), -1) {
		words[strings.ToLower(w)] = true
	}
	for _, b := range flexBanned {
		if words[b] {
			found = append(found, name+": names "+b)
		}
	}
	return found
}

// propertyNames collects the names under every `properties` of a decoded schema, at any depth.
func propertyNames(node any) []string {
	var out []string
	switch n := node.(type) {
	case map[string]any:
		for k, v := range n {
			if k == "properties" {
				if props, ok := v.(map[string]any); ok {
					for name := range props {
						out = append(out, name)
					}
				}
			}
			out = append(out, propertyNames(v)...)
		}
	case []any:
		for _, v := range n {
			out = append(out, propertyNames(v)...)
		}
	}
	return out
}

// flexSchemaProperties returns the property names of the schemas of the flex offers in a contract: those of the components whose
// name holds the prefix (the requests are OpenFlexOfferRequest and AcceptFlexOfferRequest).
func flexSchemaProperties(src []byte, prefix string) ([]string, error) {
	var doc map[string]any
	if err := yaml.Unmarshal(src, &doc); err != nil {
		return nil, err
	}
	comps, _ := doc["components"].(map[string]any)
	schemas, _ := comps["schemas"].(map[string]any)
	var out []string
	for name, schema := range schemas {
		if strings.Contains(name, prefix) {
			out = append(out, propertyNames(schema)...)
		}
	}
	return out, nil
}

func TestNoWageCostOrPerformanceNamesTheMigrationTheSQLOrTheContractsOfTheFlexOffers(t *testing.T) {
	texts := 0
	for _, glob := range []string{
		filepath.Join("..", "..", "migrations", "*_flex_offers.*.sql"),
		filepath.Join("..", "adapters", "outbound", "postgres", "flex*.go"),
	} {
		texts += checkFlexSQLFiles(t, glob)
	}
	if texts < 4 {
		t.Fatalf("the sensor looked at %d files: it is not looking where the flex SQL is", texts)
	}
	for file, prefix := range map[string]string{"openapi.yaml": "Flex", "asyncapi.yaml": "FlexOffer"} {
		checkFlexContract(t, file, prefix)
	}
}

// checkFlexSQLFiles reports the banned words of the non-test files of the glob and returns how many files it read.
func checkFlexSQLFiles(t *testing.T, glob string) int {
	t.Helper()
	paths, err := filepath.Glob(glob)
	if err != nil {
		t.Fatal(err)
	}
	read := 0
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		read++
		for _, f := range bannedWords(path, string(src)) {
			t.Errorf("%s (ADR 0019: no wage, cost or performance is an input of a flex offer)", f)
		}
	}
	return read
}

// checkFlexContract reports the banned words among the property names of the flex schemas of one contract.
func checkFlexContract(t *testing.T, file, prefix string) {
	t.Helper()
	src, err := os.ReadFile(filepath.Join("..", "..", "apis", file))
	if err != nil {
		t.Fatal(err)
	}
	props, err := flexSchemaProperties(src, prefix)
	if err != nil {
		t.Fatal(err)
	}
	if len(props) < 10 {
		t.Fatalf("%s: the sensor read %d properties of the flex schemas: it is not looking where they are", file, len(props))
	}
	for _, p := range props {
		for _, f := range bannedWords(file+" property "+p, p) {
			t.Errorf("%s (ADR 0019)", f)
		}
	}
}

func TestTheFlexSQLAndContractSensorFindsEveryWayAcross(t *testing.T) {
	for name, c := range map[string]struct {
		text string
		want int
	}{
		"a score column":         {"ALTER TABLE flex_offers ADD performance_score int;", 2},
		"a wage in a statement":  {"SELECT hourly_wage FROM flex_offers", 1},
		"a word inside a word":   {"SELECT separate, operate FROM flex_offers", 0},
		"only a comment says it": {"-- no wage, no cost\nSELECT id FROM flex_offers", 0},
		"a Go comment says it":   {"// no score\nconst q = `SELECT id`", 0},
		"a quoted cost":          {"INSERT INTO flex_offers (cost) VALUES (1)", 1},
	} {
		if got := bannedWords("x", c.text); len(got) != c.want {
			t.Errorf("%s: found %v, want %d", name, got, c.want)
		}
	}
	props, err := flexSchemaProperties([]byte("components:\n  schemas:\n    FlexOffer:\n      type: object\n      properties:\n        heads: {type: integer}\n        nested:\n          type: object\n          properties:\n            score: {type: integer}\n    Other:\n      properties:\n        wage: {type: integer}\n"), "Flex")
	if err != nil || len(props) != 3 {
		t.Fatalf("properties = %v, %v: want the three of FlexOffer and none of Other", props, err)
	}
}
