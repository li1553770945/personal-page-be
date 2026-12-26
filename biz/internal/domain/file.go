package domain

import (
	"time"

	"gorm.io/gorm"
	"personal-page-be/biz/internal/do"
)

type FileEntity struct {
	do.BaseModel
	User          UserEntity
	UserID        int
	FileName      string `json:"file_name"`
	FileKey       string `json:"file_key"`
	Count         int    `json:"count"`
	SaveName      string `json:"-"`
	Name          string `json:"name"`
	Key           string `gorm:"column:key" json:"key"`
	OSSPath       string `json:"ossPath"`
	MaxDownload   int32  `json:"maxDownload"`
	DownloadCount int32  `json:"downloadCount"`
	Size          int64  `gorm:"default:0" json:"size"`
	UploadPending bool   `gorm:"not null;default:false" json:"-"`
	// CleanupAt is set for unconfirmed uploads and exhausted shares only. It
	// must not be a DeletedAt: the cleanup worker needs to read these rows.
	CleanupAt       *time.Time `gorm:"index" json:"-"`
	ExpiredTime     gorm.DeletedAt
	DeleteOnOssTime gorm.DeletedAt
}
