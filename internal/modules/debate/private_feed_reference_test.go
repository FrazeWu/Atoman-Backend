package debate

import (
	"context"
	"testing"
	"time"

	"atoman/internal/model"
	"atoman/internal/platform/resourceref"
	"atoman/internal/testdb"
)

func TestPrivateFeedItemsAreNotPubliclyReferenceable(t *testing.T) {
	db := testdb.Open(t)
	testdb.Migrate(t, db, &model.FeedSource{}, &model.FeedItem{})
	registry := NewResourceRegistry(db)
	for _, sourceType := range model.PrivateSourceTypes() {
		source := model.FeedSource{SourceType: sourceType, Hash: "private-ref-" + sourceType, Title: "私有"}
		if err := db.Create(&source).Error; err != nil {
			t.Fatal(err)
		}
		item := model.FeedItem{FeedSourceID: source.ID, GUID: "g-" + sourceType, Title: "私密标题", Link: "https://example.com/" + sourceType, PublishedAt: time.Now(), FetchedAt: time.Now()}
		if err := db.Create(&item).Error; err != nil {
			t.Fatal(err)
		}
		if got, _ := registry.Resolve(context.Background(), resourceref.Viewer{}, resourceref.KindArticle, item.ID); got.Visible || got.Referenceable {
			t.Errorf("%s item must not be referenceable: %+v", sourceType, got)
		}
		if got, _ := registry.Resolve(context.Background(), resourceref.Viewer{}, resourceref.KindFeed, source.ID); got.Visible || got.Referenceable {
			t.Errorf("%s source must not be referenceable: %+v", sourceType, got)
		}
		visible, _ := publicCommentTargetVisible(db, model.DiscussionTarget{Kind: "feed_article", ResourceID: item.ID})
		if visible {
			t.Errorf("%s item must not be a public comment target", sourceType)
		}
	}
}
