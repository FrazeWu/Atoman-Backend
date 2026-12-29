package comment

import (
	"testing"
	"time"

	"atoman/internal/model"
	"atoman/internal/testdb"
)

func TestPrivateFeedArticlesAreNotVisibleCommentTargets(t *testing.T) {
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.FeedSource{}, &model.FeedItem{})
	resolvers := &databaseTargetResolvers{db: db}
	for _, sourceType := range append(model.PrivateSourceTypes(), model.SourceTypeExternalRSS) {
		source := model.FeedSource{SourceType: sourceType, Hash: "comment-target-" + sourceType, Title: "来源"}
		if err := db.Create(&source).Error; err != nil {
			t.Fatal(err)
		}
		item := model.FeedItem{FeedSourceID: source.ID, GUID: "c-" + sourceType, Title: "条目", Link: "https://example.com/" + sourceType, PublishedAt: time.Now(), FetchedAt: time.Now()}
		if err := db.Create(&item).Error; err != nil {
			t.Fatal(err)
		}
		target, err := resolvers.resolveFeedArticle(Viewer{}, item.ID)
		if err != nil {
			t.Fatal(err)
		}
		want := sourceType == model.SourceTypeExternalRSS
		if target.Visible != want {
			t.Errorf("%s visible = %v, want %v", sourceType, target.Visible, want)
		}
	}
}
