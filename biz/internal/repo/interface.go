package repo

import (
	"time"

	"gorm.io/gorm"
	"personal-page-be/biz/internal/domain"
)

type IRepository interface {
	FindUser(username string) (*domain.UserEntity, error)
	FindUserByID(userID uint) (*domain.UserEntity, error)
	FindFirstUserByRole(role string) (*domain.UserEntity, error)
	ListUsers() (*[]domain.UserEntity, error)
	CountUsersByRole(role string, canUseOnly bool) (int64, error)
	SaveUser(user *domain.UserEntity) error
	SaveUserAndAudit(user *domain.UserEntity, audit *domain.AdminAuditLogEntity) error
	RemoveUserAndAudit(userID uint, audit *domain.AdminAuditLogEntity) error
	SaveAIUsage(usage *domain.AIUsageEntity) error
	ReserveAIUsageDailyQuota(quotaDay string, identityKey string, ipKey string, limit int) (bool, error)
	ListAIUsage(userID *uint, startAt *time.Time, endAt *time.Time, model string, channel string) (*[]domain.AIUsageEntity, error)
	CountBlogPosts() (int64, error)
	HasBlogMigration(key string) (bool, error)
	SaveBlogMigration(key string) error
	FindBlogPostByID(postID uint) (*domain.BlogPostEntity, error)
	FindBlogPostBySlug(slug string) (*domain.BlogPostEntity, error)
	FindPublishedBlogPostBySlugOrLegacy(value string) (*domain.BlogPostEntity, error)
	ListBlogPosts(query BlogPostListQuery) (*BlogPostPage, error)
	FindBlogRevisionByID(revisionID uint) (*domain.BlogRevisionEntity, error)
	ListBlogRevisions(postID uint) (*[]domain.BlogRevisionEntity, error)
	CreateBlogPost(post *domain.BlogPostEntity, revision *domain.BlogRevisionEntity, publish bool) error
	SaveBlogDraft(postID, baseRevisionID uint, revision *domain.BlogRevisionEntity, publish bool) (*domain.BlogPostEntity, error)
	PublishBlogPost(postID uint) (*domain.BlogPostEntity, error)
	SetBlogPostStatus(postID uint, status string) error
	SetBlogPostPinned(postID uint, pinned bool, pinnedAt *time.Time) error
	RemoveBlogPost(postID uint) error
	SaveBlogAsset(asset *domain.BlogAssetEntity) error
	FindBlogAssetByID(assetID uint) (*domain.BlogAssetEntity, error)
	RemoveBlogAsset(assetID uint) error
	IncrementBlogPostView(postID uint) error
	GetBlogPostLike(postID, userID uint) (*domain.BlogLikeEntity, error)
	ToggleBlogPostLike(postID, userID uint) (bool, int64, error)
	CreateBlogComment(comment *domain.BlogCommentEntity) error
	ListApprovedBlogComments(postID uint, offset, limit int) (*[]domain.BlogCommentEntity, int64, error)
	ListBlogComments(status string, offset, limit int) (*[]domain.BlogCommentEntity, int64, error)
	ReviewBlogComment(commentID uint, status string, reviewerID uint, reviewerUsername string, reviewedAt time.Time) (*domain.BlogCommentEntity, error)

	FindFileByID(fileID uint) (*domain.FileEntity, error)
	FindFileByFileKey(fileKey string) (*domain.FileEntity, error)
	FindFileByKey(fileKey string) (*domain.FileEntity, error)
	FindFileBySaveName(saveName string) (*domain.FileEntity, error)
	ListFiles(userID *uint) (*[]domain.FileEntity, error)
	CountFilesByUserID(userID uint) (int64, error)
	SaveFile(user *domain.FileEntity) error
	ClaimFileDownload(fileID uint, deleteAfter time.Time) (bool, error)
	ClaimLocalDownload(fileID uint) (bool, error)
	ConfirmFileUpload(fileID uint, size int64, now time.Time) (bool, error)
	ListExpiredFileObjects(now time.Time, afterID uint, limit int) ([]domain.FileEntity, error)
	RemoveFile(fileID uint) error
	RemoveFileByKey(fileKey string) error

	ListSlides() (*[]domain.SlideEntity, error)
	FindSlideByID(slideID uint) (*domain.SlideEntity, error)
	FindSlideBySlug(slug string) (*domain.SlideEntity, error)
	SaveSlide(slide *domain.SlideEntity) error
	RemoveSlide(slideID uint) error

	FindAllMessageCategory() (*[]domain.MessageCategoryEntity, error)
	SaveMessage(entity *domain.MessageEntity) error
	FindMessageByUUID(uuid string) (*domain.MessageEntity, error)
	FindReplyByMessageID(messageId uint) (*domain.ReplyEntity, error)
	SaveReply(entity *domain.ReplyEntity) error
	FindMessageByID(messageId uint) (*domain.MessageEntity, error)
	GetUnreadMsg() (*[]domain.MessageEntity, error)

	FindAllFeedbackCategory() (*[]domain.FeedbackCategoryEntity, error)
	SaveFeedback(entity *domain.FeedbackEntity) error
	FindFeedbackByUUID(uuid string) (*domain.FeedbackEntity, error)
	FindFeedbackByID(feedbackID uint) (*domain.FeedbackEntity, error)
	FindReplyByFeedbackID(feedbackID uint) (*domain.FeedbackReplyEntity, error)
	SaveFeedbackReply(entity *domain.FeedbackReplyEntity) error
	GetUnreadFeedback() (*[]domain.FeedbackEntity, error)

	SaveProject(project *domain.ProjectEntity) error
	RemoveProject(projectID uint) error
	GetProject(projectID uint) (*domain.ProjectEntity, error)
	GetProjectsNum() (int64, error)
	GetProjects(from int, end int, order string, status int) (*[]domain.ProjectEntity, error)
}

type Repository struct {
	DB *gorm.DB
}

func NewRepository(db *gorm.DB) IRepository {
	if err := db.AutoMigrate(&domain.UserEntity{}); err != nil {
		panic("migrate user model failed: " + err.Error())
	}
	if err := db.AutoMigrate(&domain.AdminAuditLogEntity{}); err != nil {
		panic("migrate admin audit log model failed: " + err.Error())
	}
	if err := db.AutoMigrate(&domain.AIUsageEntity{}); err != nil {
		panic("migrate ai usage model failed: " + err.Error())
	}
	if err := db.AutoMigrate(&domain.AIUsageDailyQuotaEntity{}); err != nil {
		panic("migrate ai usage daily quota model failed: " + err.Error())
	}
	if err := db.AutoMigrate(&domain.BlogPostEntity{}); err != nil {
		panic("migrate blog post model failed: " + err.Error())
	}
	if err := db.AutoMigrate(&domain.BlogRevisionEntity{}); err != nil {
		panic("migrate blog revision model failed: " + err.Error())
	}
	if err := db.AutoMigrate(&domain.BlogPostAliasEntity{}); err != nil {
		panic("migrate blog post aliases failed: " + err.Error())
	}
	if err := db.AutoMigrate(&domain.BlogAssetEntity{}); err != nil {
		panic("migrate blog asset model failed: " + err.Error())
	}
	if err := db.AutoMigrate(&domain.BlogMigrationEntity{}); err != nil {
		panic("migrate blog migration model failed: " + err.Error())
	}
	if err := db.AutoMigrate(&domain.BlogLikeEntity{}); err != nil {
		panic("migrate blog like model failed: " + err.Error())
	}
	if err := db.AutoMigrate(&domain.BlogCommentEntity{}); err != nil {
		panic("migrate blog comment model failed: " + err.Error())
	}
	if err := db.AutoMigrate(&domain.FileEntity{}); err != nil {
		panic("migrate file model failed: " + err.Error())
	}
	if err := db.AutoMigrate(&domain.SlideEntity{}); err != nil {
		panic("migrate slide model failed: " + err.Error())
	}
	if err := db.AutoMigrate(&domain.MessageCategoryEntity{}); err != nil {
		panic("migrate message category model failed: " + err.Error())
	}
	if err := db.AutoMigrate(&domain.FeedbackCategoryEntity{}); err != nil {
		panic("migrate feedback category model failed: " + err.Error())
	}
	if err := db.AutoMigrate(&domain.MessageEntity{}); err != nil {
		panic("migrate message model failed: " + err.Error())
	}
	if err := db.AutoMigrate(&domain.FeedbackEntity{}); err != nil {
		panic("migrate feedback model failed: " + err.Error())
	}
	if err := db.AutoMigrate(&domain.ReplyEntity{}); err != nil {
		panic("migrate reply model failed: " + err.Error())
	}
	if err := db.AutoMigrate(&domain.ProjectEntity{}); err != nil {
		panic("migrate project model failed: " + err.Error())
	}
	return &Repository{
		DB: db,
	}
}
