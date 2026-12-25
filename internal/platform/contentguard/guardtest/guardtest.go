// Package guardtest installs a content guard on a test database.
package guardtest

import (
	"testing"

	"atoman/internal/model"
	"atoman/internal/platform/contentguard"

	"gorm.io/gorm"
)

// Install migrates the guard tables, seeds one block rule ("blockword") and one
// review rule ("reviewword") for all scopes, and sets the default guard.
func Install(t *testing.T, db *gorm.DB) {
	t.Helper()
	if err := db.AutoMigrate(&model.ContentGuardRule{}, &model.ContentGuardFlag{}); err != nil {
		t.Fatalf("migrate guard tables: %v", err)
	}
	rules := []model.ContentGuardRule{
		{Pattern: "blockword", MatchType: contentguard.MatchLiteral, Level: contentguard.LevelBlock, Scope: contentguard.ScopeAll, Enabled: true},
		{Pattern: "reviewword", MatchType: contentguard.MatchLiteral, Level: contentguard.LevelReview, Scope: contentguard.ScopeAll, Enabled: true},
	}
	if err := db.Create(&rules).Error; err != nil {
		t.Fatalf("seed rules: %v", err)
	}
	contentguard.Init(db)
	t.Cleanup(func() { contentguard.SetDefault(nil) })
}

// Flags returns the pending flags for the target type.
func Flags(t *testing.T, db *gorm.DB, targetType string) []model.ContentGuardFlag {
	t.Helper()
	var out []model.ContentGuardFlag
	if err := db.Where("target_type = ?", targetType).Find(&out).Error; err != nil {
		t.Fatal(err)
	}
	return out
}
