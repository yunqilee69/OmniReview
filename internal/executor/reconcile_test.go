package executor

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/yunqilee69/omnireview/internal/review"
	"github.com/yunqilee69/omnireview/internal/store"
)

func resultFixture(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "ocr", "testdata", "result_complete.json"))
	if err != nil {
		t.Fatalf("读取真实结果样本失败: %v", err)
	}
	return b
}

func newStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func seedTask(t *testing.T, st *store.Store, outPath, session string) *store.Task {
	t.Helper()
	ctx := context.Background()
	if err := st.UpsertProject(ctx, &store.Project{
		ID: "prj_1", Name: "p", RepoFullName: "o/r", RepoURL: "u",
		DefaultBranch: "main", Enabled: true, Effort: "medium", Concurrency: 2,
		TimeoutMin: 15, ReportSeverity: "high", NotifySeverity: "high",
		DispatchJSON: "[]", MaxFixRounds: 2,
	}); err != nil {
		t.Fatal(err)
	}
	task := &store.Task{
		ID: "tsk_1", ProjectID: "prj_1", Kind: store.KindCodeReview,
		TriggerSource: "api", Status: store.TaskRunning,
		SessionID: session, OutputPath: outPath,
		OCRPID: 0, OCRStartedAt: store.Now(), StartedAt: store.Now(),
	}
	created, _, err := st.CreateTask(ctx, task)
	if err != nil {
		t.Fatal(err)
	}
	return created
}

func newExecutor(t *testing.T, st *store.Store, outDir string) *Executor {
	t.Helper()
	return &Executor{
		Store:  st,
		Engine: &review.Engine{Store: st, OutputDir: outDir, Log: testLogger()},
		Log:    testLogger(),
	}
}

// 重启后最理想的情况：ocr 已经写完了结果文件，只是没人收。
// 这时必须直接收尾，不能重跑——重跑等于把已经花掉的 token 再烧一遍。
func TestReconcileIngestsFinishedOutput(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()

	outPath := filepath.Join(t.TempDir(), "tsk_1.json")
	if err := os.WriteFile(outPath, resultFixture(t), 0o600); err != nil {
		t.Fatal(err)
	}
	seedTask(t, st, outPath, "sess-1")

	e := newExecutor(t, st, filepath.Dir(outPath))
	e.reconcile(ctx)

	got, err := st.GetTask(ctx, "tsk_1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != store.TaskCompleted {
		t.Fatalf("结果文件在就该直接收尾，实际 status=%s error=%s", got.Status, got.Error)
	}
	// 结果文件里的 session 才是权威来源：那才是真正跑完这次审查的会话。
	var fixture struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(resultFixture(t), &fixture); err != nil {
		t.Fatal(err)
	}
	if got.SessionID != fixture.SessionID {
		t.Fatalf("session 应取自结果文件: got %q want %q", got.SessionID, fixture.SessionID)
	}
	fs, err := st.ListFindings(ctx, "tsk_1")
	if err != nil {
		t.Fatal(err)
	}
	if len(fs) == 0 {
		t.Fatal("收尾时必须把 findings 落库，否则面板上是空的")
	}
}

// 什么都没有（没结果文件、pid 也没了）：只能带着 session 重排。
// session 必须留着，下次才是 --resume 而不是从零重跑。
func TestReconcileRequeuesWhenNothingLeft(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	seedTask(t, st, filepath.Join(t.TempDir(), "missing.json"), "sess-1")

	e := newExecutor(t, st, t.TempDir())
	e.reconcile(ctx)

	got, err := st.GetTask(ctx, "tsk_1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != store.TaskQueued {
		t.Fatalf("没有现场时应重排，实际 status=%s", got.Status)
	}
	if got.SessionID != "sess-1" {
		t.Fatalf("重排必须保留 session_id（--resume 全靠它）: %q", got.SessionID)
	}
	if got.StartedAt != "" {
		t.Fatalf("重排后不该还留着上一轮的 started_at: %q", got.StartedAt)
	}
}

// 子进程还活着时绝不能重排：那会让同一个审查同时跑两份，
// 一份写文件、一份被覆盖，最后谁也不知道结果是谁的。
func TestReconcileDoesNotRequeueALiveProcess(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	task := seedTask(t, st, filepath.Join(t.TempDir(), "missing.json"), "sess-1")

	// 拿测试进程自己当「还活着的 ocr」，并把 OCRBin 设成命令行的匹配目标
	self, err := os.Executable()
	if err != nil {
		t.Skipf("取不到自身可执行文件: %v", err)
	}
	if err := st.SetTaskOCRProcess(ctx, task.ID, os.Getpid(), store.Now(), task.OutputPath); err != nil {
		t.Fatal(err)
	}

	e := newExecutor(t, st, t.TempDir())
	e.Engine.OCRBin = filepath.Base(self)
	e.reconcile(ctx)

	got, err := st.GetTask(ctx, "tsk_1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != store.TaskRunning {
		t.Fatalf("进程还在时不能重排，实际 status=%s", got.Status)
	}
	if got.OCRPID != os.Getpid() {
		t.Fatalf("pid 应保留: %d", got.OCRPID)
	}
}

// 落库的 JSON 必须能被前端直接消费：任务详情靠它显示现场。
func TestTaskRuntimeFieldsRoundTrip(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	task := seedTask(t, st, "/data/ocr-out/tsk_1.json", "")
	if err := st.SetTaskOCRProcess(ctx, task.ID, 4242, store.Now(), "/data/ocr-out/tsk_1.json"); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.OCRPID != 4242 || got.OutputPath != "/data/ocr-out/tsk_1.json" || got.OCRStartedAt == "" {
		t.Fatalf("现场字段没读回来: %+v", got)
	}
	b, _ := json.Marshal(got)
	for _, k := range []string{"ocr_pid", "ocr_started_at", "output_path"} {
		if !jsonHasKey(b, k) {
			t.Fatalf("JSON 里缺 %s（前端要用）: %s", k, b)
		}
	}
}

func jsonHasKey(b []byte, key string) bool {
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return false
	}
	_, ok := m[key]
	return ok
}
