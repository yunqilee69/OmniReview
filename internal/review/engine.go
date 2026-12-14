package review

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yunqilee69/omnireview/internal/ocr"
	"github.com/yunqilee69/omnireview/internal/secret"
	"github.com/yunqilee69/omnireview/internal/store"
)

// Engine 执行一条审查任务：准备仓库 → 算范围 → 调 ocr → 落库。
//
// 它不负责分发（PR 评论 / 通知），那是 dispatcher 的事。
// 这样「审查」和「回写」可以分别重试，互不牵连。
type Engine struct {
	Store   *store.Store
	Box     *secret.Box
	Repos   *ocr.RepoCache
	OCRBin  string
	OCRHome string
	// OutputDir 是 ocr --output 的根目录。必须是确定性路径：
	// serve 重启后要靠「任务表里记的路径」把已经跑完的结果读回来。
	OutputDir string
	Log       *slog.Logger
}

// Execute 执行任务并返回更新后的任务视图。
//
// 约定：无论成功失败，只要拿到了 ocr 的结果文件，就一定会把 findings 和
// result_json 落库——失败现场比成功现场更有排障价值。
func (e *Engine) Execute(ctx context.Context, task *store.Task) (*store.Task, error) {
	log := e.Log.With("task", task.ID, "project", task.ProjectID)

	// 落库用独立 context：中断/超时后 ctx 已取消，若继续用它写数据库，
	// 任务状态就永远停在 running。这是最容易被忽略的一致性坑。
	dbCtx := context.WithoutCancel(ctx)

	proj, err := e.Store.GetProject(ctx, task.ProjectID)
	if err != nil {
		return e.fail(dbCtx, task, "加载项目失败: "+err.Error())
	}

	// 用户可能在排队期间就点了中断
	if task.CancelRequested {
		return e.finishCanceled(dbCtx, task, "任务在开始前被取消")
	}

	repoToken, err := e.box().Open(proj.AccessTokenEnc)
	if err != nil {
		return e.fail(dbCtx, task, "仓库凭据解密失败: "+err.Error())
	}

	// 模型端点、token、思考强度全部写进「本项目专属」的 OCR_HOME/config.json。
	//
	// 不能用 OCR_LLM_* 环境变量：实测一旦设了环境变量，config.json 里的
	// llm.extra_body 就不再注入请求——而 extra_body 是唯一能控制
	// reasoning_effort / thinking 预算的入口。
	home := ocr.ProjectHome(e.OCRHome, proj.ID)
	llmCfg := ocr.LLMConfig{}
	if proj.LLMProfileID != "" {
		prof, perr := e.Store.GetLLMProfile(ctx, proj.LLMProfileID)
		if perr != nil {
			return e.fail(dbCtx, task, "加载模型配置失败: "+perr.Error())
		}
		token, terr := e.box().Open(prof.TokenEnc)
		if terr != nil {
			return e.fail(dbCtx, task, "模型凭据解密失败: "+terr.Error())
		}
		extra, xerr := resolveThinking(prof, proj.Thinking)
		if xerr != nil {
			return e.fail(dbCtx, task, xerr.Error())
		}
		llmCfg = ocr.LLMConfig{
			URL: prof.BaseURL, AuthToken: token, Model: prof.Model,
			Protocol: prof.Protocol, ExtraBody: extra,
		}
	}
	if err := ocr.WriteHomeConfig(home, llmCfg); err != nil {
		return e.fail(dbCtx, task, "写入模型配置失败: "+err.Error())
	}

	baseRef := task.BaseRef
	if baseRef == "" {
		baseRef = proj.DefaultBranch
	}
	headRef := task.HeadRef

	cred := ocr.Credential{Token: repoToken}
	refs := []string{}
	for _, r := range []string{baseRef, headRef} {
		if r != "" {
			refs = append(refs, r)
		}
	}
	if task.HeadSHA != "" {
		refs = append(refs, task.HeadSHA)
	}

	dir, err := e.Repos.Ensure(ctx, proj.RepoURL, cred, refs...)
	if err != nil {
		return e.fail(dbCtx, task, "准备仓库失败: "+err.Error())
	}

	// 规则：这个项目自己的条目 → 合成一份 rule.json → 临时文件传给 ocr
	rulePath, cleanupRules, rerr := e.composeRules(ctx, proj)
	if rerr != nil {
		return e.fail(dbCtx, task, rerr.Error())
	}
	defer cleanupRules()

	spec := ocr.Spec{
		RepoDir:         dir,
		Effort:          proj.Effort,
		Concurrency:     proj.Concurrency,
		TimeoutMin:      proj.TimeoutMin,
		MaxTokensBudget: proj.MaxTokensBudget,
		RulePath:        rulePath,
		Exclude:         proj.Exclude,
		Background:      task.Background,
		Resume:          task.SessionID, // 续跑
	}
	if task.SessionID == "" {
		spec.Resume = ""
	}

	// 结果落点与 pid 必须在 Wait 之前落库：
	// 进程随后就崩、或者 serve 自己重启了，这是唯一能把现场认回来的线索。
	spec.OutputPath = e.OutputPath(task.ID)
	// 起跑前先删掉上一轮留下的结果文件。
	//
	// 不删的后果实测过：重试的任务被重新 claim 之后，reconcile 看到 output_path
	// 还在，就把**上一轮**那份 failed 结果当成本轮的结论收了——任务明明刚开跑，
	// 却立刻被判失败并重新排队，attempt 一路涨到上限。路径按任务 ID 固定是
	// 故意的（重启要能认回现场），所以清理只能发生在起跑这一刻。
	if rerr := os.Remove(spec.OutputPath); rerr != nil && !os.IsNotExist(rerr) {
		log.Warn("清理上一轮结果文件失败", "path", spec.OutputPath, "err", rerr)
	}
	spec.OnStart = func(pid int) {
		if serr := e.Store.SetTaskOCRProcess(dbCtx, task.ID, pid, store.Now(), spec.OutputPath); serr != nil {
			log.Warn("记录 ocr 子进程号失败", "err", serr)
		}
	}
	defer func() {
		if cerr := e.Store.ClearTaskOCRProcess(dbCtx, task.ID); cerr != nil {
			log.Warn("清理 ocr 子进程号失败", "err", cerr)
		}
	}()

	// 计算范围。PR 审查必须显式算 merge-base，见 ocr.MergeBase 的说明。
	mergeBase := task.MergeBaseSHA

	// resolveRef 优先取远端分支，退回本地 ref。
	resolveRef := func(r string) (string, error) {
		if sha, rerr := ocr.Resolve(ctx, dir, "origin/"+r); rerr == nil {
			return sha, nil
		}
		return ocr.Resolve(ctx, dir, r)
	}

	switch task.Kind {
	case store.KindPRReview:
		headSHA := task.HeadSHA
		if headSHA == "" {
			if headRef == "" {
				return e.fail(dbCtx, task, "PR 审查缺少 head 分支或 head_sha")
			}
			if headSHA, err = resolveRef(headRef); err != nil {
				return e.fail(dbCtx, task, "解析 head 提交失败: "+err.Error())
			}
		}
		baseSHA := task.BaseSHA
		if baseSHA == "" {
			if baseSHA, err = resolveRef(baseRef); err != nil {
				return e.fail(dbCtx, task, "解析 base 提交失败: "+err.Error())
			}
		}
		if mergeBase == "" {
			if mergeBase, err = ocr.MergeBase(ctx, dir, baseSHA, headSHA); err != nil {
				return e.fail(dbCtx, task, "计算 merge-base 失败: "+err.Error())
			}
		}
		if n, derr := ocr.DiffStat(ctx, dir, mergeBase, headSHA); derr == nil && n == 0 {
			// 没有改动就别烧 token
			return e.finishSkipped(dbCtx, task, mergeBase, "merge-base..head 之间没有可审改动")
		}
		spec.Mode = ocr.ModeRange
		spec.From = mergeBase
		spec.To = headSHA
		task.HeadSHA = headSHA
		task.BaseSHA = baseSHA
		task.MergeBaseSHA = mergeBase

	case store.KindCodeReview:
		// 服务端只支持分支范围审查；不能退回 workspace，否则 --no-checkout 仓库会被误判为全删。
		if strings.TrimSpace(headRef) == "" || strings.TrimSpace(baseRef) == "" {
			return e.fail(dbCtx, task, "分支审查必须同时提供目标分支和基线分支")
		}
		headSHA, herr := resolveRef(headRef)
		if herr != nil {
			return e.fail(dbCtx, task, "解析分支 "+headRef+" 失败: "+herr.Error())
		}
		baseSHA, berr := resolveRef(baseRef)
		if berr != nil {
			return e.fail(dbCtx, task, "解析基线 "+baseRef+" 失败: "+berr.Error())
		}
		if mergeBase == "" {
			if mergeBase, err = ocr.MergeBase(ctx, dir, baseSHA, headSHA); err != nil {
				return e.fail(dbCtx, task, "计算 merge-base 失败: "+err.Error())
			}
		}
		if mergeBase == headSHA {
			return e.finishSkipped(dbCtx, task, mergeBase,
				"分支 "+headRef+" 与基线 "+baseRef+" 没有差异")
		}
		if n, derr := ocr.DiffStat(ctx, dir, mergeBase, headSHA); derr == nil && n == 0 {
			return e.finishSkipped(dbCtx, task, mergeBase, "该范围没有可审改动")
		}
		spec.Mode = ocr.ModeRange
		spec.From = mergeBase
		spec.To = headSHA
		task.HeadSHA = headSHA
		task.BaseSHA = baseSHA
		task.MergeBaseSHA = mergeBase

	default:
		return e.fail(dbCtx, task, "不支持的审查任务类型: "+string(task.Kind))
	}

	runner := &ocr.Runner{Bin: e.OCRBin, Home: home}

	// 中断通道：同时响应进程上下文和数据库里的 cancel 标记。
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stopWatch := make(chan struct{})
	go e.watchCancel(runCtx, cancel, task.ID, stopWatch)
	defer close(stopWatch)

	log.Info("开始执行 ocr", "mode", string(spec.Mode), "from", spec.From,
		"to", spec.To, "resume", spec.Resume != "")

	out, runErr := runner.Run(runCtx, spec)

	// --resume 会被 ocr 拒绝：它记着上次审查的输入指纹，一旦 ref 指向的提交变了
	// （分支又推了新提交）或选中的文件集变了，就拒绝续跑。这时死守 session 只会
	// 每次都以「resume rejected」失败，重试预算耗尽后任务永远好不了。
	// 正确做法是丢掉 session 从头跑一次——续跑是省 token 的手段，不是正确性要求。
	if spec.Resume != "" && isResumeRejected(out, runErr) {
		log.Warn("ocr 拒绝续跑（输入已变化），改为全新执行", "session", spec.Resume)
		spec.Resume = ""
		task.SessionID = ""
		out, runErr = runner.Run(runCtx, spec)
	}

	if runErr != nil && out == nil {
		if runCtx.Err() != nil {
			// 被中断（worker 关闭 / 超时）而不是环境故障：
			// 标成 canceled，由 worker 决定立即重排而不是退避等待
			return e.finishCanceled(dbCtx, task, "执行被中断: "+runErr.Error())
		}
		return e.fail(dbCtx, task, runErr.Error())
	}

	// 收尾抽成 finalize：重启后「读到一个已经写完的结果文件」和正常跑完
	// 必须给出同一个结论，否则同一个任务会因为「谁收的尾」而状态不同。
	return e.finalize(dbCtx, task, out, mergeBase, runErr)
}

// finalize 把一次 ocr 的产出翻译成任务状态并落库。
func (e *Engine) finalize(ctx context.Context, task *store.Task, out *ocr.Outcome,
	mergeBase string, runErr error) (*store.Task, error) {
	fin := store.TaskFinish{
		MergeBaseSHA: mergeBase,
		ExitCode:     out.ExitCode,
	}
	if out.Result != nil {
		r := out.Result
		fin.SessionID = r.SessionID
		fin.OCRStatus = string(r.Status)
		fin.Message = r.Message
		fin.FilesReviewed = r.Summary.FilesReviewed
		fin.CommentsCount = r.Summary.Comments
		fin.TotalTokens = r.Summary.TotalTokens
		if r.Manifest != nil {
			fin.ElapsedMS = r.Manifest.ElapsedMS
		} else {
			fin.ElapsedMS = out.Duration.Milliseconds()
		}
	}
	if raw, rerr := marshalResult(out); rerr == nil {
		fin.ResultJSON = raw
	}

	// 状态判定：我们自己的状态机，不照抄 ocr。
	switch {
	case out.Canceled || (out.Result != nil && out.Result.IsCancelled()):
		fin.Status = store.TaskCanceled
		if fin.Message == "" {
			fin.Message = "审查被中断"
		}
		if fin.ResultJSON != "" {
			_ = e.persistFindings(ctx, task.ID, out.Result)
		}
		return e.finish(ctx, task, fin)
	case runErr != nil:
		fin.Status = store.TaskFailed
		fin.Error = runErr.Error()
		if out.Result != nil {
			if desc := out.Result.RetryReport.FirstProviderError(); desc != "" {
				fin.Error = desc
			}
		}
		if fin.ResultJSON != "" && out.Result != nil {
			_ = e.persistFindings(ctx, task.ID, out.Result)
		}
		return e.settle(ctx, task, fin, out.Result, false, false)
	case out.Result != nil && out.Result.Status == ocr.StatusSkipped:
		fin.Status = store.TaskCompleted
		return e.finish(ctx, task, fin)
	case out.Result != nil && out.Result.Status == ocr.StatusComplete:
		fin.Status = store.TaskCompleted
		return e.finish(ctx, task, fin)
	default:
		fin.Status = store.TaskFailed
		if fin.Error == "" {
			fin.Error = "ocr 报告审查失败"
			if out.Result != nil {
				if desc := out.Result.RetryReport.FirstProviderError(); desc != "" {
					fin.Error = desc
				}
			}
		}
		if out.Result != nil {
			_ = e.persistFindings(ctx, task.ID, out.Result)
		}
		return e.settle(ctx, task, fin, out.Result, false, false)
	}
}

// outputPath 给出这个任务的结果落点。固定路径，可重现：
// 重启后只要任务表里有它，就能判断「结果是不是已经写完了」。
func (e *Engine) OutputPath(taskID string) string {
	root := e.OutputDir
	if root == "" {
		root = filepath.Join(os.TempDir(), "omnireview-ocr-out")
	}
	return filepath.Join(root, taskID+".json")
}

// IngestResultFile 收一份「已经写完、但等它的 goroutine 已经不在了」的结果。
//
// serve 重启后靠它把任务认回来：不重跑 ocr，只把结论落库。
// 这也是为什么结果路径必须确定性——随机临时名等于把现场弄丢。
func (e *Engine) IngestResultFile(ctx context.Context, task *store.Task) (*store.Task, error) {
	if task.OutputPath == "" {
		return nil, ocr.ErrNoOutput
	}
	raw, err := os.ReadFile(task.OutputPath)
	if err != nil {
		return nil, err
	}
	res, err := ocr.ParseResult(raw)
	if err != nil {
		return nil, err
	}
	out := &ocr.Outcome{Result: res}
	if res.Manifest != nil {
		out.Duration = time.Duration(res.Manifest.ElapsedMS) * time.Millisecond
	}
	// 落库一律用不带取消的 context：重启后这个 ctx 可能已经取消了，
	// 继续用它写库会让任务永远停在 running。
	return e.finalize(context.WithoutCancel(ctx), task, out, task.MergeBaseSHA, nil)
}

// watchCancel 每 2 秒看一眼数据库里的取消标记。
//
// 为什么用轮询而不是通知：中断请求走的是数据库标记（面板可能正在同一个进程里），
// 2 秒的响应延迟换掉一整套通知机制是划算的。
func (e *Engine) watchCancel(ctx context.Context, cancel context.CancelFunc, taskID string, stop <-chan struct{}) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-stop:
			return
		case <-t.C:
			req, err := e.Store.IsCancelRequested(ctx, taskID)
			if err == nil && req {
				e.Log.Info("检测到中断请求，终止 ocr 子进程", "task", taskID)
				cancel()
				return
			}
		}
	}
}

func (e *Engine) box() *secret.Box {
	if e.Box != nil {
		return e.Box
	}
	b, _ := secret.New(make([]byte, 32))
	return b
}

// persistFindings 把 ocr 的 comments 转成 finding 落库。
//
// 注意：**全量入库**，严重度门禁只在分发阶段生效——
// 这样调整阈值不需要重跑（重跑要烧 token）。
func (e *Engine) persistFindings(ctx context.Context, taskID string, r *ocr.Result) error {
	if r == nil {
		return nil
	}
	prev, _ := e.Store.ListFindings(ctx, taskID)
	prevFP := make(map[string]struct{}, len(prev))
	for _, f := range prev {
		prevFP[f.Fingerprint] = struct{}{}
	}
	return e.Store.ReplaceFindings(ctx, taskID, buildFindings(taskID, r.Comments, prevFP))
}

func (e *Engine) finish(ctx context.Context, task *store.Task, f store.TaskFinish) (*store.Task, error) {
	if f.ResultJSON != "" {
		if r, err := ocr.ParseResult([]byte(f.ResultJSON)); err == nil {
			_ = e.persistFindings(ctx, task.ID, r)
		}
	}
	if err := e.Store.FinishTask(ctx, task.ID, f); err != nil {
		return nil, err
	}
	return e.Store.GetTask(ctx, task.ID)
}

// isResumeRejected 判断这次失败是不是「ocr 拒绝续跑」。
//
// 实测文案：`resume rejected: the reviewed input changed since session "<id>"`
// —— ref 指向的提交变了或选中的文件集变了。这类失败重试多少次都是同一个结果，
// 只能丢掉 session 从头跑。判据同时看 stderr 和 error，避免哪一层把文案包了一层。
func isResumeRejected(out *ocr.Outcome, runErr error) bool {
	if out == nil {
		return false
	}
	if strings.Contains(out.Stderr, "resume rejected") {
		return true
	}
	return runErr != nil && strings.Contains(runErr.Error(), "resume rejected")
}

// fail 处理「还没拿到 ocr 结果就失败」的情况（准备仓库、解析 ref、写配置等）。
// 这类多是网络/环境问题，按可重试处理。
func (e *Engine) fail(ctx context.Context, task *store.Task, msg string) (*store.Task, error) {
	e.Log.Error("任务失败", "task", task.ID, "error", msg)
	return e.settle(ctx, task, store.TaskFinish{
		Status: store.TaskFailed, Error: msg,
	}, nil, false, true)
}

// settle 决定一次失败是「重排」还是「就此终结」。
//
// ocr 内部已经会重试（5xx/429，指数退避十几秒），但那个窗口太短，
// 供应商限流常常持续几分钟。这里做任务级重试：稍后整跑一遍，
// 并靠 session_id 续跑，避免重新烧 token。
func (e *Engine) settle(ctx context.Context, task *store.Task, fin store.TaskFinish,
	res *ocr.Result, canceled, infra bool) (*store.Task, error) {

	if fin.Status != store.TaskFailed {
		if err := e.Store.FinishTask(ctx, task.ID, fin); err != nil {
			return nil, err
		}
		return e.Store.GetTask(ctx, task.ID)
	}

	maxAttempts := 3
	if proj, perr := e.Store.GetProject(ctx, task.ProjectID); perr == nil && proj.MaxAttempts >= 0 {
		maxAttempts = proj.MaxAttempts
	}
	d := Classify(res, canceled, infra)

	if d.Retry && task.Attempt+1 < maxAttempts {
		next := time.Now().Add(BackoffFor(task.Attempt + 1))
		// 重试时刻只落 next_retry_at，**不拼进 error**。
		//
		// 拼进 error 就是一句会过期的话：任务重新开跑后字符串还在库里，
		// 面板于是同时显示「执行中」和「将于 23:28:24 自动重试」，而那个时刻
		// 早就过去了。时间戳只由 next_retry_at 承担，前端按它渲染。
		//
		// session 一起带过去：ocr 的 --resume 靠它复用已完成文件，
		// 丢了就等于「重试 = 重烧一遍 token」。
		if ferr := e.Store.ScheduleRetry(ctx, task.ID, task.Attempt+1, next, fin.Error, fin.SessionID); ferr != nil {
			return nil, ferr
		}
		e.Log.Warn("安排自动重试", "task", task.ID, "attempt", task.Attempt+1,
			"max", maxAttempts, "next", next.Format(time.RFC3339), "reason", d.Reason)
		return e.Store.GetTask(ctx, task.ID)
	}

	if d.Retry {
		fin.Message = strings.TrimSpace(fin.Message + " 已达自动重试上限")
	} else {
		fin.Message = strings.TrimSpace(fin.Message + " " + d.Reason)
	}
	if err := e.Store.FinishTask(ctx, task.ID, fin); err != nil {
		return nil, err
	}
	return e.Store.GetTask(ctx, task.ID)
}

func (e *Engine) finishCanceled(ctx context.Context, task *store.Task, msg string) (*store.Task, error) {
	_ = e.Store.FinishTask(ctx, task.ID, store.TaskFinish{
		Status: store.TaskCanceled, Message: msg,
	})
	return e.Store.GetTask(ctx, task.ID)
}

func (e *Engine) finishSkipped(ctx context.Context, task *store.Task, mergeBase, msg string) (*store.Task, error) {
	_ = e.Store.FinishTask(ctx, task.ID, store.TaskFinish{
		Status: store.TaskCompleted, MergeBaseSHA: mergeBase,
		OCRStatus: string(ocr.StatusSkipped), Message: msg,
	})
	return e.Store.GetTask(ctx, task.ID)
}

func marshalResult(out *ocr.Outcome) (string, error) {
	if out == nil || out.Result == nil {
		return "", fmt.Errorf("无结果")
	}
	b, err := json.Marshal(out.Result)
	return string(b), err
}
