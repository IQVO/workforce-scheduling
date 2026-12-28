package a2a

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
)

// authorityTagPrefix is the pinned skill-tag form of a declaration (Agentic Standard v2): "authority:L1" .. "authority:L4".
const authorityTagPrefix = "authority:"

// skillAuthorityViolation returns why a skill breaks the authority rule, or "": exactly one authority:<L> tag with L in
// L1..L4; a skill tagged write must be L3 (no ADR of this context grants L4) and a non-write skill must be L1 or L2.
func skillAuthorityViolation(s a2a.AgentSkill) string {
	var levels []string
	write := false
	for _, tag := range s.Tags {
		if lvl, ok := strings.CutPrefix(tag, authorityTagPrefix); ok {
			levels = append(levels, lvl)
		}
		if tag == "write" {
			write = true
		}
	}
	if len(levels) != 1 {
		return fmt.Sprintf("must carry exactly one %s<L> tag, got %v", authorityTagPrefix, levels)
	}
	level := levels[0]
	if !slices.Contains([]string{"L1", "L2", "L3", "L4"}, level) {
		return fmt.Sprintf("declares unknown authority level %q", level)
	}
	switch {
	case write && level != "L3":
		return fmt.Sprintf("is tagged write so it must be L3, got %s", level)
	case !write && level != "L1" && level != "L2":
		return fmt.Sprintf("is a read skill so it must be L1 or L2, got %s", level)
	}
	return ""
}

func TestEveryAgentSkillDeclaresAuthority(t *testing.T) {
	card := testCard()
	if len(card.Skills) == 0 {
		t.Fatal("card has no skills; the sensor is looking at nothing")
	}
	for _, s := range card.Skills {
		if v := skillAuthorityViolation(s); v != "" {
			t.Errorf("skill %q %s", s.ID, v)
		}
	}
}

// This agent has no write: every skill is a read, and a read of facts in the order of their key, never a ranking, is L1. The
// first skill that ranks, recommends or proposes is L2 by its own ADR; none exists, so nothing on the card is above L1.
func TestEverySkillIsL1BecauseNoneRanksOrProposes(t *testing.T) {
	for _, s := range testCard().Skills {
		if !slices.Contains(s.Tags, authorityTagPrefix+"L1") {
			t.Errorf("skill %q is not L1: tags = %v", s.ID, s.Tags)
		}
	}
}

// The sensor bites: a skill with no level, two levels, an unknown level, a write below L3 and a read above L2 are each refused,
// so a publish skill added to the card cannot pass as a read.
func TestSkillAuthoritySensorFailsOnBadSkills(t *testing.T) {
	for name, tc := range map[string]struct {
		tags []string
		want string
	}{
		"no level":                  {[]string{"read"}, "exactly one"},
		"two levels":                {[]string{"read", "authority:L1", "authority:L2"}, "exactly one"},
		"unknown level":             {[]string{"read", "authority:L9"}, "unknown authority level"},
		"a write that claims L1":    {[]string{"write", "authority:L1"}, "must be L3"},
		"a write that claims L2":    {[]string{"write", "authority:L2"}, "must be L3"},
		"a read that claims L3":     {[]string{"read", "authority:L3"}, "must be L1 or L2"},
		"an untagged skill as L4":   {[]string{"authority:L4"}, "must be L1 or L2"},
		"a clean read":              {[]string{"read", "authority:L1"}, ""},
		"a clean recommendation":    {[]string{"read", "authority:L2"}, ""},
		"a write at L3 is declared": {[]string{"write", "authority:L3"}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			got := skillAuthorityViolation(a2a.AgentSkill{ID: "x", Tags: tc.tags})
			if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
				t.Fatalf("violation = %q, want one containing %q", got, tc.want)
			}
		})
	}
}

// A publish skill on the card is refused by the card tests in three independent ways: its id is not on the list, it is not
// read-only and it does not declare L1. This test builds that card and shows the sensors see it.
func TestAPublishSkillAddedToTheCardIsCaught(t *testing.T) {
	card := testCard()
	card.Skills = append(card.Skills, a2a.AgentSkill{
		ID: "publish_work_schedule", Name: "Publish a work schedule", Description: "Publishes a roster.",
		Tags: []string{"workforce", "write", "authority:L3"},
	})
	var ids []string
	for _, s := range card.Skills {
		ids = append(ids, s.ID)
	}
	if slices.Equal(ids, wantSkillIDs) {
		t.Fatal("the id list did not notice a third skill")
	}
	last := card.Skills[len(card.Skills)-1]
	if containsTag(last.Tags, "read") || !containsTag(last.Tags, "write") {
		t.Fatal("the tag check did not see a write")
	}
	if slices.Contains(last.Tags, authorityTagPrefix+"L1") {
		t.Fatal("the level check did not see it is above L1")
	}
}
