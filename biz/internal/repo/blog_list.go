package repo

import (
	"encoding/json"
	"strings"

	"gorm.io/gorm"
	"personal-page-be/biz/internal/domain"
)

type BlogPostListQuery struct {
	Admin                        bool
	Offset, Limit                int
	Query, Category, Tag, SortBy string
	PostID                       uint
}

type BlogPostSummary struct {
	Post     domain.BlogPostEntity     `gorm:"embedded"`
	Revision domain.BlogRevisionEntity `gorm:"embedded;embeddedPrefix:revision_"`
}

type BlogFacetGroup struct {
	Categories, Tags string
	Count            int64
}

type BlogPostPage struct {
	Items           []BlogPostSummary
	Facets          []BlogFacetGroup
	Total, TotalAll int64
}

// Use the same revision for selection, filtering and ordering, without fetching
// Markdown (potentially several MiB) or issuing another query per result.
const blogSummaryColumns = `blog_posts.*,
	rev.id AS revision_id, rev.version AS revision_version,
	rev.updated_at AS revision_updated_at,
	rev.slug AS revision_slug, rev.legacy_permalink AS revision_legacy_permalink,
	rev.title AS revision_title, rev.description AS revision_description,
	rev.cover AS revision_cover, rev.cover_object_path AS revision_cover_object_path,
	rev.categories AS revision_categories, rev.tags AS revision_tags,
	rev.change_summary AS revision_change_summary, rev.author_username AS revision_author_username`

func (r *Repository) ListBlogPosts(q BlogPostListQuery) (*BlogPostPage, error) {
	var page BlogPostPage
	db := r.DB.Model(&domain.BlogPostEntity{})
	revisionID := "blog_posts.published_revision_id"
	if q.Admin {
		revisionID = "COALESCE(NULLIF(blog_posts.draft_revision_id, 0), blog_posts.published_revision_id)"
	} else {
		db = db.Where("blog_posts.status = ?", domain.BlogStatusPublished)
	}
	db = db.Joins("JOIN blog_post_revisions AS rev ON rev.id = " + revisionID +
		" AND rev.post_id = blog_posts.id AND rev.deleted_at IS NULL").Session(&gorm.Session{})

	// Facets cover all visible posts, independent of page and active filters.
	// Grouping the stored JSON arrays works on both MySQL and PostgreSQL.
	if err := db.Select("rev.categories, rev.tags, COUNT(*) AS count").
		Group("rev.categories, rev.tags").Find(&page.Facets).Error; err != nil {
		return nil, err
	}
	for _, group := range page.Facets {
		page.TotalAll += group.Count
	}
	filtered := false
	if q.Admin && q.PostID != 0 {
		db = db.Where("blog_posts.id = ?", q.PostID)
		filtered = true
	}
	if q.Query != "" {
		like := blogContains(q.Query)
		encoded := blogFacetPattern(q.Query, false)
		db = db.Where(`(LOWER(rev.title) LIKE ? ESCAPE '!' OR LOWER(rev.description) LIKE ? ESCAPE '!'
			OR LOWER(rev.categories) LIKE ? ESCAPE '!' OR LOWER(rev.tags) LIKE ? ESCAPE '!')`, like, like, encoded, encoded)
		filtered = true
	}
	if q.Category != "" {
		db = db.Where("LOWER(rev.categories) LIKE ? ESCAPE '!'", blogFacetPattern(q.Category, true))
		filtered = true
	}
	if q.Tag != "" {
		db = db.Where("LOWER(rev.tags) LIKE ? ESCAPE '!'", blogFacetPattern(q.Tag, true))
		filtered = true
	}
	page.Total = page.TotalAll
	if filtered {
		if err := db.Count(&page.Total).Error; err != nil {
			return nil, err
		}
	}
	order := "COALESCE(blog_posts.published_at, blog_posts.created_at) DESC, blog_posts.id DESC"
	if q.SortBy != "time" {
		order = "blog_posts.pinned DESC, blog_posts.pinned_at DESC, " + order
	}
	if err := db.Select(blogSummaryColumns).Order(order).Offset(q.Offset).Limit(q.Limit).Find(&page.Items).Error; err != nil {
		return nil, err
	}
	return &page, nil
}

var escapeBlogLike = strings.NewReplacer("!", "!!", "%", "!%", "_", "!_")

func blogContains(value string) string {
	return "%" + escapeBlogLike.Replace(strings.ToLower(value)) + "%"
}

func blogFacetPattern(value string, exact bool) string {
	encoded, _ := json.Marshal(value)
	if !exact {
		encoded = encoded[1 : len(encoded)-1]
	}
	return blogContains(string(encoded))
}
