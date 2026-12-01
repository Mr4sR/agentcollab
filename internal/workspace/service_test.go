package workspace

import "testing"

func TestSlugify(t *testing.T) {
	cases := map[string]string{
		"AgentCollab Labs": "agentcollab-labs",
		"  spaces  ":       "spaces",
		"Ünïcode Çafé":     "unicode-cafe",
		"Café & Bar":       "cafe-bar",
		"":                 "workspace",
		"---":              "workspace",
	}
	for in, want := range cases {
		if got := Slugify(in); got != want {
			t.Errorf("Slugify(%q)=%q want %q", in, got, want)
		}
	}
}

func TestValidSlug(t *testing.T) {
	valid := []string{"ab", "agent-collab", "team-1-platform"}
	invalid := []string{"a", "Agent-Collab", "team_collab", "-lead", "trail-", "double--dash", ""}
	for _, s := range valid {
		if !ValidSlug(s) {
			t.Errorf("%q should be valid", s)
		}
	}
	for _, s := range invalid {
		if ValidSlug(s) {
			t.Errorf("%q should be invalid", s)
		}
	}
}