package docs

import (
	"encoding/json"
	"os"
	"testing"
)

func TestModerationQueueSwaggerDocumentsEndpoints(t *testing.T) {
	raw, err := os.ReadFile("swagger.json")
	if err != nil {
		t.Fatalf("read swagger.json: %v", err)
	}
	var spec struct {
		Paths map[string]map[string]swaggerOperation `json:"paths"`
	}
	if err := json.Unmarshal(raw, &spec); err != nil {
		t.Fatalf("parse swagger.json: %v", err)
	}
	expected := map[string]string{
		"/api/v1/admin/moderation/queue":                           "get",
		"/api/v1/admin/moderation/counts":                          "get",
		"/api/v1/admin/moderation/queue/{kind}/{reportID}/resolve": "post",
	}
	for path, method := range expected {
		operation, ok := spec.Paths[path][method]
		if !ok {
			t.Errorf("missing Swagger operation %s %s", method, path)
			continue
		}
		if !hasDocumentedSuccessSchema(operation) {
			t.Errorf("Swagger operation %s %s has no success response schema", method, path)
		}
	}
}
