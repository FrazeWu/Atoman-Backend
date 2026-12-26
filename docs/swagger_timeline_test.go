package docs

import (
	"encoding/json"
	"os"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestTimelineSwaggerContracts(t *testing.T) {
	documents := map[string]map[string]any{}
	jsonBytes, err := os.ReadFile("swagger.json")
	if err != nil {
		t.Fatalf("read swagger.json: %v", err)
	}
	var jsonDocument map[string]any
	if err := json.Unmarshal(jsonBytes, &jsonDocument); err != nil {
		t.Fatalf("parse swagger.json: %v", err)
	}
	documents["json"] = jsonDocument

	yamlBytes, err := os.ReadFile("swagger.yaml")
	if err != nil {
		t.Fatalf("read swagger.yaml: %v", err)
	}
	var yamlDocument map[string]any
	if err := yaml.Unmarshal(yamlBytes, &yamlDocument); err != nil {
		t.Fatalf("parse swagger.yaml: %v", err)
	}
	documents["yaml"] = yamlDocument

	expectedPaths := []struct {
		path   string
		method string
	}{
		{"/api/v1/history/events", "get"},
		{"/api/v1/history/events", "post"},
		{"/api/v1/history/events/check-duplicates", "get"},
		{"/api/v1/history/events/{id}", "get"},
		{"/api/v1/history/events/{id}", "put"},
		{"/api/v1/history/events/{id}/relations", "post"},
		{"/api/v1/history/persons", "get"},
		{"/api/v1/history/persons/{id}", "get"},
		{"/api/v1/history/places", "get"},
		{"/api/v1/history/places/trace", "get"},
		{"/api/v1/history/polities", "get"},
		{"/api/v1/history/collections", "get"},
		{"/api/v1/history/collections/{id}", "get"},
		{"/api/v1/history/map/layers", "get"},
		{"/api/v1/history/map/snapshot", "get"},
		{"/api/v1/history/map/features/{id}", "put"},
		{"/api/v1/history/map/analysis/heatmap", "get"},
		{"/api/v1/history/map/analysis/polity/{feature_id}", "get"},
		{"/api/v1/history/map/analysis/region", "post"},
		{"/api/v1/history/map/analysis/encounters", "post"},
		{"/api/v1/history/recent-changes", "get"},
		{"/api/v1/history/entities/{kind}/{id}/revisions", "get"},
		{"/api/v1/history/entities/{kind}/{id}/revisions/{revision_id}/revert", "post"},
		{"/api/v1/history/duplicate-reports", "post"},
		{"/api/v1/history/admin/merge", "post"},
		{"/api/v1/history/admin/protection/{kind}/{id}", "put"},
		{"/api/v1/history/import/validate", "post"},
		{"/api/v1/history/import/commit", "post"},
		{"/api/v1/history/import/batches", "get"},
		{"/api/v1/history/import/batches/{id}/rollback", "post"},
		{"/api/v1/history/export", "get"},
		{"/api/v1/history/tools/era-convert", "get"},
		{"/api/v1/history/tools/year-cross-section", "get"},
		{"/api/v1/history/tools/person-graph", "get"},
		{"/api/v1/history/backlinks", "get"},
	}

	for name, document := range documents {
		t.Run(name, func(t *testing.T) {
			paths := swaggerMap(t, document, "paths")
			for _, ep := range expectedPaths {
				pathObj := swaggerMap(t, paths, ep.path)
				op := swaggerMap(t, pathObj, ep.method)
				if _, ok := op["responses"].(map[string]any); !ok {
					t.Errorf("%s %s missing responses block", ep.method, ep.path)
				}
			}
		})
	}
}
