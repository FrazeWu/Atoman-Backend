package handlers

import (
	"atoman/internal/model"
	"atoman/internal/modules/debate"
	"atoman/internal/modules/debate_voting"
	feedmodule "atoman/internal/modules/feed"
	"atoman/internal/modules/monthlystats"
	"atoman/internal/modules/weeklysummary"
	"atoman/internal/platform/httpx"
	"atoman/internal/service"
)

type ErrorResponse struct {
	Error   string `json:"error" example:"用户名和密码不匹配"`
	Details string `json:"details,omitempty" example:"mail provider unavailable"`
}

type MessageResponse struct {
	Message string `json:"message" example:"Verification code sent"`
}

type AuthUserResponse struct {
	UUID                  string  `json:"uuid" format:"uuid" example:"018f6f6d-b0de-7b8f-bf91-43bc0b8f4c8a"`
	ID                    uint    `json:"id" example:"1"`
	Username              string  `json:"username" example:"fafa"`
	Email                 string  `json:"email" example:"fafa@example.com"`
	Role                  string  `json:"role" example:"user"`
	DisplayName           string  `json:"display_name" example:"Fafa"`
	AvatarURL             string  `json:"avatar_url" example:"https://cdn.example.com/avatar.png"`
	IsActive              bool    `json:"is_active" example:"true"`
	OnboardingCompletedAt *string `json:"onboarding_completed_at" format:"date-time" example:"2026-06-02T09:30:00Z"`
}

type OnboardingCompleteResponse struct {
	OnboardingCompletedAt string `json:"onboarding_completed_at" format:"date-time" example:"2026-06-02T09:30:00Z"`
}

type AuthSuccessResponse struct {
	CSRFToken string           `json:"csrf_token" example:"v7A1..."`
	User      AuthUserResponse `json:"user"`
}

type APIAuthSuccessResponse struct {
	Token     string           `json:"token" example:"v7A1..."`
	ExpiresAt string           `json:"expires_at" format:"date-time" example:"2026-08-19T09:30:00Z"`
	User      AuthUserResponse `json:"user"`
}

type OAuthProvidersResponse struct {
	Providers []string `json:"providers" example:"google,github,microsoft"`
}

type OAuthPendingResponse struct {
	Provider    string `json:"provider" example:"google"`
	Stage       string `json:"stage" example:"complete_profile"`
	Email       string `json:"email" example:"f***@example.com"`
	HasPassword bool   `json:"has_password" example:"false"`
}

type OAuthCompleteProfileRequest struct {
	Username        string `json:"username" example:"fafa"`
	Password        string `json:"password" example:"secret123"`
	PasswordConfirm string `json:"password_confirm" example:"secret123"`
}

type OAuthSetPasswordRequest struct {
	Password        string `json:"password" example:"secret123"`
	PasswordConfirm string `json:"password_confirm" example:"secret123"`
}

type OAuthConfirmAccountRequest struct {
	Password string `json:"password" example:"secret123"`
}

type OAuthCompletionResponse struct {
	CSRFToken string           `json:"csrf_token"`
	User      AuthUserResponse `json:"user"`
	ReturnTo  string           `json:"return_to" example:"/forum"`
}

type OAuthVerifyEmailResponse struct {
	Stage string `json:"stage" example:"complete_profile"`
}

type OAuthIdentityResponse struct {
	Provider    string  `json:"provider" example:"github"`
	Email       string  `json:"email" example:"fafa@example.com"`
	LastLoginAt *string `json:"last_login_at" format:"date-time"`
}

type OAuthIdentitiesResponse struct {
	Identities []OAuthIdentityResponse `json:"identities"`
}

type UserResponse struct {
	Data    model.User `json:"data"`
	Message string     `json:"message" example:"ok"`
}

type UserListResponse struct {
	Data    []UserRelationItem `json:"data"`
	Message string             `json:"message" example:"ok"`
}

type UserRelationItem struct {
	Kind        string            `json:"kind,omitempty" example:"channel"`
	ID          string            `json:"id,omitempty" format:"uuid"`
	UUID        string            `json:"uuid,omitempty" format:"uuid"`
	Username    string            `json:"username,omitempty"`
	DisplayName string            `json:"display_name,omitempty"`
	AvatarURL   string            `json:"avatar_url,omitempty"`
	Name        string            `json:"name,omitempty"`
	Slug        string            `json:"slug,omitempty"`
	CoverURL    string            `json:"cover_url,omitempty"`
	Owner       *UserRelationItem `json:"owner,omitempty"`
}

type UserSettingsResponse struct {
	Data struct {
		PrivateProfile bool `json:"private_profile"`
		ShowRelations  bool `json:"show_relations"`
	} `json:"data"`
	Message string `json:"message" example:"ok"`
}

type SearchUserSummary struct {
	UUID        string `json:"uuid" format:"uuid" example:"018f6f6d-b0de-7b8f-bf91-43bc0b8f4c8a"`
	Username    string `json:"username" example:"fafa"`
	DisplayName string `json:"display_name" example:"Fafa"`
	AvatarURL   string `json:"avatar_url" example:"https://cdn.example.com/avatar.png"`
	Role        string `json:"role" example:"user"`
}

type SearchUsersResponse struct {
	Data []SearchUserSummary `json:"data"`
}

type UserRoleSummary struct {
	UUID        string `json:"uuid" format:"uuid" example:"018f6f6d-b0de-7b8f-bf91-43bc0b8f4c8a"`
	Username    string `json:"username" example:"fafa"`
	Email       string `json:"email" example:"fafa@example.com"`
	DisplayName string `json:"display_name" example:"Fafa"`
	AvatarURL   string `json:"avatar_url" example:"https://cdn.example.com/avatar.png"`
	Role        string `json:"role" example:"user"`
	CreatedAt   string `json:"created_at" format:"date-time" example:"2026-05-25T11:00:00Z"`
}

type UserRoleListResponse struct {
	Data []UserRoleSummary `json:"data"`
}

type UpdateUserRoleInput struct {
	Role string `json:"role" example:"admin"`
}

type UserRoleResponse struct {
	Data UserRoleSummary `json:"data"`
}

type UserLookupData struct {
	ID                uint    `json:"id" example:"1"`
	UUID              string  `json:"uuid" format:"uuid" example:"018f6f6d-b0de-7b8f-bf91-43bc0b8f4c8a"`
	Username          string  `json:"username" example:"fafa"`
	DisplayName       string  `json:"display_name" example:"Fafa"`
	AvatarURL         string  `json:"avatar_url" example:"https://cdn.example.com/avatar.png"`
	Bio               string  `json:"bio" example:"Writer and builder"`
	Website           string  `json:"website" example:"https://atoman.org"`
	Role              string  `json:"role" example:"user"`
	CreatedAt         string  `json:"created_at" format:"date-time" example:"2026-05-25T11:00:00Z"`
	FollowersCount    int64   `json:"followers_count" example:"12"`
	FollowingCount    int64   `json:"following_count" example:"7"`
	PostsCount        int64   `json:"posts_count" example:"5"`
	Quality           float64 `json:"quality" example:"20.0"`
	ContributionTotal int     `json:"contribution_total" example:"100"`
	PrivateProfile    bool    `json:"private_profile"`
	ShowRelations     bool    `json:"show_relations"`
}

type UserLookupResponse struct {
	Data    UserLookupData `json:"data"`
	Message string         `json:"message" example:"ok"`
}

type PublicProfileUser struct {
	ID                uint    `json:"id" example:"1"`
	UUID              string  `json:"uuid" format:"uuid" example:"018f6f6d-b0de-7b8f-bf91-43bc0b8f4c8a"`
	Username          string  `json:"username" example:"fafa"`
	DisplayName       string  `json:"display_name" example:"Fafa"`
	AvatarURL         string  `json:"avatar_url" example:"https://cdn.example.com/avatar.png"`
	Bio               string  `json:"bio" example:"Writer and builder"`
	Website           string  `json:"website" example:"https://atoman.org"`
	Location          string  `json:"location" example:"Seoul"`
	CreatedAt         string  `json:"created_at" format:"date-time" example:"2026-05-25T11:00:00Z"`
	Quality           float64 `json:"quality" example:"20.0"`
	ContributionTotal int     `json:"contribution_total" example:"100"`
	PrivateProfile    bool    `json:"private_profile"`
	ShowRelations     bool    `json:"show_relations"`
}

type UserProfileStats struct {
	FollowersCount int64 `json:"followers_count" example:"12"`
	FollowingCount int64 `json:"following_count" example:"7"`
	PostsCount     int64 `json:"posts_count" example:"5"`
}

type UserProfileData struct {
	User     PublicProfileUser `json:"user"`
	Stats    UserProfileStats  `json:"stats"`
	Channels []model.Channel   `json:"channels"`
}

type UserProfileResponse struct {
	Data    UserProfileData `json:"data"`
	Message string          `json:"message" example:"ok"`
}

type PostResponse struct {
	Data    model.Post `json:"data"`
	Message string     `json:"message" example:"ok"`
}

type PostListResponse struct {
	Data    []model.Post `json:"data"`
	Message string       `json:"message" example:"ok"`
}

type BlogDraftEnvelope struct {
	Data    BlogDraftResponse `json:"data"`
	Message string            `json:"message" example:"ok"`
}

type ChannelResponse struct {
	Data    model.Channel `json:"data"`
	Message string        `json:"message" example:"ok"`
}

type ChannelListResponse struct {
	Data    []model.Channel `json:"data"`
	Message string          `json:"message" example:"ok"`
}

type CollectionResponse struct {
	Data    model.Collection `json:"data"`
	Message string           `json:"message" example:"ok"`
}

type CollectionListResponse struct {
	Data    []model.Collection `json:"data"`
	Message string             `json:"message" example:"ok"`
}

type UserCollectionItem struct {
	ID          string `json:"id" format:"uuid" example:"018f6f6d-b0de-7b8f-bf91-43bc0b8f4c8a"`
	CreatedAt   string `json:"created_at" format:"date-time" example:"2026-05-25T11:00:00Z"`
	UpdatedAt   string `json:"updated_at" format:"date-time" example:"2026-05-25T11:00:00Z"`
	ChannelID   string `json:"channel_id" format:"uuid" example:"018f6f6d-b0de-7b8f-bf91-43bc0b8f4c8b"`
	Name        string `json:"name" example:"Essays"`
	Description string `json:"description" example:"Long-form writing"`
	CoverURL    string `json:"cover_url" example:"https://cdn.example.com/cover.png"`
	IsDefault   bool   `json:"is_default" example:"false"`
	ChannelName string `json:"channel_name" example:"Fafa Channel"`
}

type UserCollectionListResponse struct {
	Data    []UserCollectionItem `json:"data"`
	Message string               `json:"message" example:"ok"`
}

type LikeCountData struct {
	Count int64 `json:"count" example:"12"`
}

type LikeCountResponse struct {
	Data    LikeCountData `json:"data"`
	Message string        `json:"message" example:"ok"`
}

type BookmarkResponse struct {
	Data    model.Bookmark `json:"data"`
	Message string         `json:"message" example:"ok"`
}

type BookmarkListResponse struct {
	Data    []model.Bookmark `json:"data"`
	Message string           `json:"message" example:"ok"`
}

type VideoBookmarkResponse struct {
	Data    model.VideoBookmark `json:"data"`
	Message string              `json:"message" example:"ok"`
}

type VideoBookmarkListResponse struct {
	Data    []model.VideoBookmark `json:"data"`
	Message string                `json:"message" example:"ok"`
}

type PodcastEpisodeBookmarkResponse struct {
	Data    model.PodcastEpisodeBookmark `json:"data"`
	Message string                       `json:"message" example:"ok"`
}

type PodcastEpisodeBookmarkListResponse struct {
	Data    []model.PodcastEpisodeBookmark `json:"data"`
	Message string                         `json:"message" example:"ok"`
}

type ChannelBookmarkResponse struct {
	Data    model.ChannelBookmark `json:"data"`
	Message string                `json:"message" example:"ok"`
}

type ChannelBookmarkListResponse struct {
	Data    []model.ChannelBookmark `json:"data"`
	Message string                  `json:"message" example:"ok"`
}

type BookmarkFolderResponse struct {
	Data    model.BookmarkFolder `json:"data"`
	Message string               `json:"message" example:"ok"`
}

type BookmarkFolderListResponse struct {
	Data    []model.BookmarkFolder `json:"data"`
	Message string                 `json:"message" example:"ok"`
}

type ProtectionPayload struct {
	ProtectionLevel string               `json:"protection_level" example:"semi"`
	Reason          string               `json:"reason,omitempty" example:"条目进入审核期"`
	ProtectedBy     string               `json:"protected_by,omitempty" format:"uuid" example:"018f6f6d-b0de-7b8f-bf91-43bc0b8f4c8a"`
	ProtectedUser   *model.PublicUserDTO `json:"protected_user,omitempty"`
	ExpiresAt       string               `json:"expires_at,omitempty" format:"date-time" example:"2026-06-01T00:00:00Z"`
	CreatedAt       string               `json:"created_at,omitempty" format:"date-time" example:"2026-05-25T12:00:00Z"`
}

type ProtectionResponse struct {
	Data ProtectionPayload `json:"data"`
}

type ProtectionActionResponse struct {
	Message string                    `json:"message" example:"Protection set successfully"`
	Data    contentProtectionResponse `json:"data"`
}

type ForumCategoryInput struct {
	Name        string `json:"name" binding:"required" example:"General"`
	Description string `json:"description" example:"General discussion"`
	Color       string `json:"color" example:"#000000"`
}

type ForumTopicCreateInput struct {
	CategoryID string   `json:"category_id" binding:"required" example:"018f6f6d-b0de-7b8f-bf91-43bc0b8f4c8a"`
	Title      string   `json:"title" binding:"required" example:"How to organize music metadata?"`
	Content    string   `json:"content" binding:"required" example:"Let's discuss best practices."`
	Tags       []string `json:"tags" example:"workflow,metadata"`
}

type ForumTopicUpdateInput struct {
	Title   string   `json:"title" example:"Updated title"`
	Content string   `json:"content" example:"Updated content"`
	Tags    []string `json:"tags" example:"workflow,updated"`
}

type ForumDraftInput struct {
	ContextKey string `json:"context_key" binding:"required" example:"new_topic"`
	Title      string `json:"title" example:"Draft title"`
	Content    string `json:"content" example:"Draft content"`
	Tags       string `json:"tags" example:"tag1,tag2"`
}

type ForumReportInput struct {
	TargetType string `json:"target_type" binding:"required" example:"topic"`
	TargetID   string `json:"target_id" binding:"required" example:"018f6f6d-b0de-7b8f-bf91-43bc0b8f4c8a"`
	Reason     string `json:"reason" binding:"required" example:"spam"`
	Note       string `json:"note" example:"Repeated promotional links"`
}

type CategoryRequestCreateInput struct {
	Name        string `json:"name" binding:"required" example:"Production"`
	Description string `json:"description" example:"Discuss release engineering"`
	Reason      string `json:"reason" example:"There are enough related threads now"`
}

type CategoryRequestReviewInput struct {
	Action     string `json:"action" binding:"required" example:"approve"`
	ReviewNote string `json:"review_note" example:"Makes sense for current traffic"`
	Color      string `json:"color" example:"#6366f1"`
}

type ForumCategoryResponse struct {
	Data model.ForumCategory `json:"data"`
}

type ForumCategoryListResponse struct {
	Data []model.ForumCategory `json:"data"`
}

type ForumTopicResponse struct {
	Data model.ForumTopic `json:"data"`
}

type ForumTopicListResponse struct {
	Data  []model.ForumTopic `json:"data"`
	Total int64              `json:"total" example:"42"`
	Page  int                `json:"page" example:"1"`
	Limit int                `json:"limit" example:"20"`
}

type ForumDraftResponse struct {
	Data model.ForumDraft `json:"data"`
}

type ForumSearchResponse struct {
	Data  []model.ForumTopic `json:"data"`
	Total int64              `json:"total" example:"12"`
	Page  int                `json:"page" example:"1"`
	Limit int                `json:"limit" example:"20"`
	Q     string             `json:"q" example:"music"`
}

type ForumTrustResponse struct {
	Data model.ForumUserTrust `json:"data"`
}

type ForumFollowListResponse struct {
	Data []model.ForumFollow `json:"data"`
}

type ForumFollowResponse struct {
	Data model.ForumFollow `json:"data"`
}

type ForumGroupInput struct {
	Name        string `json:"name" example:"Writers"`
	Description string `json:"description" example:"可发布论坛内容"`
}

type ForumGroupResponse struct {
	Data model.ForumGroup `json:"data"`
}

type ForumGroupListResponse struct {
	Data []model.ForumGroup `json:"data"`
}

type ForumCategoryPermissionInput struct {
	CategoryID     string `json:"category_id" format:"uuid"`
	GroupID        string `json:"group_id" format:"uuid"`
	CanView        bool   `json:"can_view"`
	CanCreateTopic bool   `json:"can_create_topic"`
	CanComment     bool   `json:"can_comment"`
}

type ForumCategoryPermissionResponse struct {
	Data model.ForumCategoryPermission `json:"data"`
}

type ForumCategoryPermissionListResponse struct {
	Data []model.ForumCategoryPermission `json:"data"`
}

type ForumModerationUserListResponse struct {
	Data []model.User `json:"data"`
}

type ForumUserActionInput struct {
	Action    string `json:"action" example:"silence"`
	Reason    string `json:"reason" example:"刷屏"`
	ExpiresAt string `json:"expires_at,omitempty" format:"date-time"`
}

type ForumUserActionResponse struct {
	Data model.ForumUserModerationAction `json:"data"`
}

type ForumUserActionListResponse struct {
	Data []model.ForumUserModerationAction `json:"data"`
}

type ForumResolveReportInput struct {
	ReviewNote string `json:"review_note" example:"已处理"`
}

type ForumReportResponse struct {
	Data model.ForumReport `json:"data"`
}

type ForumReportListResponse struct {
	Data []model.ForumReport `json:"data"`
}

type BoolStatusResponse struct {
	Liked      bool `json:"liked,omitempty" example:"true"`
	Bookmarked bool `json:"bookmarked,omitempty" example:"true"`
	Pinned     bool `json:"pinned,omitempty" example:"true"`
	Closed     bool `json:"closed,omitempty" example:"false"`
	Ok         bool `json:"ok,omitempty" example:"true"`
}

type CategoryRequestResponse struct {
	Data model.CategoryRequest `json:"data"`
}

type CategoryRequestListResponse struct {
	Data []model.CategoryRequest `json:"data"`
}

type CategoryRequestReviewResponse struct {
	Data     model.CategoryRequest `json:"data"`
	Category model.ForumCategory   `json:"category"`
}

type NotificationListResponse struct {
	Data  []model.Notification `json:"data"`
	Total int64                `json:"total" example:"15"`
	Page  int                  `json:"page" example:"1"`
}

type CountResponse struct {
	Count int64 `json:"count" example:"8"`
}

type ConflictWithIDResponse struct {
	Error string `json:"error" example:"Album already exists"`
	ID    string `json:"id" format:"uuid" example:"018f6f6d-b0de-7b8f-bf91-43bc0b8f4c8a"`
}

type SongPublicItem struct {
	ID            string `json:"id" format:"uuid" example:"018f6f6d-b0de-7b8f-bf91-43bc0b8f4c8a"`
	Title         string `json:"title" example:"Track One"`
	Artist        string `json:"artist" example:"Fafa"`
	Album         string `json:"album" example:"Paper Notes"`
	AlbumID       string `json:"album_id,omitempty" format:"uuid" example:"018f6f6d-b0de-7b8f-bf91-43bc0b8f4c8b"`
	Year          int    `json:"year" example:"2026"`
	ReleaseDate   string `json:"release_date" example:"2026-05-25"`
	Lyrics        string `json:"lyrics" example:"Hello world"`
	AudioURL      string `json:"audio_url" example:"https://cdn.example.com/song.mp3"`
	DurationSec   int    `json:"duration_sec" example:"185"`
	WaveformPeaks []int  `json:"waveform_peaks"`
	CoverURL      string `json:"cover_url" example:"https://cdn.example.com/cover.jpg"`
	Status        string `json:"status" example:"open"`
}

type ArtistUpdateInput struct {
	Name        string `json:"name" example:"Fafa"`
	Bio         string `json:"bio" example:"Independent artist and writer"`
	Nationality string `json:"nationality" example:"CN"`
	BirthYear   int    `json:"birth_year" example:"1995"`
	DeathYear   int    `json:"death_year" example:"0"`
	Members     string `json:"members" example:"Member A, Member B"`
	ImageURL    string `json:"image_url" example:"https://cdn.example.com/artist.jpg"`
	EditSummary string `json:"edit_summary" example:"补充艺人简介"`
}

type ArtistWikiResponse struct {
	Data       model.Artist `json:"data"`
	RedirectTo string       `json:"redirect_to,omitempty" format:"uuid" example:"018f6f6d-b0de-7b8f-bf91-43bc0b8f4c8b"`
}

type ArtistAliasInput struct {
	Alias      string `json:"alias" binding:"required" example:"FAFA"`
	IsMainName bool   `json:"is_main_name" example:"false"`
}

type ArtistAliasResponse struct {
	Data model.ArtistAlias `json:"data"`
}

type ArtistAliasListResponse struct {
	Data []model.ArtistAlias `json:"data"`
}

type ArtistMergeInput struct {
	SourceID string `json:"source_id" format:"uuid" binding:"required" example:"018f6f6d-b0de-7b8f-bf91-43bc0b8f4c8a"`
}

type RevisionResponse struct {
	Data service.RevisionDTO `json:"data"`
}

type RevisionListResponse struct {
	Data   []service.RevisionDTO `json:"data"`
	Total  int64                 `json:"total" example:"12"`
	Limit  int                   `json:"limit" example:"50"`
	Offset int                   `json:"offset" example:"0"`
}

type RevisionContributorMeta struct {
	Total int64 `json:"total" example:"4"`
}

type RevisionContributorListResponse struct {
	Data []service.RevisionContributorDTO `json:"data"`
	Meta RevisionContributorMeta          `json:"meta"`
}

type RevisionActionResponse struct {
	Data    model.Revision `json:"data"`
	Message string         `json:"message" example:"Changes saved and pending approval"`
}

type RevisionDiffResponse struct {
	Data map[string]interface{} `json:"data"`
}

type RevisionConflictResponse struct {
	Error     string               `json:"error" example:"Edit conflicts detected"`
	Conflicts []model.EditConflict `json:"conflicts"`
}

type RevisionReviewInput struct {
	ReviewNotes string `json:"review_notes" example:"内容已核验，可合并"`
}

type RevisionRevertInput struct {
	EditSummary string `json:"edit_summary" example:"回滚到稳定版本"`
}

type EntryStatusInput struct {
	Status string `json:"status" binding:"required" example:"confirmed"`
	Reason string `json:"reason" example:"资料已核实"`
}

type EntryStatusResponse struct {
	Message string `json:"message" example:"Album entry status updated"`
	Status  string `json:"status" example:"confirmed"`
}

type MusicEntryListResponse struct {
	Data     []MusicEntryItem `json:"data"`
	Total    int64            `json:"total" example:"42"`
	Page     int              `json:"page" example:"1"`
	PageSize int              `json:"page_size" example:"20"`
}

type ArtistCorrectionInput struct {
	ArtistID    string `json:"artist_id" format:"uuid" binding:"required" example:"018f6f6d-b0de-7b8f-bf91-43bc0b8f4c8a"`
	Description string `json:"description" binding:"required" example:"补充艺人生平与成员信息"`
	Reason      string `json:"reason" example:"现有资料过少"`
}

type CorrectionSubmissionResponse struct {
	Message string `json:"message" example:"Song correction submitted successfully"`
	ID      string `json:"id" format:"uuid" example:"018f6f6d-b0de-7b8f-bf91-43bc0b8f4c8a"`
	Status  string `json:"status" example:"pending"`
}

type ArtistCorrectionResponse struct {
	Data model.ArtistCorrection `json:"data"`
}

type UploadURLResponse struct {
	URL string `json:"url" example:"https://cdn.example.com/uploads/file.png"`
}

type VideoCreateInput struct {
	ChannelID     string   `json:"channel_id,omitempty" format:"uuid" example:"018f6f6d-b0de-7b8f-bf91-43bc0b8f4c8a"`
	Title         string   `json:"title" binding:"required" example:"发布会录像"`
	Description   string   `json:"description" example:"完整回放"`
	StorageType   string   `json:"storage_type" example:"external"`
	VideoURL      string   `json:"video_url" binding:"required" example:"https://video.example.com/watch.mp4"`
	ThumbnailURL  string   `json:"thumbnail_url" example:"https://cdn.example.com/cover.jpg"`
	DurationSec   int      `json:"duration_sec" example:"3600"`
	Visibility    string   `json:"visibility" example:"public"`
	Status        string   `json:"status" example:"draft"`
	Tags          []string `json:"tags" example:"release,live"`
	CollectionIDs []string `json:"collection_ids" example:"018f6f6d-b0de-7b8f-bf91-43bc0b8f4c8b"`
}

type VideoUpdateInput struct {
	ChannelID     string   `json:"channel_id,omitempty" format:"uuid" example:"018f6f6d-b0de-7b8f-bf91-43bc0b8f4c8a"`
	Title         string   `json:"title" example:"更新后的标题"`
	Description   string   `json:"description" example:"更新后的描述"`
	ThumbnailURL  string   `json:"thumbnail_url" example:"https://cdn.example.com/new-cover.jpg"`
	Visibility    string   `json:"visibility" example:"followers"`
	Status        string   `json:"status" example:"published"`
	Tags          []string `json:"tags" example:"release,edited"`
	CollectionIDs []string `json:"collection_ids" example:"018f6f6d-b0de-7b8f-bf91-43bc0b8f4c8b"`
}

type PodcastEpisodeCreateInput struct {
	ChannelID       string `json:"channel_id" binding:"required" example:"018f6f6d-b0de-7b8f-bf91-43bc0b8f4c8a"`
	Title           string `json:"title" binding:"required" example:"第 1 期"`
	Shownotes       string `json:"shownotes" example:"本期讨论内容"`
	AudioURL        string `json:"audio_url" binding:"required" example:"https://cdn.example.com/episode.mp3"`
	DurationSec     int    `json:"duration_sec" example:"1800"`
	EpisodeCoverURL string `json:"episode_cover_url" example:"https://cdn.example.com/episode.jpg"`
	SeasonNumber    int    `json:"season_number" example:"1"`
	EpisodeNumber   int    `json:"episode_number" example:"3"`
	Status          string `json:"status" example:"draft"`
}

type PodcastEpisodeUpdateInput struct {
	Title           string `json:"title" example:"更新后的标题"`
	Shownotes       string `json:"shownotes" example:"更新后的 shownotes"`
	EpisodeCoverURL string `json:"episode_cover_url" example:"https://cdn.example.com/episode-new.jpg"`
	DurationSec     int    `json:"duration_sec" example:"2100"`
	SeasonNumber    int    `json:"season_number" example:"1"`
	EpisodeNumber   int    `json:"episode_number" example:"4"`
	Status          string `json:"status" example:"published"`
}

type ShowEpisodesResponse struct {
	Channel  model.Channel          `json:"channel"`
	Episodes []model.PodcastEpisode `json:"episodes"`
}

type SubscriptionResponse struct {
	Data    model.Subscription `json:"data"`
	Message string             `json:"message" example:"ok"`
}

type SubscriptionListResponse struct {
	Data    []model.Subscription `json:"data"`
	Message string               `json:"message" example:"ok"`
}

type TimelineResponse struct {
	Data    []feedmodule.TimelineItem `json:"data"`
	Total   int                       `json:"total" example:"20"`
	Page    int                       `json:"page" example:"1"`
	Limit   int                       `json:"limit" example:"20"`
	Message string                    `json:"message" example:"ok"`
}

type FeedStatsResponse struct {
	Data    feedmodule.FeedStatsData `json:"data"`
	Message string                   `json:"message" example:"ok"`
}

type SubscriptionGroupResponse struct {
	Data    model.SubscriptionGroup `json:"data"`
	Message string                  `json:"message" example:"ok"`
}

type SubscriptionGroupListResponse struct {
	Data    []model.SubscriptionGroup `json:"data"`
	Message string                    `json:"message" example:"ok"`
}

type OPMLImportResponse struct {
	Message  string `json:"message" example:"OPML import completed"`
	Imported int    `json:"imported" example:"12"`
	Failed   int    `json:"failed" example:"1"`
}

type StarToggleInput struct {
	FeedItemID string `json:"feed_item_id" format:"uuid" binding:"required" example:"018f6f6d-b0de-7b8f-bf91-43bc0b8f4c8a"`
}

type StarToggleResponse struct {
	Starred bool   `json:"starred" example:"true"`
	Message string `json:"message" example:"Item starred"`
}

type StarredFeedItem struct {
	ID             string `json:"id" format:"uuid" example:"018f6f6d-b0de-7b8f-bf91-43bc0b8f4c8a"`
	Title          string `json:"title" example:"An interesting post"`
	Link           string `json:"link" example:"https://example.com/post"`
	Summary        string `json:"summary" example:"Summary text"`
	Author         string `json:"author" example:"Fafa"`
	PublishedAt    string `json:"published_at" format:"date-time" example:"2026-05-25T11:00:00Z"`
	SourceTitle    string `json:"source_title" example:"My Feed"`
	SourceSiteURL  string `json:"source_site_url" example:"https://example.com/feed.xml"`
	SourceImageURL string `json:"source_image_url" example:"https://example.com/logo.png"`
}

type StarredItemsResponse struct {
	Items []StarredFeedItem `json:"items"`
	Page  int               `json:"page" example:"1"`
	Total int               `json:"total" example:"20"`
}

type SaveToggleResponse struct {
	Saved bool `json:"saved" example:"true"`
}

type ReadingListResponse struct {
	Items []model.ReadingListItem `json:"items"`
	Page  int                     `json:"page" example:"1"`
	Total int64                   `json:"total" example:"12"`
}

type RemoveStatusResponse struct {
	Removed bool `json:"removed" example:"true"`
}

type FeedHealthCheckResponse struct {
	SubscriptionID string `json:"subscription_id" format:"uuid" example:"018f6f6d-b0de-7b8f-bf91-43bc0b8f4c8a"`
	HealthStatus   string `json:"health_status" example:"healthy"`
	ErrorMessage   string `json:"error_message,omitempty" example:""`
	LastChecked    string `json:"last_checked,omitempty" format:"date-time" example:"2026-05-25T11:00:00Z"`
	Skipped        bool   `json:"skipped,omitempty" example:"true"`
	Reason         string `json:"reason,omitempty" example:"internal subscription — no external URL to check"`
}

type FeedHealthCheckListResponse struct {
	CheckedCount int                       `json:"checked_count" example:"5"`
	Results      []FeedHealthCheckResponse `json:"results"`
}

type SearchSubscriptionsResponse struct {
	Data  []model.Subscription `json:"data"`
	Count int                  `json:"count" example:"5"`
}

type FeedItemResponse struct {
	Data feedmodule.FeedItemDetailResponse `json:"data"`
}

type SubscriptionActionResponse struct {
	Message      string             `json:"message" example:"Subscribed successfully"`
	Subscription model.Subscription `json:"subscription"`
}

type SubscriptionStatusResponse struct {
	Subscribed   bool               `json:"subscribed" example:"true"`
	Subscription model.Subscription `json:"subscription,omitempty"`
}

type TimelineEventResponse struct {
	Data timelineEventDTO `json:"data"`
}

type TimelineEventListResponse struct {
	Data  []timelineEventDTO `json:"data"`
	Total int64              `json:"total" example:"42"`
	Page  int                `json:"page" example:"1"`
	Limit int                `json:"limit" example:"20"`
}

type TimelinePersonResponse struct {
	Data timelinePersonDTO `json:"data"`
}

type TimelinePersonListResponse struct {
	Data  []timelinePersonDTO `json:"data"`
	Total int64               `json:"total" example:"18"`
	Page  int                 `json:"page" example:"1"`
	Limit int                 `json:"limit" example:"20"`
}

type PersonLocationResponse struct {
	Data model.PersonLocation `json:"data"`
}

type PersonLocationListResponse struct {
	Data []model.PersonLocation `json:"data"`
}

type TimelineRevisionListResponse struct {
	Data []timelineRevisionDTO `json:"data"`
}

type DebateResponse struct {
	Data debate.DebateDTO `json:"data"`
}

type DebateFollowStateResponse struct {
	Data debate.DebateFollowStateDTO `json:"data"`
}

type MonthlyStatsResponse struct {
	Data monthlystats.Report `json:"data"`
}

type WeeklySummaryResponse struct {
	Data weeklysummary.Summary `json:"data"`
}

type DebateListResponse struct {
	Data []debate.DebateListItemDTO `json:"data"`
	Meta httpx.PageMeta             `json:"meta"`
}

type DebateRevisionResponse struct {
	Data debate.DebateRevisionDTO `json:"data"`
}

type DebateRevisionListResponse struct {
	Data []debate.DebateRevisionDTO `json:"data"`
}

type DebateRevisionDiffResponse struct {
	Data debate.RevisionDiffDTO `json:"data"`
}

type DebateVoteResponse struct {
	Data debate_voting.VoteStats `json:"data"`
}

type DebateConclusionListResponse struct {
	Data []model.DebateConclusionEvent `json:"data"`
}

type DebateMessageData struct {
	Message string `json:"message"`
}

type DebateMessageResponse struct {
	Data DebateMessageData `json:"data"`
}

type DebateGraphResponse struct {
	Data debate.DebateGraph `json:"data"`
}

type DebateEntryResponse struct {
	Data debate.DebateEntryDTO `json:"data"`
}

type DebateEntryListResponse struct {
	Data []debate.DebateEntryDTO `json:"data"`
}

type DebateChallengeResponse struct {
	Data debate.DebateChallengeDTO `json:"data"`
}

type DebateChallengeListResponse struct {
	Data []debate.DebateChallengeDTO `json:"data"`
}

type TimelineProposalResponse struct {
	Data service.TimelineProposal `json:"data"`
}

type TimelineProposalListResponse struct {
	Data service.TimelineProposalList `json:"data"`
}

type TimelineProposalDecisionInput struct {
	Decision string `json:"decision" enums:"accept,reject"`
}
