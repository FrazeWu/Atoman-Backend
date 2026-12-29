package model

// FeedSource.SourceType 的取值。
const (
	SourceTypeInternalUser       = "internal_user"
	SourceTypeInternalChannel    = "internal_channel"
	SourceTypeInternalCollection = "internal_collection"
	SourceTypeExternalRSS        = "external_rss"
	SourceTypeNewsletter         = "newsletter"
	// SourceTypeSavedPage 是每个用户一个的“已保存网页”来源，SourceID 指向所有者。
	SourceTypeSavedPage = "saved_page"
)

// PrivateSourceTypes 列出仅所有者或订阅者可见的来源类型，供 SQL 排除条件使用。
func PrivateSourceTypes() []string {
	return []string{SourceTypeNewsletter, SourceTypeSavedPage}
}

// FullTextSourceTypes 列出全文抓取流水线处理的来源类型。
func FullTextSourceTypes() []string {
	return []string{SourceTypeExternalRSS, SourceTypeSavedPage}
}

// SourceKind 封装对来源类型的判断，避免各处直接比较字符串。
type SourceKind string

// Kind 返回来源的类型。
func (f FeedSource) Kind() SourceKind { return SourceKind(f.SourceType) }

// IsExternal 表示来源来自站外。
func (k SourceKind) IsExternal() bool { return k == SourceTypeExternalRSS }

// IsPolledByRSSCron 表示来源由 RSS 定时任务拉取。
func (k SourceKind) IsPolledByRSSCron() bool { return k == SourceTypeExternalRSS }

// SupportsFullText 表示来源支持全文抓取。
func (k SourceKind) SupportsFullText() bool {
	return k == SourceTypeExternalRSS || k == SourceTypeSavedPage
}

// IsPrivate 表示来源仅订阅者（newsletter）或所有者（saved_page）可见。
func (k SourceKind) IsPrivate() bool {
	return k == SourceTypeNewsletter || k == SourceTypeSavedPage
}
