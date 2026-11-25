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
		{"/api/v1/timeline/events", "get"},
		{"/api/v1/timeline/events", "post"},
		{"/api/v1/timeline/events/check-duplicates", "get"},
		{"/api/v1/timeline/events/{id}", "get"},
		{"/api/v1/timeline/events/{id}", "put"},
		{"/api/v1/timeline/events/{id}/relations", "post"},
		{"/api/v1/timeline/persons", "get"},
		{"/api/v1/timeline/persons/{id}", "get"},
		{"/api/v1/timeline/places", "get"},
		{"/api/v1/timeline/places/trace", "get"},
		{"/api/v1/timeline/polities", "get"},
		{"/api/v1/timeline/collections", "get"},
		{"/api/v1/timeline/collections/{id}", "get"},
		{"/api/v1/timeline/map/layers", "get"},
		{"/api/v1/timeline/map/snapshot", "get"},
		{"/api/v1/timeline/map/features/{id}", "put"},
		{"/api/v1/timeline/map/analysis/heatmap", "get"},
		{"/api/v1/timeline/map/analysis/polity/{feature_id}", "get"},
		{"/api/v1/timeline/map/analysis/region", "post"},
		{"/api/v1/timeline/map/analysis/encounters", "post"},
		{"/api/v1/timeline/recent-changes", "get"},
		{"/api/v1/timeline/entities/{kind}/{id}/revisions", "get"},
		{"/api/v1/timeline/entities/{kind}/{id}/revisions/{revision_id}/revert", "post"},
		{"/api/v1/timeline/duplicate-reports", "post"},
		{"/api/v1/timeline/admin/merge", "post"},
		{"/api/v1/timeline/admin/protection/{kind}/{id}", "put"},
		{"/api/v1/timeline/import/validate", "post"},
		{"/api/v1/timeline/import/commit", "post"},
		{"/api/v1/timeline/import/batches", "get"},
		{"/api/v1/timeline/import/batches/{id}/rollback", "post"},
		{"/api/v1/timeline/export", "get"},
		{"/api/v1/timeline/tools/era-convert", "get"},
		{"/api/v1/timeline/tools/year-cross-section", "get"},
		{"/api/v1/timeline/tools/person-graph", "get"},
		{"/api/v1/timeline/backlinks", "get"},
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
