package api

import (
	"context"

	"github.com/yunqilee69/omnireview/internal/ocr"
	"github.com/yunqilee69/omnireview/internal/store"
)

// taskProgress 尽力给出「这次审查一共几个 bundle、跑到第几个」。
//
// 为什么放在 API 层现算而不是落库：进度是 ocr 自己 session 文件的推导值，
// 每次轮询都在变，落库既写放大又必然滞后。
//
// 任何一步拿不到就返回 nil——进度是锦上添花，不能让它把 /result 变成 500。
func (s *Server) taskProgress(ctx context.Context, t *store.Task) *ocr.Progress {
	if t == nil || t.Status != store.TaskRunning {
		return nil
	}
	sessionFile := ocr.FindSessionFile(s.Cfg.OCR.Home, t.ProjectID, t.OCRStartedAt,
		t.MergeBaseSHA, t.HeadSHA)
	if sessionFile == "" {
		return nil
	}
	p, perr := ocr.ReadProgress(sessionFile)
	if perr != nil {
		return nil
	}
	return p
}
