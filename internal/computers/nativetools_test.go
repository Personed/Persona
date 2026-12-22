package computers

import (
	"encoding/json"
	"testing"
)

func TestStripBrowserSession(t *testing.T) {
	schema := stripBrowserSessionSchema(json.RawMessage(`{"type":"object","properties":{"session":{"type":"string"},"url":{"type":"string"}},"required":["session","url"]}`))
	var decoded struct {
		Properties map[string]any `json:"properties"`
		Required   []string       `json:"required"`
	}
	if err := json.Unmarshal(schema, &decoded); err != nil {
		t.Fatal(err)
	}
	if _, ok := decoded.Properties["session"]; ok {
		t.Fatalf("session schema survived: %s", schema)
	}
	if len(decoded.Required) != 1 || decoded.Required[0] != "url" {
		t.Fatalf("required = %v", decoded.Required)
	}
	args := stripBrowserSessionArguments(json.RawMessage(`{"session":"default","url":"https://example.com"}`))
	if string(args) != `{"url":"https://example.com"}` {
		t.Fatalf("arguments = %s", args)
	}
}
