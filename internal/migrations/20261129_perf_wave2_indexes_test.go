package migrations

import (
	"testing"

	"atoman/internal/model"
	"atoman/internal/testdb"
)

func TestRunPerfWave2Indexes(t *testing.T) {
	db := testdb.Open(t)
	testdb.Migrate(t, db,
		&model.User{},
		&model.Notification{},
		&model.DMConversation{},
		&model.DMMessage{},
		&model.AuthSession{},
		&model.PaperCompileJob{},
		&model.ContentEntry{},
	)
	if err := RunPerfWave2Indexes(db); err != nil {
		t.Fatalf("RunPerfWave2Indexes: %v", err)
	}
	if err := RunPerfWave2Indexes(db); err != nil {
		t.Fatalf("RunPerfWave2Indexes should be idempotent: %v", err)
	}
	for _, spec := range wave2IndexSpecs {
		assertIndexExists(t, db, spec.table, spec.name)
	}
}
