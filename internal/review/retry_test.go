package review

import (
	"testing"

	"github.com/yunqilee69/omnireview/internal/ocr"
)

func mkRes(classes []struct {
	class string
	code  int
	phase string
}) *ocr.Result {
	r := &ocr.Result{RetryReport: &ocr.RetryReport{TotalRequests: len(classes)}}
	for _, c := range classes {
		r.RetryReport.Requests = append(r.RetryReport.Requests, ocr.RetryRequest{
			Attempts: []ocr.RetryAttempt{{
				Attempt: 1, ErrorClass: c.class, StatusCode: c.code, FailurePhase: c.phase,
			}},
		})
	}
	return r
}

func TestClassifyTransientErrorsAreRetried(t *testing.T) {
	cases := []struct {
		name  string
		class string
		code  int
	}{
		{"限流 429", "rate_limited", 429},
		{"供应商 5xx", "provider", 503},
		{"纯 5xx 无分类", "", 500},
		{"超时 408", "", 408},
	}
	for _, c := range cases {
		res := mkRes([]struct {
			class string
			code  int
			phase string
		}{{c.class, c.code, "http"}})
		if d := Classify(res, false, false); !d.Retry {
			t.Fatalf("%s 应重试，得到 %+v", c.name, d)
		}
	}
}

func TestClassifyDeterministicErrorsAreNotRetried(t *testing.T) {
	// 这些重试只会把同一个错误再撞 N 次，白白拖时间还刷日志
	cases := []struct {
		name  string
		class string
		code  int
	}{
		{"鉴权失败", "authentication", 401},
		{"无权限 403", "", 403},
		{"请求非法 400", "invalid_request", 400},
		{"模型不存在 404", "", 404},
	}
	for _, c := range cases {
		res := mkRes([]struct {
			class string
			code  int
			phase string
		}{{c.class, c.code, "http"}})
		d := Classify(res, false, false)
		if d.Retry {
			t.Fatalf("%s 不应重试，得到 %+v", c.name, d)
		}
		if d.Reason == "" {
			t.Fatalf("%s 必须给出不重试的原因", c.name)
		}
	}
}

func TestClassifyCanceledNeverRetries(t *testing.T) {
	// 用户主动中断，自动重试等于无视用户意图
	res := mkRes([]struct {
		class string
		code  int
		phase string
	}{{"cancelled", 0, "context"}})
	if d := Classify(res, false, false); d.Retry {
		t.Fatal("error_class=cancelled 不应重试")
	}
	ok := mkRes([]struct {
		class string
		code  int
		phase string
	}{{"provider", 503, "http"}})
	if d := Classify(ok, true, false); d.Retry {
		t.Fatal("canceled 标记为真时不应重试")
	}
	// phase=context 也算中断
	ctxRes := mkRes([]struct {
		class string
		code  int
		phase string
	}{{"", 0, "context"}})
	if d := Classify(ctxRes, false, false); d.Retry {
		t.Fatal("failure_phase=context 不应重试")
	}
}

func TestClassifyInfraFailure(t *testing.T) {
	// 没拿到 ocr 结果 + 基础设施错误（clone 失败/网络）→ 值得再试
	if d := Classify(nil, false, true); !d.Retry {
		t.Fatal("准备阶段失败应可重试")
	}
	// 没结果也说不出是基础设施问题 → 不乱试
	if d := Classify(nil, false, false); d.Retry {
		t.Fatal("无诊断信息时不应盲目重试")
	}
}

func TestBackoffForIncreases(t *testing.T) {
	prev := BackoffFor(1)
	if prev <= 0 {
		t.Fatal("首次重试应有正等待")
	}
	for i := 2; i <= 5; i++ {
		cur := BackoffFor(i)
		if cur < prev {
			t.Fatalf("第 %d 次等待 %v 不应小于上一次 %v", i, cur, prev)
		}
		prev = cur
	}
}
