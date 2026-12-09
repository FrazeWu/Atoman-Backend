package oracle

import (
	"atoman/internal/platform/apperr"
	"context"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type Profile struct {
	Revision int64           `json:"revision"`
	Payload  json.RawMessage `json:"payload" gorm:"-"`
}

func (s *Service) GetProfile(ctx context.Context, uid uuid.UUID) (Profile, error) {
	var row struct {
		Revision int64
		Payload  string
	}
	e := s.db.WithContext(ctx).Table("oracle_profiles").Select("revision,payload::text AS payload").Where("user_id=?", uid).Take(&row).Error
	if errors.Is(e, gorm.ErrRecordNotFound) {
		return Profile{Revision: 0, Payload: json.RawMessage(`{"format":"oraclegraph-study-v2","learned":[],"favorites":[],"notes":{},"reviews":{},"dossiers":{}}`)}, nil
	}
	return Profile{Revision: row.Revision, Payload: json.RawMessage(row.Payload)}, e
}
func (s *Service) PutProfile(ctx context.Context, uid uuid.UUID, revision int64, raw json.RawMessage) (Profile, error) {
	if uid == uuid.Nil || revision < 0 || !validProfile(raw) {
		return Profile{}, invalid("学习档案无效")
	}
	db := s.db.WithContext(ctx)
	var r *gorm.DB
	if revision == 0 {
		r = db.Exec("INSERT INTO oracle_profiles(user_id,revision,payload) VALUES (?,1,CAST(? AS jsonb)) ON CONFLICT(user_id) DO NOTHING", uid, string(raw))
	} else {
		r = db.Exec("UPDATE oracle_profiles SET revision=revision+1,payload=CAST(? AS jsonb),updated_at=now() WHERE user_id=? AND revision=?", string(raw), uid, revision)
	}
	if r.Error != nil {
		return Profile{}, r.Error
	}
	if r.RowsAffected != 1 {
		return Profile{}, apperr.Conflict("oracle.profile_conflict", "其他设备已修改档案，请重新读取后合并")
	}
	return Profile{Revision: revision + 1, Payload: raw}, nil
}
