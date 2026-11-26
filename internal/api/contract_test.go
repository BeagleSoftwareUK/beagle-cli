package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// testdata/openapi.json is docs/api/openapi.yaml from the beagle_crm
// repository, converted to JSON. Every fixture the other tests decode is
// checked against it here, so the fixtures cannot drift from what the server
// promises. To update: copy the new description in and re-record the fixtures.

func compileResponseSchema(t *testing.T, method, path string, status int) *jsonschema.Schema {
	t.Helper()
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(fixture(t, "openapi")))
	if err != nil {
		t.Fatal(err)
	}
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	if err := c.AddResource("openapi.json", doc); err != nil {
		t.Fatal(err)
	}
	escape := strings.NewReplacer("~", "~0", "/", "~1").Replace
	pointer := fmt.Sprintf("#/paths/%s/%s/responses/%d", escape(path), method, status)

	// A response may be written in place or be a reference to a shared one.
	// Path items also hold a parameters list, so each is decoded loosely.
	var spec struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(fixture(t, "openapi"), &spec); err != nil {
		t.Fatal(err)
	}
	var operation struct {
		Responses map[string]struct {
			Ref string `json:"$ref"`
		} `json:"responses"`
	}
	if err := json.Unmarshal(spec.Paths[path][method], &operation); err != nil {
		t.Fatalf("the API description has no %s %s: %v", method, path, err)
	}
	response, ok := operation.Responses[fmt.Sprint(status)]
	if !ok {
		t.Fatalf("the API description has no %d response for %s %s", status, method, path)
	}
	if response.Ref != "" {
		pointer = response.Ref
	}
	pointer += "/content/" + escape("application/json") + "/schema"
	schema, err := c.Compile("openapi.json" + pointer)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	return schema
}

func TestFixturesMatchTheAPIDescription(t *testing.T) {
	var index map[string]struct {
		Method string `json:"method"`
		Path   string `json:"path"`
		Status int    `json:"status"`
	}
	if err := json.Unmarshal(fixture(t, "index"), &index); err != nil {
		t.Fatal(err)
	}
	if len(index) < 13 {
		t.Fatalf("only %d fixtures are indexed", len(index))
	}
	for name, entry := range index {
		schema := compileResponseSchema(t, entry.Method, entry.Path, entry.Status)
		value, err := jsonschema.UnmarshalJSON(bytes.NewReader(fixture(t, name)))
		if err != nil {
			t.Fatal(err)
		}
		if err := schema.Validate(value); err != nil {
			t.Errorf("%s does not match %s %s:\n%v", name, entry.Method, entry.Path, err)
		}
	}
}

// The check above is only worth something if it can fail.
func TestTheContractCheckRejectsAWrongAnswer(t *testing.T) {
	schema := compileResponseSchema(t, "get", "/tasks/{id}", 200)
	var body map[string]any
	if err := json.Unmarshal(fixture(t, "task"), &body); err != nil {
		t.Fatal(err)
	}
	body["data"].(map[string]any)["lock_version"] = "three"
	if schema.Validate(body) == nil {
		t.Fatal("a task with a text lock_version passed the contract check")
	}
}
