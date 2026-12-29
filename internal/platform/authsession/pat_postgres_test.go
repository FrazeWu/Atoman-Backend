package authsession

import (
	"errors"
	"strings"
	"testing"
	"time"

	"atoman/internal/model"
	"atoman/internal/testdb"

	"gorm.io/gorm"
)

func newPATTestUser(t *testing.T) (*gorm.DB, model.User) {
	t.Helper()
	db := testdb.Open(t)
	if err := db.AutoMigrate(&model.User{}, &model.AuthSession{}); err != nil {
		t.Fatalf("migrate auth session schema: %v", err)
	}
	user := model.User{Username: "pat-user", Email: "pat-user@example.test", Password: "hash", Role: "user", IsActive: true}
	if err := db.Create(&user).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}
	return db, user
}

func createTestPAT(t *testing.T, service *Service, user model.User, scopes ...string) PATCredentials {
	t.Helper()
	if len(scopes) == 0 {
		scopes = []string{"feed:read"}
	}
	created, err := service.CreatePAT(user.UUID, PATInput{Name: "扩展", Scopes: scopes, TTL: 30 * 24 * time.Hour})
	if err != nil {
		t.Fatalf("create pat: %v", err)
	}
	return created
}

func TestCreatePATStoresOnlyHashAndAuthenticatesAsPAT(t *testing.T) {
	db, user := newPATTestUser(t)
	sessions := New(db)
	created := createTestPAT(t, sessions, user, "feed:write", "feed:read", "feed:read")
	if !strings.HasPrefix(created.Token, "atp_") || len(created.Token) != len("atp_")+43 {
		t.Fatalf("unexpected token shape %q", created.Token[:4])
	}
	if created.Item.TokenPrefix != created.Token[:10] || created.Item.LastUsedAt != nil {
		t.Fatalf("unexpected item: %#v", created.Item)
	}
	if strings.Join(created.Item.Scopes, ",") != "feed:read,feed:write" {
		t.Fatalf("scopes not normalized: %v", created.Item.Scopes)
	}
	var stored model.AuthSession
	if err := db.First(&stored, "id = ?", created.Item.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.TokenHash != Hash(created.Token) || strings.Contains(stored.TokenHash, created.Token) || stored.Kind != KindPAT {
		t.Fatalf("token must be stored hashed as kind pat: %#v", stored)
	}
	resolved, err := sessions.Authenticate(created.Token, KindPAT)
	if err != nil || resolved.User.UUID != user.UUID {
		t.Fatalf("authenticate pat: %v", err)
	}
	if _, err := sessions.Authenticate(created.Token, KindAPI); err == nil {
		t.Fatal("pat must not authenticate as an api session")
	}
	items, err := sessions.ListPATs(user.UUID)
	if err != nil || len(items) != 1 || items[0].LastUsedAt == nil {
		t.Fatalf("list pats after use = %#v, %v", items, err)
	}
}

func TestDeviceSessionCapIgnoresPATs(t *testing.T) {
	db, user := newPATTestUser(t)
	sessions := New(db)
	created := createTestPAT(t, sessions, user)
	for index := 0; index < MaxActiveSessions+2; index++ {
		if _, err := sessions.Create(user.UUID, KindAPI); err != nil {
			t.Fatalf("create api session: %v", err)
		}
	}
	if _, err := sessions.Authenticate(created.Token, KindPAT); err != nil {
		t.Fatal("device logins must not evict personal access tokens")
	}
	var activeDevices int64
	db.Model(&model.AuthSession{}).Where("user_id = ? AND kind <> ? AND revoked_at IS NULL", user.UUID, KindPAT).Count(&activeDevices)
	if activeDevices != MaxActiveSessions {
		t.Fatalf("active device sessions = %d, want %d", activeDevices, MaxActiveSessions)
	}
}

func TestDeviceListExcludesPATs(t *testing.T) {
	db, user := newPATTestUser(t)
	sessions := New(db)
	createTestPAT(t, sessions, user)
	if _, err := sessions.Create(user.UUID, KindWeb); err != nil {
		t.Fatal(err)
	}
	items, err := sessions.List(user.UUID, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Kind != KindWeb {
		t.Fatalf("device list must exclude pats: %#v", items)
	}
}

func TestRevokeUserExceptKeepsCurrentPATsButAuthVersionChangeRevokesThem(t *testing.T) {
	db, user := newPATTestUser(t)
	sessions := New(db)
	created := createTestPAT(t, sessions, user)
	keep, err := sessions.Create(user.UUID, KindWeb)
	if err != nil {
		t.Fatal(err)
	}
	other, err := sessions.Create(user.UUID, KindAPI)
	if err != nil {
		t.Fatal(err)
	}
	if err := sessions.RevokeUserExcept(user.UUID, keep.SessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := sessions.Authenticate(other.Token, KindAPI); err == nil {
		t.Fatal("other device session must be revoked")
	}
	if _, err := sessions.Authenticate(created.Token, KindPAT); err != nil {
		t.Fatal("signing out other devices must keep personal access tokens")
	}

	// Password change: bump auth_version, then sign out others.
	if err := db.Model(&model.User{}).Where("uuid = ?", user.UUID).Update("auth_version", gorm.Expr("auth_version + 1")).Error; err != nil {
		t.Fatal(err)
	}
	if err := sessions.RevokeUserExcept(user.UUID, keep.SessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := sessions.Authenticate(created.Token, KindPAT); err == nil {
		t.Fatal("auth_version change must invalidate personal access tokens")
	}
	var revoked model.AuthSession
	db.First(&revoked, "id = ?", created.Item.ID)
	if revoked.RevokedAt == nil {
		t.Fatal("stale personal access token must be revoked")
	}
	if _, err := sessions.Authenticate(keep.Token, KindWeb); err != nil {
		t.Fatal("current session must survive")
	}
}

func TestCreatePATEnforcesCapAndRevokeIsScopedToOwner(t *testing.T) {
	db, user := newPATTestUser(t)
	sessions := New(db)
	var first PATCredentials
	for index := 0; index < 10; index++ {
		created := createTestPAT(t, sessions, user)
		if index == 0 {
			first = created
		}
	}
	if _, err := sessions.CreatePAT(user.UUID, PATInput{Name: "x", Scopes: []string{"feed:read"}, TTL: time.Hour}); !errors.Is(err, ErrTooManyPATs) {
		t.Fatalf("11th pat error = %v, want ErrTooManyPATs", err)
	}
	other := model.User{Username: "pat-other", Email: "pat-other@example.test", Password: "hash", Role: "user", IsActive: true}
	if err := db.Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := sessions.RevokeUserPAT(other.UUID, first.Item.ID); err == nil {
		t.Fatal("another user must not revoke this token")
	}
	if _, err := sessions.RevokeUserPAT(user.UUID, first.Item.ID); err != nil {
		t.Fatalf("revoke pat: %v", err)
	}
	if _, err := sessions.Authenticate(first.Token, KindPAT); err == nil {
		t.Fatal("revoked pat must stop working immediately")
	}
	if _, err := sessions.CreatePAT(user.UUID, PATInput{Name: "x", Scopes: []string{"feed:read"}, TTL: time.Hour}); err != nil {
		t.Fatalf("revoking frees a slot: %v", err)
	}
	web, err := sessions.Create(user.UUID, KindWeb)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sessions.RevokeUserPAT(user.UUID, web.SessionID); err == nil {
		t.Fatal("RevokeUserPAT must only revoke personal access tokens")
	}
}

func TestCreatePATRejectsInvalidInput(t *testing.T) {
	db, user := newPATTestUser(t)
	sessions := New(db)
	for _, input := range []PATInput{
		{Name: "", Scopes: []string{"feed:read"}, TTL: time.Hour},
		{Name: strings.Repeat("名", 65), Scopes: []string{"feed:read"}, TTL: time.Hour},
		{Name: "x", Scopes: nil, TTL: time.Hour},
		{Name: "x", Scopes: []string{"admin"}, TTL: time.Hour},
		{Name: "x", Scopes: []string{"feed:read"}, TTL: 0},
	} {
		if _, err := sessions.CreatePAT(user.UUID, input); err == nil {
			t.Fatalf("CreatePAT(%+v) must fail", input)
		}
	}
	if _, err := sessions.CreateAtVersion(user.UUID, KindPAT, 0); err == nil {
		t.Fatal("CreateAtVersion must not issue personal access tokens")
	}
}
