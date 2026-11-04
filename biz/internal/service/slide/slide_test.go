package slide

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"personal-page-be/biz/infra/config"
	"personal-page-be/biz/internal/domain"
	"personal-page-be/biz/internal/repo"
)

const testSlideSlug = "slide-test"

type slideAssetTestRepository struct {
	repo.IRepository
	slide *domain.SlideEntity
}

func (r *slideAssetTestRepository) FindSlideBySlug(slug string) (*domain.SlideEntity, error) {
	if slug != r.slide.Slug {
		return &domain.SlideEntity{}, nil
	}
	return r.slide, nil
}

type testSlideObject struct {
	contentType string
	body        []byte
}

func newSlideAssetTestService(t *testing.T, protected bool, objects map[string]testSlideObject) (*SlideService, *atomic.Int32) {
	t.Helper()
	requests := &atomic.Int32{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodGet {
			t.Errorf("COS method = %s, want GET", r.Method)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if !strings.Contains(r.Header.Get("Authorization"), "test-cos-id") {
			t.Error("COS request did not use the test signing identity")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		object, ok := objects[r.URL.Path]
		if !ok {
			t.Errorf("unexpected COS object path %q", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", object.contentType)
		_, _ = w.Write(object.body)
	}))
	t.Cleanup(upstream.Close)

	// Override every applicable credential and endpoint, including inherited env.
	// No test request can use the production COS endpoint or signing identity.
	t.Setenv("TENCENT_COS_ENDPOINT", upstream.URL)
	t.Setenv("TENCENT_COS_SECRET_ID", "test-cos-id")
	t.Setenv("TENCENT_COS_SECRET_KEY", "test-cos-key")
	t.Setenv("PERSONAL_PAGE_JWT_KEY", "slide-test-signing-key-at-least-32-bytes")
	entity := &domain.SlideEntity{
		Slug:         testSlideSlug,
		ObjectPrefix: "slides/" + testSlideSlug + "/",
		Protected:    protected,
	}
	entity.ID = 1
	return &SlideService{
		Repo:   &slideAssetTestRepository{slide: entity},
		Config: &config.Config{},
	}, requests
}

func TestServeSlideAssetKeepsPublicModuleDependenciesOnSameOrigin(t *testing.T) {
	base := "/api/slides/" + testSlideSlug + "/assets/"
	tests := []struct {
		name        string
		path        string
		objectPath  string
		contentType string
		body        []byte
		want        []byte
	}{
		{
			name: "entry", path: "", objectPath: "index.html", contentType: "text/html; charset=utf-8",
			body: []byte(`<script type="module" src="/slides/decks/old/assets/main.js"></script>`),
			want: []byte(`<script type="module" src="` + base + `assets/main.js"></script>`),
		},
		{
			name: "module", path: "assets/main.js", objectPath: "assets/main.js", contentType: "application/javascript",
			body: []byte(`import "./chunk.js"; import("./lazy.mjs"); const base="/slides/decks/old/";`),
			want: []byte(`import "./chunk.js"; import("./lazy.mjs"); const base="` + base + `";`),
		},
		{
			name: "relative chunk", path: "assets/chunk.js", objectPath: "assets/chunk.js", contentType: "application/javascript",
			body: []byte(`export const value = 42;`), want: []byte(`export const value = 42;`),
		},
		{
			name: "dynamic module", path: "assets/lazy.mjs", objectPath: "assets/lazy.mjs", contentType: "text/javascript",
			body: []byte(`export default "/slides/decks/old/logo.svg";`), want: []byte(`export default "` + base + `logo.svg";`),
		},
		{
			name: "stylesheet", path: "assets/style.css", objectPath: "assets/style.css", contentType: "text/css",
			body: []byte(`@font-face{src:url("./font.woff2")}body{background:url("/slides/decks/old/logo.svg")}`),
			want: []byte(`@font-face{src:url("./font.woff2")}body{background:url("` + base + `logo.svg")}`),
		},
		{
			name: "binary font", path: "assets/font.woff2", objectPath: "assets/font.woff2", contentType: "font/woff2",
			body: []byte{'w', 'O', 'F', '2', 0, 255, 128}, want: []byte{'w', 'O', 'F', '2', 0, 255, 128},
		},
	}
	objects := make(map[string]testSlideObject, len(tests))
	for _, tc := range tests {
		objects["/slides/"+testSlideSlug+"/"+tc.objectPath] = testSlideObject{tc.contentType, tc.body}
	}
	service, requests := newSlideAssetTestService(t, false, objects)
	h := server.New()
	h.GET("/api/slides/:slug/assets/*path", service.ServeSlideAsset)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			response := ut.PerformRequest(h.Engine, http.MethodGet, base+tc.path, nil)
			if response.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 (deck assets must not redirect to COS)", response.Code)
			}
			if len(response.Header().Peek("Location")) != 0 {
				t.Error("asset response leaks a cross-origin redirect")
			}
			if got := string(response.Header().ContentType()); got != tc.contentType {
				t.Errorf("Content-Type = %q, want %q", got, tc.contentType)
			}
			if !bytes.Equal(response.Body.Bytes(), tc.want) {
				t.Errorf("body = %q, want %q", response.Body.Bytes(), tc.want)
			}
			if got := string(response.Header().Peek("Cache-Control")); got != "public, max-age=300" {
				t.Errorf("Cache-Control = %q", got)
			}
		})
	}
	if got := requests.Load(); got != int32(len(tests)) {
		t.Errorf("COS requests = %d, want %d", got, len(tests))
	}
}

func TestServeSlideAssetProtectsModuleAndKeepsAuthorizedResponsePrivate(t *testing.T) {
	body := []byte(`import "./chunk.js"; export default 42;`)
	service, requests := newSlideAssetTestService(t, true, map[string]testSlideObject{
		"/slides/" + testSlideSlug + "/assets/main.js": {"application/javascript", body},
	})
	h := server.New()
	h.GET("/api/slides/:slug/assets/*path", service.ServeSlideAsset)
	assetURL := "/api/slides/" + testSlideSlug + "/assets/assets/main.js"
	for _, token := range []string{"", "invalid", service.issueSlideAccessToken("another-slide")} {
		response := ut.PerformRequest(h.Engine, http.MethodGet, assetURL, nil,
			ut.Header{Key: "Cookie", Value: fmt.Sprintf("%s=%s", slideAccessCookieName(testSlideSlug), token)})
		if response.Code != http.StatusForbidden {
			t.Errorf("unauthorized status = %d, want 403", response.Code)
		}
	}
	if got := requests.Load(); got != 0 {
		t.Fatalf("unauthorized requests reached COS %d times", got)
	}
	response := ut.PerformRequest(h.Engine, http.MethodGet, assetURL, nil,
		ut.Header{Key: "Cookie", Value: slideAccessCookieName(testSlideSlug) + "=" + service.issueSlideAccessToken(testSlideSlug)})
	if response.Code != http.StatusOK || !bytes.Equal(response.Body.Bytes(), body) {
		t.Fatalf("authorized status/body = %d/%q, want 200/%q", response.Code, response.Body.Bytes(), body)
	}
	if len(response.Header().Peek("Location")) != 0 {
		t.Error("protected asset must not redirect to COS")
	}
	if got := string(response.Header().Peek("Cache-Control")); got != "private, no-store" {
		t.Errorf("Cache-Control = %q, want private, no-store", got)
	}
	if got := string(response.Header().Peek("Vary")); got != "Cookie" {
		t.Errorf("Vary = %q, want Cookie", got)
	}
	if got := requests.Load(); got != 1 {
		t.Errorf("COS requests = %d, want 1", got)
	}
}
