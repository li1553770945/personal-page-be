package file

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/route/param"
	"github.com/glebarez/sqlite"
	"github.com/sirupsen/logrus"
	"gorm.io/gorm"
	"personal-page-be/biz/infra/config"
	"personal-page-be/biz/internal/domain"
	"personal-page-be/biz/internal/repo"
)

type testObject struct {
	exists     atomic.Bool
	failDelete atomic.Bool
}

func (obj *testObject) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPut:
		obj.exists.Store(true)
	case http.MethodDelete:
		if obj.failDelete.Load() {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		obj.exists.Store(false)
		w.WriteHeader(http.StatusNoContent)
	case http.MethodHead, http.MethodGet:
		if !obj.exists.Load() {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Length", "5")
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, "hello")
		}
	}
}

func newTestFileService(t *testing.T) (*FileService, *testObject) {
	t.Helper()
	obj := &testObject{}
	upstream := httptest.NewServer(obj)
	t.Cleanup(upstream.Close)
	t.Setenv("TENCENT_COS_ENDPOINT", upstream.URL)
	t.Setenv("TENCENT_COS_SECRET_ID", "file-test-id")
	t.Setenv("TENCENT_COS_SECRET_KEY", "file-test-key")

	path := filepath.ToSlash(filepath.Join(t.TempDir(), "files.db"))
	db, err := gorm.Open(sqlite.Open(path + "?_pragma=busy_timeout(5000)"))
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(8)
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.Exec("PRAGMA journal_mode=WAL").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&domain.UserEntity{}, &domain.FileEntity{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&domain.UserEntity{Username: "owner", CanUse: true}).Error; err != nil {
		t.Fatal(err)
	}
	return &FileService{Repo: &repo.Repository{DB: db}, Config: &config.Config{}, Logger: logrus.New()}, obj
}

type fileResult struct {
	Code int
	Data struct {
		SignedURL string `json:"signedUrl"`
		UploadID  uint   `json:"uploadId"`
		Size      int64
	}
}

func readFileResult(t *testing.T, c *app.RequestContext, want int) fileResult {
	t.Helper()
	var result fileResult
	if err := json.Unmarshal(c.Response.Body(), &result); err != nil || result.Code != want {
		t.Fatalf("response %s, want code %d, parse error %v", c.Response.Body(), want, err)
	}
	return result
}

func getFile(s *FileService) *app.RequestContext {
	c := app.NewContext(0)
	c.Request.SetRequestURI("/files/download?key=example")
	s.DownloadSignedFile(context.Background(), c)
	return c
}

func TestFinalClaimRetainsObjectUntilSignatureExpires(t *testing.T) {
	s, obj := newTestFileService(t)
	obj.exists.Store(true)
	file := &domain.FileEntity{Key: "example", OSSPath: "hello.txt", Name: "hello.txt", MaxDownload: 1}
	if err := s.Repo.SaveFile(file); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	c := getFile(s)
	result := readFileResult(t, c, 0)
	if !strings.Contains(string(c.Response.Header.Peek("Cache-Control")), "no-store") {
		t.Fatal("signed response must not be cached")
	}
	readFileResult(t, getFile(s), 4004)
	s.cleanupExpiredObjects(start.Add(signedURLLifetime - time.Minute))
	res, err := http.Get(result.Data.SignedURL)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if body, err := io.ReadAll(res.Body); err != nil || string(body) != "hello" {
		t.Fatalf("last link could not fetch object: %s, %v", body, err)
	}
	row, err := s.Repo.FindFileByKey("example")
	if err != nil || row.DownloadCount != 1 || row.CleanupAt == nil || row.CleanupAt.Before(start.Add(signedURLLifetime)) {
		t.Fatalf("expected one claim and future cleanup: %+v, %v", row, err)
	}
	obj.failDelete.Store(true)
	s.cleanupExpiredObjects(start.Add(2 * time.Hour))
	if row, err := s.Repo.FindFileByKey("example"); err != nil || row.ID == 0 {
		t.Fatal("failed COS deletion must keep a row for retry")
	}
	obj.failDelete.Store(false)
	s.cleanupExpiredObjects(start.Add(2 * time.Hour))
	if row, err := s.Repo.FindFileByKey("example"); err != nil || row.ID != 0 || obj.exists.Load() {
		t.Fatal("expected successful cleanup of the object and record")
	}
}

func TestConcurrentFileClaims(t *testing.T) {
	s, obj := newTestFileService(t)
	obj.exists.Store(true)
	file := &domain.FileEntity{Key: "example", OSSPath: "example", Name: "example", MaxDownload: 4}
	if err := s.Repo.SaveFile(file); err != nil {
		t.Fatal(err)
	}
	readFileResult(t, getFile(s), 0)
	if row, err := s.Repo.FindFileByKey("example"); err != nil || row.DownloadCount != 1 || row.CleanupAt != nil {
		t.Fatal("intermediate claim must not mark the object for cleanup")
	}
	var wg sync.WaitGroup
	var claims atomic.Int32
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := getFile(s)
			var r fileResult
			if err := json.Unmarshal(c.Response.Body(), &r); err != nil {
				t.Error(err)
				return
			}
			if r.Code == 0 && r.Data.SignedURL != "" {
				claims.Add(1)
			} else if r.Code != 4004 || r.Data.SignedURL != "" {
				t.Errorf("unexpected rejected claim %s", c.Response.Body())
			}
		}()
	}
	wg.Wait()
	if claims.Load() != file.MaxDownload-1 || !obj.exists.Load() {
		t.Fatalf("admitted %d additional claims, want %d and a live object", claims.Load(), file.MaxDownload-1)
	}
	if row, err := s.Repo.FindFileByKey("example"); err != nil || row.DownloadCount != file.MaxDownload || row.CleanupAt == nil {
		t.Fatal("expected an exhausted share scheduled for cleanup")
	}
}

func TestPendingFileRequiresConfirmedObject(t *testing.T) {
	s, _ := newTestFileService(t)
	ctx := context.WithValue(context.Background(), "username", "owner")
	c := app.NewContext(0)
	c.Request.Header.SetMethod("POST")
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.SetBodyString(`{"name":"example.txt","key":"example","maxDownload":0,"requireConfirmation":true}`)
	c.Request.Header.SetContentLength(len(c.Request.Body()))
	s.UploadFile(ctx, c)
	signed := readFileResult(t, c, 0).Data
	if signed.UploadID == 0 {
		t.Fatal("missing uploadId")
	}
	confirm := func(want int) {
		t.Helper()
		c := app.NewContext(1)
		c.Params = param.Params{{Key: "id", Value: strconv.Itoa(int(signed.UploadID))}}
		s.ConfirmFileUpload(ctx, c)
		readFileResult(t, c, want)
	}
	confirm(5001)
	readFileResult(t, getFile(s), 4004)
	if files, err := s.Repo.ListFiles(nil); err != nil || len(*files) != 0 {
		t.Fatal("unconfirmed file in public list")
	}
	req, err := http.NewRequest(http.MethodPut, signed.SignedURL, strings.NewReader("hello"))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	confirm(0)
	confirm(0)
	s.cleanupExpiredObjects(time.Now().Add(2 * time.Hour))
	c = app.NewContext(0)
	c.Request.SetRequestURI("/files?key=example")
	s.FileInfo(ctx, c)
	if size := readFileResult(t, c, 0).Data.Size; size != 5 {
		t.Fatalf("size %d, want 5", size)
	}
	for i := 0; i < 3; i++ {
		readFileResult(t, getFile(s), 0)
	}
}

func TestExpiredUploadAndSigningFailure(t *testing.T) {
	s, _ := newTestFileService(t)
	expired := time.Now().Add(-time.Hour)
	file := &domain.FileEntity{Key: "example", OSSPath: "test.txt", UploadPending: true, CleanupAt: &expired}
	if err := s.Repo.SaveFile(file); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.Repo.ConfirmFileUpload(file.ID, 1, time.Now()); ok || err != nil {
		t.Fatalf("late confirmation accepted or failed: %v, %v", ok, err)
	}
	s.cleanupExpiredObjects(time.Now())
	if row, err := s.Repo.FindFileByKey("example"); err != nil || row.ID != 0 {
		t.Fatal("expired confirmation should release the key")
	}
	file = &domain.FileEntity{Key: "example", OSSPath: "example", MaxDownload: 1}
	if err := s.Repo.SaveFile(file); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TENCENT_COS_SECRET_ID", "")
	readFileResult(t, getFile(s), 5001)
	if row, err := s.Repo.FindFileByKey("example"); err != nil || row.DownloadCount != 0 || row.CleanupAt != nil {
		t.Fatal("failed signing consumed a claim")
	}
}

func TestLocalFileClaimsStopAtZero(t *testing.T) {
	s, _ := newTestFileService(t)
	file := &domain.FileEntity{FileKey: "local", Count: 1}
	if err := s.Repo.SaveFile(file); err != nil {
		t.Fatal(err)
	}
	for i, want := range []bool{true, false} {
		if got, err := s.Repo.ClaimLocalDownload(file.ID); err != nil || got != want {
			t.Fatalf("local claim %d = %v, %v", i, got, err)
		}
	}
}
