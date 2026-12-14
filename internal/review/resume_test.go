package review

import (
	"errors"
	"testing"

	"github.com/yunqilee69/omnireview/internal/ocr"
)

// ocr 拒绝续跑时不能当普通失败反复重试：输入指纹变了（分支推了新提交、
// 选中文件集变了），session 就永远不可用，每次重试都撞同一堵墙。
// 判据来自实测文案：resume rejected: the reviewed input changed since session "..."。
func TestIsResumeRejected(t *testing.T) {
	rejected := &ocr.Outcome{Stderr: `Error: resume rejected: the reviewed input changed since session "3edbb8ca"`}
	if !isResumeRejected(rejected, nil) {
		t.Fatal("stderr 里的 resume rejected 必须被识别，否则每次重试都白撞")
	}

	// 文案被包进 error 时同样要认出来
	if !isResumeRejected(&ocr.Outcome{}, errors.New("ocr 执行失败: resume rejected: input changed")) {
		t.Fatal("error 里的 resume rejected 也必须识别")
	}

	// 普通失败不能被误判：误判会导致白白丢掉可复用的 session，重烧全部 token
	ordinary := &ocr.Outcome{Stderr: "Error: review failed: load diffs: git diff failed"}
	if isResumeRejected(ordinary, errors.New("退出码 1")) {
		t.Fatal("普通失败不该被当成 resume 被拒")
	}
	if isResumeRejected(nil, errors.New("resume rejected")) {
		t.Fatal("out 为 nil 时应保守返回 false")
	}
}
