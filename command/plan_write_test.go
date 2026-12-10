package command

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/privateerproj/privateer-sdk/pluginkit"
)

func targetPlans() []TargetPlan {
	return []TargetPlan{
		{Target: "a", Plugin: "ns/p", Plan: &pluginkit.Plan{Plugin: "p", Target: "a", Catalogs: []pluginkit.CatalogPlan{{
			Catalog: "cat", Requirements: []pluginkit.RequirementPlan{
				{Control: "C1", Requirement: "C1.1", Status: pluginkit.PlanRuns, Steps: []string{"s"}},
				{Control: "C1", Requirement: "C1.2", Status: pluginkit.PlanNotApplicable, Reason: "applies to x; the run requests y"},
			}}}}},
		{Target: "b", Plugin: "ns/old", Error: "its plugin has no plan subcommand"},
		{Target: "c", Plugin: "ns/p", Plan: &pluginkit.Plan{Plugin: "p", Target: "c", Catalogs: []pluginkit.CatalogPlan{{
			Catalog: "cat", Requirements: []pluginkit.RequirementPlan{{Control: "C1", Requirement: "C1.1", Status: pluginkit.PlanInvalid, Reason: "r"}}}}}},
	}
}

func TestWriteTargetPlansText(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteTargetPlansText(&buf, targetPlans()); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{
		"Plan for a with p\n",
		"cat: 1 runs, 1 not applicable, 0 no steps, 0 invalid\n",
		"\nb (ns/old): no plan: its plugin has no plan subcommand\n",
		"Plan for c with p\n",
		"\n3 targets: 1 runs, 1 not applicable, 0 no steps, 1 invalid\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output is missing %q:\n%s", want, out)
		}
	}
	if strings.Index(out, "Plan for a") > strings.Index(out, "b (ns/old)") || strings.Index(out, "b (ns/old)") > strings.Index(out, "Plan for c") {
		t.Errorf("targets are out of order:\n%s", out)
	}
}

func TestWriteTargetPlansText_OneTarget(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteTargetPlansText(&buf, targetPlans()[:1]); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(buf.String(), "\n1 target: 1 runs, 1 not applicable, 0 no steps, 0 invalid\n") {
		t.Errorf("output:\n%s", buf.String())
	}
}

type failAfter struct{ n int }

func (f *failAfter) Write(p []byte) (int, error) {
	if f.n <= 0 {
		return 0, errors.New("disk full")
	}
	f.n--
	return len(p), nil
}

func TestWriteTargetPlansText_WriteError(t *testing.T) {
	for n := 0; n < 4; n++ {
		if err := WriteTargetPlansText(&failAfter{n: n}, targetPlans()); err == nil {
			t.Errorf("no error when the writer fails after %d writes", n)
		}
	}
}

func TestWriteTargetPlansJSON(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteTargetPlansJSON(&buf, targetPlans()); err != nil {
		t.Fatal(err)
	}
	var back []TargetPlan
	if err := json.Unmarshal(buf.Bytes(), &back); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, buf.String())
	}
	if len(back) != 3 || back[1].Error == "" || back[1].Plan != nil || back[2].Plan.Catalogs[0].Requirements[0].Status != pluginkit.PlanInvalid {
		t.Errorf("round trip = %+v", back)
	}
	if !strings.Contains(buf.String(), "\n  {\n    \"target\": \"a\",\n    \"plugin\": \"ns/p\",\n    \"plan\": {") {
		t.Errorf("want indented JSON with target, plugin, plan:\n%s", buf.String())
	}
}

func TestWriteTargetPlansJSON_NoTargets(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteTargetPlansJSON(&buf, nil); err != nil {
		t.Fatal(err)
	}
	if buf.String() != "[]\n" {
		t.Errorf("no targets = %q, want []", buf.String())
	}
}
