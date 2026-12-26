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
		"/api/v1/admin/moderation/queue":                             "get",
		"/api/v1/admin/moderation/counts":                            "get",
		"/api/v1/admin/moderation/queue/{kind}/{reportID}/resolve":   "post",
		"/api/v1/moderation/appeals":                                 "post",
		"/api/v1/moderation/appeals/moderated":                       "get",
		"/api/v1/moderation/appeals/mine":                            "get",
		"/api/v1/admin/moderation/appeals":                           "get",
		"/api/v1/admin/moderation/appeals/counts":                    "get",
		"/api/v1/admin/moderation/appeals/{kind}/{appealID}/resolve": "post",
		"/api/v1/books/publication-requests/{requestId}/appeals":     "post",
		"/api/v1/books/admin/publication-appeals/{appealId}":         "put",
		"/api/v1/admin/content-guard/rules/{id}":                     "put",
		"/api/v1/guidelines":                                         "get",
		"/api/v1/guidelines/{slug}":                                  "get",
		"/api/v1/moderation-log":                                     "get",
		"/api/v1/admin/guidelines":                                   "get",
		"/api/v1/admin/guidelines/{slug}":                            "put",
		"/api/v1/admin/moderation/batch":                             "post",
		"/api/v1/admin/moderation/stats":                             "get",
		"/api/v1/admin/moderation/users/{id}/footprint":              "get",
	}
	expectedList := spec.Paths["/api/v1/admin/content-guard/rules"]
	if _, ok := expectedList["get"]; !ok {
		t.Errorf("missing Swagger operation get /api/v1/admin/content-guard/rules")
	}
	if _, ok := expectedList["post"]; !ok {
		t.Errorf("missing Swagger operation post /api/v1/admin/content-guard/rules")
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
