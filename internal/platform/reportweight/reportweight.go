// Package reportweight turns reputation snapshots into report weights.
//
// A reporter's weight is the evaluation_weight (quality/100) from the latest
// published reputation run. Users without a snapshot count as DefaultWeight,
// which equals the reputation module's initial quality of 20.
package reportweight

import (
	"context"
	"os"
	"strings"

	"atoman/internal/model"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// DefaultWeight is used for users without a published snapshot.
const DefaultWeight = 0.2

// HighQuality is the quality at or above which a user is treated as established.
const HighQuality = 60.0

type row struct {
	UserID           uuid.UUID
	EvaluationWeight float64
	Quality          float64
}

func latest(ctx context.Context, db *gorm.DB, ids []uuid.UUID) []row {
	if len(ids) == 0 {
		return nil
	}
	var rows []row
	err := db.WithContext(ctx).Raw(`
		SELECT user_id, evaluation_weight, quality
		FROM user_reputation_snapshots
		WHERE user_id IN ? AND deleted_at IS NULL
		  AND run_id = (SELECT id FROM reputation_runs WHERE status = ? AND deleted_at IS NULL ORDER BY published_at DESC LIMIT 1)`,
		ids, model.ReputationRunPublished).Scan(&rows).Error
	if err != nil {
		// Missing tables or any read failure: every user falls back to the default weight.
		return nil
	}
	return rows
}

// Weights returns the weight of each id; ids without a snapshot get DefaultWeight.
func Weights(ctx context.Context, db *gorm.DB, ids []uuid.UUID) map[uuid.UUID]float64 {
	out := make(map[uuid.UUID]float64, len(ids))
	for _, id := range ids {
		out[id] = DefaultWeight
	}
	for _, r := range latest(ctx, db, ids) {
		out[r.UserID] = r.EvaluationWeight
	}
	return out
}

// Sum adds the weights of the distinct ids.
func Sum(ctx context.Context, db *gorm.DB, ids []uuid.UUID) float64 {
	seen := make(map[uuid.UUID]struct{}, len(ids))
	unique := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	total := 0.0
	for _, w := range Weights(ctx, db, unique) {
		total += w
	}
	return total
}

// ParseIDs splits a comma separated uuid list, skipping malformed entries.
func ParseIDs(csv string) []uuid.UUID {
	if csv == "" {
		return nil
	}
	parts := strings.Split(csv, ",")
	out := make([]uuid.UUID, 0, len(parts))
	for _, p := range parts {
		if id, err := uuid.Parse(strings.TrimSpace(p)); err == nil {
			out = append(out, id)
		}
	}
	return out
}

// IsEstablished reports whether the user has a published quality of at least HighQuality.
func IsEstablished(ctx context.Context, db *gorm.DB, id uuid.UUID) bool {
	for _, r := range latest(ctx, db, []uuid.UUID{id}) {
		return r.Quality >= HighQuality
	}
	return false
}

// Auto-hide thresholds expressed as reporter weight sums. They equal the old head
// counts (blog 3, comment 4) at a weight of 0.5 per reporter.
const (
	BlogHideWeight    = 1.5
	CommentFoldWeight = 2.0
)

// WeightedAutoHideEnabled switches auto-hide from head counts to weight sums.
// It stays off until the production comparison has been reviewed.
func WeightedAutoHideEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MODERATION_WEIGHTED_AUTOHIDE"))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}
