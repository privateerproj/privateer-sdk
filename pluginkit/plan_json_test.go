package pluginkit

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestWritePlanJSON_RoundTrips(t *testing.T) {
	var buf bytes.Buffer
	p := samplePlan()
	if err := WritePlanJSON(&buf, p); err != nil {
		t.Fatal(err)
	}
	var back Plan
	if err := json.Unmarshal(buf.Bytes(), &back); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, buf.String())
	}
	if !reflect.DeepEqual(back, p) {
		t.Errorf("round trip:\n got %+v\nwant %+v", back, p)
	}
	if !strings.HasSuffix(buf.String(), "}\n") || !strings.Contains(buf.String(), "\n  \"plugin\": \"scanner\",\n") {
		t.Errorf("want indented JSON ending in a newline:\n%s", buf.String())
	}
}

func TestWritePlanJSON_KeepsHTMLCharacters(t *testing.T) {
	var buf bytes.Buffer
	if err := WritePlanJSON(&buf, Plan{Error: "a <b> & c"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), `"error": "a <b> & c"`) {
		t.Errorf("HTML characters were escaped:\n%s", buf.String())
	}
}

func TestWritePlanJSON_WriteError(t *testing.T) {
	if err := WritePlanJSON(failingWriter{}, samplePlan()); err == nil {
		t.Error("no error from a failing writer")
	}
}
