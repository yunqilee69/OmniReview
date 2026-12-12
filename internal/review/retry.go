package review

import (
	"strconv"
	"strings"
	"time"

	"github.com/yunqilee69/omnireview/internal/ocr"
)

// RetryDecision 说明一次失败该不该重排。
type RetryDecision struct {
	Retry bool
	// Reason 给日志和面板看，说明为什么重试/不重试
	Reason string
}

// retryBackoff 是任务级重试的等待阶梯。
//
// 为什么需要任务级重试：ocr 内部已经会重试（5xx 与 429 默认重试，指数退避
// ~0.5s→1s→2s→4s→7s，401/400 立即停止），但它的重试窗口只有十几秒。
// 供应商限流或短暂故障往往持续几分钟，靠内部重试救不回来——任务会直接失败，
// 而重新跑一遍意味着**重新烧掉全部 token**。
//
// 所以我们补一层：稍后重跑，并且用 --resume 复用已完成文件。
var retryBackoff = []time.Duration{2 * time.Minute, 10 * time.Minute, 30 * time.Minute}

// BackoffFor 返回第 n 次重试（1-based）的等待时长。
func BackoffFor(attempt int) time.Duration {
	if attempt <= 0 {
		attempt = 1
	}
	if attempt <= len(retryBackoff) {
		return retryBackoff[attempt-1]
	}
	return retryBackoff[len(retryBackoff)-1]
}

// Classify 判断一次失败是否值得重试。
//
// 判据全部来自 ocr 的 retry_report（实测字段）：
//
//	error_class: rate_limited | provider | authentication | cancelled | ...
//	failure_phase: http | context
//	status_code: 实际 HTTP 码
//
// 关键原则：**确定性失败不重试**。凭据错了、请求非法、被人中断，
// 重试只会把同一个错误再撞 N 次，白白拖时间还刷一堆日志。
func Classify(res *ocr.Result, canceled bool, infraErr bool) RetryDecision {
	if canceled {
		return RetryDecision{false, "任务被中断，不自动重试"}
	}
	// 没拿到任何 ocr 结果，说明卡在准备阶段（clone/fetch/网络）——这类值得再试
	if res == nil || res.RetryReport == nil {
		if infraErr {
			return RetryDecision{true, "准备阶段失败（仓库/网络），稍后重试"}
		}
		return RetryDecision{false, "无可用诊断信息，不自动重试"}
	}

	retryable := false
	terminal := ""
	for _, req := range res.RetryReport.Requests {
		for _, a := range req.Attempts {
			switch strings.ToLower(a.ErrorClass) {
			case "cancelled":
				return RetryDecision{false, "任务被中断，不自动重试"}
			case "authentication", "auth", "permission", "invalid_request", "bad_request":
				terminal = a.ErrorClass
			case "rate_limited", "provider", "timeout", "network", "overloaded", "server":
				retryable = true
			}
			switch {
			case a.StatusCode == 408, a.StatusCode == 425, a.StatusCode == 429,
				a.StatusCode == 409, a.StatusCode >= 500:
				retryable = true
			case a.StatusCode == 400, a.StatusCode == 401, a.StatusCode == 403,
				a.StatusCode == 404, a.StatusCode == 422:
				if terminal == "" {
					terminal = "http " + strconv.Itoa(a.StatusCode)
				}
			}
			if strings.EqualFold(a.FailurePhase, "context") {
				return RetryDecision{false, "任务被中断，不自动重试"}
			}
		}
	}
	if retryable {
		return RetryDecision{true, "供应商限流/临时故障，稍后重试"}
	}
	if terminal != "" {
		return RetryDecision{false, "确定性失败（" + terminal + "），重试不会改变结果，请先修配置"}
	}
	return RetryDecision{false, "未识别为可重试的错误"}
}
