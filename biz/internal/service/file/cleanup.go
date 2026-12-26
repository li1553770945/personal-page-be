package file

import (
	"context"
	"time"
)

// The schedule lives in MySQL so restarts do not lose delayed deletions.
// Keeping one sweeper per process avoids a timer per share. Concurrent
// sweepers are safe: paths are unique per upload and DELETE is idempotent.
func (s *FileService) runObjectCleanup() {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for now := range ticker.C {
		s.cleanupExpiredObjects(now)
	}
}

func (s *FileService) cleanupExpiredObjects(now time.Time) {
	const batchSize = 100
	// Leave some headroom for clock skew and requests already in flight.
	cutoff := now.Add(-5 * time.Minute)
	var afterID uint
	for {
		files, err := s.Repo.ListExpiredFileObjects(cutoff, afterID, batchSize)
		if err != nil {
			s.Logger.WithError(err).Error("查询过期文件失败")
			return
		}
		for _, file := range files {
			afterID = file.ID
			if err := s.deleteCOSObject(context.Background(), file.OSSPath); err != nil {
				// Keep the row for retry. Avoid logging a URL or signed headers.
				s.Logger.WithField("file_id", file.ID).Warn("删除过期对象失败，下次重试")
				continue
			}
			if err := s.Repo.RemoveFile(file.ID); err != nil {
				s.Logger.WithError(err).WithField("file_id", file.ID).Error("删除过期文件记录失败")
			}
		}
		if len(files) < batchSize {
			return
		}
	}
}
