package repo

import (
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"personal-page-be/biz/internal/domain"
)

var (
	ErrBlogDraftConflict   = errors.New("draft revision conflict")
	ErrBlogAddressConflict = errors.New("blog address already in use")
)

func (Repo *Repository) CountBlogPosts() (int64, error) {
	var count int64
	err := Repo.DB.Model(&domain.BlogPostEntity{}).Count(&count).Error
	return count, err
}

func (Repo *Repository) HasBlogMigration(key string) (bool, error) {
	var count int64
	err := Repo.DB.Model(&domain.BlogMigrationEntity{}).Where("migration_key = ?", key).Count(&count).Error
	return count > 0, err
}

func (Repo *Repository) SaveBlogMigration(key string) error {
	migration := &domain.BlogMigrationEntity{MigrationKey: key}
	return Repo.DB.Where("migration_key = ?", key).FirstOrCreate(migration).Error
}

func (Repo *Repository) FindBlogPostByID(postID uint) (*domain.BlogPostEntity, error) {
	var post domain.BlogPostEntity
	err := Repo.DB.Where("id = ?", postID).Limit(1).Find(&post).Error
	return &post, err
}

func (Repo *Repository) FindBlogPostBySlug(slug string) (*domain.BlogPostEntity, error) {
	var post domain.BlogPostEntity
	err := blogPostByAddress(Repo.DB, slug).Limit(1).Find(&post).Error
	return &post, err
}

func (Repo *Repository) FindPublishedBlogPostBySlugOrLegacy(value string) (*domain.BlogPostEntity, error) {
	var post domain.BlogPostEntity
	err := blogPostByAddress(Repo.DB, value).Where("status = ?", domain.BlogStatusPublished).Limit(1).Find(&post).Error
	return &post, err
}

func blogAddress(value string) string {
	return strings.TrimPrefix(strings.Trim(value, "/"), "pages/")
}

func blogPostByAddress(db *gorm.DB, value string) *gorm.DB {
	address := blogAddress(value)
	aliases := db.Model(&domain.BlogPostAliasEntity{}).Select("post_id").Where("address = ?", address)
	return db.Where("(slug = ? OR legacy_permalink IN ? OR id IN (?))",
		address, []string{"/pages/" + address + "/", "/" + address + "/"}, aliases)
}

func (Repo *Repository) FindBlogRevisionByID(revisionID uint) (*domain.BlogRevisionEntity, error) {
	var revision domain.BlogRevisionEntity
	err := Repo.DB.Where("id = ?", revisionID).Limit(1).Find(&revision).Error
	return &revision, err
}

func (Repo *Repository) ListBlogRevisions(postID uint) (*[]domain.BlogRevisionEntity, error) {
	var revisions []domain.BlogRevisionEntity
	err := Repo.DB.Where("post_id = ?", postID).Order("version DESC").Find(&revisions).Error
	return &revisions, err
}

func (Repo *Repository) CreateBlogPost(post *domain.BlogPostEntity, revision *domain.BlogRevisionEntity, publish bool) error {
	return Repo.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(post).Error; err != nil {
			return err
		}
		revision.PostID = post.ID
		revision.Version = 1
		revision.Slug, revision.LegacyPermalink = post.Slug, post.LegacyPermalink
		if err := tx.Create(revision).Error; err != nil {
			return err
		}
		post.DraftRevisionID = revision.ID
		if publish {
			return publishBlogRevision(tx, post, revision, revision.CreatedAt)
		}
		return tx.Save(post).Error
	})
}

func (Repo *Repository) SaveBlogDraft(postID, baseRevisionID uint, revision *domain.BlogRevisionEntity, publish bool) (*domain.BlogPostEntity, error) {
	var result domain.BlogPostEntity
	err := Repo.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&result, postID).Error; err != nil {
			return err
		}
		if result.DraftRevisionID != baseRevisionID {
			return ErrBlogDraftConflict
		}
		var maxVersion int
		if err := tx.Model(&domain.BlogRevisionEntity{}).Where("post_id = ?", postID).Select("COALESCE(MAX(version), 0)").Scan(&maxVersion).Error; err != nil {
			return err
		}
		revision.PostID = postID
		revision.Version = maxVersion + 1
		if revision.Slug == "" {
			revision.Slug, revision.LegacyPermalink = result.Slug, result.LegacyPermalink
		}
		if err := tx.Create(revision).Error; err != nil {
			return err
		}
		result.DraftRevisionID = revision.ID
		if publish {
			return publishBlogRevision(tx, &result, revision, time.Now())
		}
		return tx.Save(&result).Error
	})
	return &result, err
}

func (Repo *Repository) PublishBlogPost(postID uint) (*domain.BlogPostEntity, error) {
	var post domain.BlogPostEntity
	err := Repo.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&post, postID).Error; err != nil {
			return err
		}
		if post.DraftRevisionID == 0 {
			return errors.New("missing draft revision")
		}
		var revision domain.BlogRevisionEntity
		if err := tx.Select("id", "slug", "legacy_permalink").Where("post_id = ?", postID).First(&revision, post.DraftRevisionID).Error; err != nil {
			return err
		}
		return publishBlogRevision(tx, &post, &revision, time.Now())
	})
	return &post, err
}

// The caller owns the post row lock. Commit the selected version, canonical
// address and all aliases together, including posts created before aliases.
func publishBlogRevision(tx *gorm.DB, post *domain.BlogPostEntity, revision *domain.BlogRevisionEntity, at time.Time) error {
	if revision.Slug == "" {
		revision.Slug, revision.LegacyPermalink = post.Slug, post.LegacyPermalink
	}
	if post.PublishedRevisionID == 0 || revision.Slug != post.Slug || revision.LegacyPermalink != post.LegacyPermalink {
		addresses := []string{revision.Slug, revision.LegacyPermalink}
		if post.PublishedRevisionID != 0 {
			addresses = append(addresses, post.Slug, post.LegacyPermalink)
		}
		if err := reserveBlogAddresses(tx, post.ID, addresses); err != nil {
			return err
		}
	}
	post.Slug, post.LegacyPermalink = revision.Slug, revision.LegacyPermalink
	post.Status = domain.BlogStatusPublished
	post.PublishedRevisionID = revision.ID
	post.PublishedAt = &at
	return tx.Save(post).Error
}

func reserveBlogAddresses(tx *gorm.DB, postID uint, addresses []string) error {
	var keys, permalinks []string
	var aliases []domain.BlogPostAliasEntity
	seen := map[string]bool{}
	for _, address := range addresses {
		key := blogAddress(address)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		keys = append(keys, key)
		permalinks = append(permalinks, "/pages/"+key+"/", "/"+key+"/")
		aliases = append(aliases, domain.BlogPostAliasEntity{Address: key, PostID: postID})
	}
	// Existing installations have canonical and legacy URLs without alias rows.
	var conflicts int64
	if err := tx.Model(&domain.BlogPostEntity{}).
		Where("id <> ? AND (slug IN ? OR legacy_permalink IN ?)", postID, keys, permalinks).
		Count(&conflicts).Error; err != nil {
		return err
	}
	if conflicts != 0 {
		return ErrBlogAddressConflict
	}
	// A concurrent writer may reserve the same address. The unique key picks
	// one owner. A locking read also sees that winner under MySQL repeatable read.
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&aliases).Error; err != nil {
		return err
	}
	var claims []domain.BlogPostAliasEntity
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("address IN ?", keys).Find(&claims).Error; err != nil {
		return err
	}
	for _, claim := range claims {
		if claim.PostID != postID {
			return ErrBlogAddressConflict
		}
	}
	return nil
}

func (Repo *Repository) SetBlogPostStatus(postID uint, status string) error {
	return Repo.DB.Model(&domain.BlogPostEntity{}).Where("id = ?", postID).Update("status", status).Error
}

func (Repo *Repository) SetBlogPostPinned(postID uint, pinned bool, pinnedAt *time.Time) error {
	return Repo.DB.Model(&domain.BlogPostEntity{}).Where("id = ?", postID).Updates(map[string]interface{}{
		"pinned": pinned, "pinned_at": pinnedAt,
	}).Error
}

func (Repo *Repository) RemoveBlogPost(postID uint) error {
	return Repo.DB.Delete(&domain.BlogPostEntity{}, postID).Error
}

func (Repo *Repository) SaveBlogAsset(asset *domain.BlogAssetEntity) error {
	if asset.ID == 0 {
		return Repo.DB.Create(asset).Error
	}
	return Repo.DB.Save(asset).Error
}

func (Repo *Repository) FindBlogAssetByID(assetID uint) (*domain.BlogAssetEntity, error) {
	var asset domain.BlogAssetEntity
	err := Repo.DB.Where("id = ?", assetID).Limit(1).Find(&asset).Error
	return &asset, err
}

func (Repo *Repository) RemoveBlogAsset(assetID uint) error {
	return Repo.DB.Delete(&domain.BlogAssetEntity{}, assetID).Error
}

func (Repo *Repository) IncrementBlogPostView(postID uint) error {
	return Repo.DB.Model(&domain.BlogPostEntity{}).
		Where("id = ? AND status = ?", postID, domain.BlogStatusPublished).
		UpdateColumn("view_count", gorm.Expr("view_count + ?", 1)).Error
}

func (Repo *Repository) GetBlogPostLike(postID, userID uint) (*domain.BlogLikeEntity, error) {
	var like domain.BlogLikeEntity
	err := Repo.DB.Where("post_id = ? AND user_id = ?", postID, userID).Limit(1).Find(&like).Error
	return &like, err
}

func (Repo *Repository) ToggleBlogPostLike(postID, userID uint) (bool, int64, error) {
	var liked bool
	var count int64
	err := Repo.DB.Transaction(func(tx *gorm.DB) error {
		var post domain.BlogPostEntity
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", postID).First(&post).Error; err != nil {
			return err
		}
		if post.Status != domain.BlogStatusPublished {
			return errors.New("blog post is not published")
		}

		var existing domain.BlogLikeEntity
		if err := tx.Where("post_id = ? AND user_id = ?", postID, userID).Limit(1).Find(&existing).Error; err != nil {
			return err
		}
		if existing.ID != 0 {
			if err := tx.Unscoped().Delete(&existing).Error; err != nil {
				return err
			}
			if post.LikeCount > 0 {
				post.LikeCount--
			}
			liked = false
		} else {
			if err := tx.Create(&domain.BlogLikeEntity{PostID: postID, UserID: userID}).Error; err != nil {
				return err
			}
			post.LikeCount++
			liked = true
		}
		count = post.LikeCount
		return tx.Model(&post).UpdateColumn("like_count", post.LikeCount).Error
	})
	return liked, count, err
}

func (Repo *Repository) CreateBlogComment(comment *domain.BlogCommentEntity) error {
	return Repo.DB.Create(comment).Error
}

func (Repo *Repository) ListApprovedBlogComments(postID uint, offset, limit int) (*[]domain.BlogCommentEntity, int64, error) {
	var comments []domain.BlogCommentEntity
	var count int64
	db := Repo.DB.Model(&domain.BlogCommentEntity{}).
		Where("post_id = ? AND status = ?", postID, domain.BlogCommentStatusApproved)
	if err := db.Count(&count).Error; err != nil {
		return nil, 0, err
	}
	err := db.Order("created_at DESC, id DESC").Offset(offset).Limit(limit).Find(&comments).Error
	return &comments, count, err
}

func (Repo *Repository) ListBlogComments(status string, offset, limit int) (*[]domain.BlogCommentEntity, int64, error) {
	var comments []domain.BlogCommentEntity
	var count int64
	db := Repo.DB.Model(&domain.BlogCommentEntity{})
	if status != "" {
		db = db.Where("status = ?", status)
	}
	if err := db.Count(&count).Error; err != nil {
		return nil, 0, err
	}
	err := db.Order("created_at DESC, id DESC").Offset(offset).Limit(limit).Find(&comments).Error
	return &comments, count, err
}

func (Repo *Repository) ReviewBlogComment(commentID uint, status string, reviewerID uint, reviewerUsername string, reviewedAt time.Time) (*domain.BlogCommentEntity, error) {
	var comment domain.BlogCommentEntity
	err := Repo.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&comment, commentID).Error; err != nil {
			return err
		}
		var post domain.BlogPostEntity
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&post, comment.PostID).Error; err != nil {
			return err
		}

		wasApproved := comment.Status == domain.BlogCommentStatusApproved
		willBeApproved := status == domain.BlogCommentStatusApproved
		if !wasApproved && willBeApproved {
			post.ApprovedCommentCount++
		}
		if wasApproved && !willBeApproved && post.ApprovedCommentCount > 0 {
			post.ApprovedCommentCount--
		}

		comment.Status = status
		comment.ReviewerID = reviewerID
		comment.ReviewerUsername = reviewerUsername
		comment.ReviewedAt = &reviewedAt
		if err := tx.Save(&comment).Error; err != nil {
			return err
		}
		return tx.Model(&post).UpdateColumn("approved_comment_count", post.ApprovedCommentCount).Error
	})
	return &comment, err
}
