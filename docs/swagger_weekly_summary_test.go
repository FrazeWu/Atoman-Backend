package docs

import (
	"encoding/json"
	"os"
	"testing"
)

func TestWeeklySummarySwaggerDocumentsEndpoint(t *testing.T) {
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
	operation, ok := spec.Paths["/api/v1/notifications/weekly"]["get"]
	if !ok {
		t.Fatal("missing Swagger operation GET /api/v1/notifications/weekly")
	}
	if !hasDocumentedSuccessSchema(operation) {
		t.Fatal("GET /api/v1/notifications/weekly has no success response schema")
	}
}
