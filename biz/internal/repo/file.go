package repo

import (
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"personal-page-be/biz/internal/domain"
)

func (Repo *Repository) ClaimFileDownload(fileID uint, deleteAfter time.Time) (bool, error) {
	// One conditional UPDATE arbitrates concurrent requests across replicas.
	// MySQL evaluates SET from left to right. Read the old count before
	// incrementing it, and schedule deletion only on the final claim.
	result := Repo.DB.Model(&domain.FileEntity{}).
		Where("id = ? AND cleanup_at IS NULL AND max_download > 0 AND download_count < max_download", fileID).
		Clauses(clause.Set{
			{Column: clause.Column{Name: "cleanup_at"}, Value: gorm.Expr("CASE WHEN download_count + 1 = max_download THEN ? ELSE NULL END", deleteAfter)},
			{Column: clause.Column{Name: "download_count"}, Value: gorm.Expr("download_count + 1")},
			{Column: clause.Column{Name: "updated_at"}, Value: Repo.DB.NowFunc()},
		}).Updates(&domain.FileEntity{})
	return result.RowsAffected == 1, result.Error
}

func (Repo *Repository) ClaimLocalDownload(fileID uint) (bool, error) {
	result := Repo.DB.Model(&domain.FileEntity{}).
		Where("id = ? AND count > 0", fileID).
		Update("count", gorm.Expr("count - 1"))
	return result.RowsAffected == 1, result.Error
}

func (Repo *Repository) ConfirmFileUpload(fileID uint, size int64, now time.Time) (bool, error) {
	result := Repo.DB.Model(&domain.FileEntity{}).
		Where("id = ? AND upload_pending = ? AND cleanup_at > ?", fileID, true, now).
		Updates(map[string]any{"upload_pending": false, "cleanup_at": nil, "size": size})
	return result.RowsAffected == 1, result.Error
}

func (Repo *Repository) ListExpiredFileObjects(now time.Time, afterID uint, limit int) ([]domain.FileEntity, error) {
	var files []domain.FileEntity
	err := Repo.DB.Where("id > ? AND cleanup_at <= ?", afterID, now).
		Order("id ASC").Limit(limit).Find(&files).Error
	return files, err
}

func (Repo *Repository) FindFileByFileKey(fileKey string) (*domain.FileEntity, error) {
	var file domain.FileEntity
	err := Repo.DB.Where("file_key = ?", fileKey).Limit(1).Find(&file).Error
	if err != nil {
		return nil, err
	}
	return &file, nil
}

func (Repo *Repository) FindFileByKey(fileKey string) (*domain.FileEntity, error) {
	var file domain.FileEntity
	err := Repo.DB.Where(&domain.FileEntity{Key: fileKey}).Limit(1).Find(&file).Error
	if err != nil {
		return nil, err
	}
	return &file, nil
}

func (Repo *Repository) FindFileByID(fileID uint) (*domain.FileEntity, error) {
	var file domain.FileEntity
	err := Repo.DB.Where("id = ?", fileID).Limit(1).Find(&file).Error
	if err != nil {
		return nil, err
	}
	return &file, nil
}
func (Repo *Repository) RemoveFile(fileID uint) error {
	err := Repo.DB.Delete(&domain.FileEntity{}, fileID).Error
	if err != nil {
		return err
	}
	return nil
}

func (Repo *Repository) RemoveFileByKey(fileKey string) error {
	return Repo.DB.Where(&domain.FileEntity{Key: fileKey}).Delete(&domain.FileEntity{}).Error
}

func (Repo *Repository) SaveFile(file *domain.FileEntity) error {
	if file.ID == 0 {
		err := Repo.DB.Create(&file).Error
		return err
	} else {
		err := Repo.DB.Save(&file).Error
		return err
	}
}

func (Repo *Repository) FindFileBySaveName(saveName string) (*domain.FileEntity, error) {
	var file domain.FileEntity
	err := Repo.DB.Where("save_name = ?", saveName).Limit(1).Find(&file).Error
	if err != nil {
		return nil, err
	}
	return &file, nil
}

func (Repo *Repository) ListFiles(userID *uint) (*[]domain.FileEntity, error) {
	var files []domain.FileEntity
	query := Repo.DB.Preload("User").Where("cleanup_at IS NULL").Order("created_at desc")
	if userID != nil {
		query = query.Where("user_id = ?", *userID)
	}
	err := query.Find(&files).Error
	if err != nil {
		return nil, err
	}
	return &files, nil
}

func (Repo *Repository) CountFilesByUserID(userID uint) (int64, error) {
	var count int64
	err := Repo.DB.Model(&domain.FileEntity{}).Where("user_id = ?", userID).Count(&count).Error
	return count, err
}
