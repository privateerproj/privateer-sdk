package pluginkit

import (
	"encoding/json"
	"testing"
)

// The plan's JSON field names are a contract for scripts and for pvtr, which
// reads a plugin's plan: pin them.
func TestPlan_JSONShape(t *testing.T) {
	p := Plan{
		Plugin: "p", PluginVersion: "1.0.0", Target: "svc", Applicability: []string{"a"}, UnusedApplicability: []string{"z"},
		Requested: []string{"c"}, Available: []string{"c", "d"},
		Catalogs: []CatalogPlan{{Catalog: "c", Requested: "c", Requirements: []RequirementPlan{{
			Control: "C01", ControlTitle: "Title", Requirement: "C01.TR01", Text: "MUST", Applicability: []string{"a"},
			Status: PlanNotApplicable, Result: "Not Applicable", Reason: "why", Steps: []string{"s"},
		}}}},
		Skipped: []SkippedCatalog{{Requested: "x", Reason: catalogNotFound}},
		Error:   "stop",
	}
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"plugin":"p","plugin-version":"1.0.0","target":"svc","applicability":["a"],"unused-applicability":["z"],"requested-catalogs":["c"],` +
		`"available-catalogs":["c","d"],"catalogs":[{"catalog":"c","requested":"c","requirements":[{"control":"C01",` +
		`"control-title":"Title","requirement":"C01.TR01","text":"MUST","applicability":["a"],"status":"not-applicable",` +
		`"result":"Not Applicable","reason":"why","steps":["s"]}]}],"skipped-catalogs":[{"requested":"x",` +
		`"reason":"not found"}],"error":"stop"}`
	if string(data) != want {
		t.Errorf("JSON:\n got %s\nwant %s", data, want)
	}

	var back Plan
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	if back.Catalogs[0].Requirements[0].Status != PlanNotApplicable || back.Skipped[0].Reason != catalogNotFound {
		t.Errorf("round trip: %+v", back)
	}
}

func TestPlan_JSONOmitsEmpty(t *testing.T) {
	data, err := json.Marshal(Plan{Plugin: "p", Target: "t"})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"plugin":"p","target":"t","applicability":null,"requested-catalogs":null,"available-catalogs":null,"catalogs":null}`
	if string(data) != want {
		t.Errorf("JSON:\n got %s\nwant %s", data, want)
	}
}
