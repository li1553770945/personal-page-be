package blog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/route/param"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"personal-page-be/biz/infra/config"
	"personal-page-be/biz/internal/domain"
	"personal-page-be/biz/internal/dto"
	"personal-page-be/biz/internal/repo"
)

func testBlogRepository(t *testing.T) *repo.Repository {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = conn.Close() })
	if err := db.AutoMigrate(&domain.BlogPostEntity{}, &domain.BlogRevisionEntity{}, &domain.BlogPostAliasEntity{}, &domain.UserEntity{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&domain.UserEntity{Username: "editor", Role: domain.RoleSuperAdmin, CanUse: true}).Error; err != nil {
		t.Fatal(err)
	}
	return &repo.Repository{DB: db}
}

func listBlogPage(t *testing.T, service *BlogService, query string, admin bool) dto.BlogPostListDTO {
	t.Helper()
	c := app.NewContext(0)
	c.Request.SetRequestURI("/posts?" + query)
	service.listPosts(c, admin)
	var response struct {
		Code int
		Data dto.BlogPostListDTO
	}
	if err := json.Unmarshal(c.Response.Body(), &response); err != nil || response.Code != 0 {
		t.Fatalf("list %q: %v %s", query, err, c.Response.Body())
	}
	return response.Data
}

func TestBlogPaginationAndFacets(t *testing.T) {
	r := testBlogRepository(t)
	service := &BlogService{Repo: r}
	for i := 1; i <= 102; i++ {
		post := &domain.BlogPostEntity{Slug: fmt.Sprintf("article-%d", i), Status: domain.BlogStatusDraft}
		rev := &domain.BlogRevisionEntity{Title: post.Slug, Categories: `["教程"]`, Tags: `["Go"]`, ContentMarkdown: "not a summary"}
		rev.CreatedAt = time.Unix(int64(i), 0)
		if i == 1 {
			rev.Tags = `["Go","go","A_B"]`
			rev.Categories = `["教程","Docker"]`
			rev.Description = "100% complete"
		}
		if i == 102 {
			rev.Tags = `["draft"]`
		}
		if err := r.CreateBlogPost(post, rev, i <= 101); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 2; i++ {
		pinnedAt := time.Unix(int64(10-i), 0)
		if err := r.SetBlogPostPinned(uint(i), true, &pinnedAt); err != nil {
			t.Fatal(err)
		}
	}
	var queries int
	if err := r.DB.Callback().Query().After("gorm:query").Register("blog:count", func(tx *gorm.DB) {
		queries++
		if strings.Contains(tx.Statement.SQL.String(), "content_markdown") {
			t.Errorf("list queried article body: %s", tx.Statement.SQL.String())
		}
	}); err != nil {
		t.Fatal(err)
	}

	first := listBlogPage(t, service, "pageSize=999", false)
	if queries != 2 || first.Total != 101 || first.TotalAll != 101 || first.PageSize != 100 || len(first.Items) != 100 {
		t.Fatalf("queries=%d, total=%d, totalAll=%d, pageSize=%d, returned=%d", queries, first.Total, first.TotalAll, first.PageSize, len(first.Items))
	}
	if first.Items[0].Slug != "article-1" || first.Items[1].Slug != "article-2" || first.Items[0].RevisionID != 1 || first.Items[0].Title != "article-1" || first.Items[0].ViewCount != nil {
		t.Fatalf("unexpected pinned summaries: %+v %+v", first.Items[0], first.Items[1])
	}
	if len(first.Tags) != 2 || first.Tags[0].Label != "Go" || first.Tags[0].Count != 101 || first.Categories[0].Count != 101 {
		t.Fatalf("bad global facets: %+v, %+v", first.Tags, first.Categories)
	}
	queries = 0
	last := listBlogPage(t, service, "pageSize=100&page=2&sort=time", false)
	if queries != 2 || len(last.Items) != 1 || last.Items[0].Slug != "article-1" {
		t.Fatalf("wrong last page: queries=%d, result=%+v", queries, last)
	}
	for _, query := range []string{"q=dOCKer", "q=%25", "q=a_b", "q=article-1&category=docker&tag=a_b"} {
		queries = 0
		page := listBlogPage(t, service, query, false)
		if queries != 3 || page.Total != 1 || page.TotalAll != 101 || len(page.Items) != 1 || page.Items[0].Slug != "article-1" || page.Tags[0].Count != 101 {
			t.Fatalf("filter %q: queries=%d, result=%+v", query, queries, page)
		}
	}
	admin := listBlogPage(t, service, "postId=102", true)
	if admin.Total != 1 || admin.TotalAll != 102 || len(admin.Items) != 1 || admin.Items[0].Status != domain.BlogStatusDraft {
		t.Fatalf("admin ID lookup: %+v", admin)
	}
}

func saveBlogDraft(t *testing.T, service *BlogService, id uint, body string, wantCode int) dto.BlogPostDTO {
	t.Helper()
	c := app.NewContext(1)
	c.Params = param.Params{{Key: "id", Value: strconv.Itoa(int(id))}}
	c.Request.Header.SetMethod("PUT")
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.Header.SetContentLength(len(body))
	c.Request.SetBodyString(body)
	service.SaveDraft(context.WithValue(context.Background(), "username", "editor"), c)
	var response struct {
		Code int
		Data dto.BlogPostDTO
	}
	if err := json.Unmarshal(c.Response.Body(), &response); err != nil || response.Code != wantCode {
		t.Fatalf("save: %v %s", err, c.Response.Body())
	}
	return response.Data
}

func TestBlogDraftIdentityAndAtomicPublish(t *testing.T) {
	r := testBlogRepository(t)
	service := &BlogService{Repo: r}
	post := &domain.BlogPostEntity{Slug: "original", LegacyPermalink: "/pages/old/"}
	rev := &domain.BlogRevisionEntity{Title: "Public", Tags: `["visible"]`, Categories: "[]"}
	if err := r.CreateBlogPost(post, rev, true); err != nil {
		t.Fatal(err)
	}
	// Simulate an article from before the migration: no aliases or revision URL.
	if err := r.DB.Where("post_id = ?", post.ID).Delete(&domain.BlogPostAliasEntity{}).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.DB.Model(rev).UpdateColumns(map[string]any{"slug": nil, "legacy_permalink": nil}).Error; err != nil {
		t.Fatal(err)
	}
	draft := saveBlogDraft(t, service, post.ID, `{"slug":"renamed","legacyPermalink":"pages/changed","title":"Draft","tags":["private"],"baseRevisionId":1}`, 0)
	if draft.Slug != "renamed" || draft.PublishedSlug != "original" || draft.DraftRevisionID == draft.PublishedRevisionID {
		t.Fatalf("draft: %+v", draft)
	}
	public := listBlogPage(t, service, "", false)
	if len(public.Items) != 1 || public.Items[0].Title != "Public" || public.Items[0].Slug != "original" || public.Items[0].LegacyPermalink != "/pages/old/" || public.Tags[0].Label != "visible" {
		t.Fatalf("public article changed before publish: %+v", public)
	}
	admin := listBlogPage(t, service, "", true)
	if len(admin.Items) != 1 || admin.Items[0].Title != "Draft" || admin.Items[0].Slug != "renamed" || admin.Items[0].PublishedSlug != "original" || admin.Items[0].LegacyPermalink != "/pages/changed/" {
		t.Fatalf("draft not reopened: %+v", admin)
	}
	for _, key := range []string{"renamed", "changed"} {
		if got, err := r.FindPublishedBlogPostBySlugOrLegacy(key); err != nil || got.ID != 0 {
			t.Fatalf("unpublished URL reachable via %q: %+v %v", key, got, err)
		}
	}
	saveBlogDraft(t, service, post.ID, `{"slug":"other","title":"Stale","baseRevisionId":1,"publishAfterSave":true}`, 4090)
	published := saveBlogDraft(t, service, post.ID, `{"title":"Ready","baseRevisionId":2,"publishAfterSave":true}`, 0)
	if published.Slug != "renamed" || published.PublishedSlug != "renamed" || published.RevisionID != published.PublishedRevisionID || published.Version != 3 {
		t.Fatalf("atomic publish: %+v", published)
	}
	for _, key := range []string{"original", "/pages/old/", "old", "renamed", "changed"} {
		if got, err := r.FindPublishedBlogPostBySlugOrLegacy(key); err != nil || got.ID != post.ID || got.Slug != "renamed" || got.PublishedRevisionID != published.RevisionID {
			t.Fatalf("old or new URL %q: %+v %v", key, got, err)
		}
	}
	other := &domain.BlogPostEntity{Slug: "second"}
	if err := r.CreateBlogPost(other, &domain.BlogRevisionEntity{Title: "Second"}, true); err != nil {
		t.Fatal(err)
	}
	// A historical address collision must roll back even the new revision.
	_, err := r.SaveBlogDraft(other.ID, other.DraftRevisionID, &domain.BlogRevisionEntity{Slug: "original", Title: "Conflict"}, true)
	if !errors.Is(err, repo.ErrBlogAddressConflict) {
		t.Fatalf("expected alias conflict, got %v", err)
	}
	if history, err := r.ListBlogRevisions(other.ID); err != nil || len(*history) != 1 {
		t.Fatalf("revision leaked: %v %v", history, err)
	}
	saveBlogDraft(t, service, post.ID, `{"title":"Final","slug":"third","legacyPermalink":"","baseRevisionId":3}`, 0)
	final, err := r.PublishBlogPost(post.ID)
	if err != nil || final.Slug != "third" || final.LegacyPermalink != "" || final.DraftRevisionID != final.PublishedRevisionID {
		t.Fatalf("publish separately: %+v %v", final, err)
	}
	if err := r.SetBlogPostStatus(post.ID, domain.BlogStatusDraft); err != nil {
		t.Fatal(err)
	}
	if got, err := r.FindPublishedBlogPostBySlugOrLegacy("original"); err != nil || got.ID != 0 {
		t.Fatalf("withdrawn alias reachable: %+v %v", got, err)
	}
}

func TestBlogLegacyImportAndCommentPagination(t *testing.T) {
	r := testBlogRepository(t)
	if err := r.DB.AutoMigrate(&domain.BlogMigrationEntity{}, &domain.BlogCommentEntity{}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PERSONAL_PAGE_SUPER_ADMIN_USERNAME", "editor")
	service := &BlogService{Repo: r, Config: &config.Config{}}
	service.importLegacyPosts()
	service.importLegacyPosts()
	page := listBlogPage(t, service, "category=docker", false)
	if page.TotalAll != 96 || page.Total != 4 || len(page.Items) != 4 {
		t.Fatalf("imported article totals: %+v", page)
	}
	article := page.Items[0]
	comments := make([]domain.BlogCommentEntity, 102)
	for i := range comments {
		comments[i].PostID = article.DatabaseID
		comments[i].CreatedAt = time.Unix(100, 0)
		comments[i].Status = domain.BlogCommentStatusApproved
	}
	comments[101].Status = domain.BlogCommentStatusPending
	if err := r.DB.CreateInBatches(comments, 20).Error; err != nil {
		t.Fatal(err)
	}
	for _, admin := range []bool{false, true} {
		c := app.NewContext(1)
		c.Params = param.Params{{Key: "slug", Value: article.Slug}}
		c.Request.SetRequestURI("/comments?status=all&pageSize=100&page=2")
		want := 1
		if admin {
			want = 2
			service.ListAdminComments(context.WithValue(context.Background(), "username", "editor"), c)
		} else {
			service.ListPublicComments(context.Background(), c)
		}
		var response struct {
			Code int
			Data dto.BlogCommentListDTO
		}
		if err := json.Unmarshal(c.Response.Body(), &response); err != nil || response.Code != 0 || response.Data.Total != int64(100+want) ||
			len(response.Data.Items) != want || response.Data.Items[want-1].ID != 1 {
			t.Fatalf("comment page (admin=%v): %v %s", admin, err, c.Response.Body())
		}
	}
}
