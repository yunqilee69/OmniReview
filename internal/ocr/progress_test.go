package ocr

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 这份 fixture 是从一次真实运行（29 文件 / 7 个 bundle / 10 完成 / 19 失败）
// 的 session JSONL 里裁出来的：只留 session_start、语义分组请求与响应、
// 以及每个文件的终态事件。断言针对真实产物，ocr 一旦改格式这里就会炸。
func realSession(t *testing.T) *bufio.Scanner {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "session_range_bundles.jsonl"))
	if err != nil {
		t.Fatalf("打开真实 session 样本失败: %v", err)
	}
	t.Cleanup(func() { f.Close() })
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1024*1024), 64*1024*1024)
	return sc
}

func TestParseSessionProgressFromRealSession(t *testing.T) {
	p, err := ParseSessionProgress(realSession(t))
	if err != nil {
		t.Fatal(err)
	}
	if p.Phase != "reviewing" {
		t.Fatalf("分组已完成的 session 应判为 reviewing，实际 %q", p.Phase)
	}
	// 分组请求里列了 29 个文件，响应把它们分成 7 个 bundle
	if p.FilesTotal != 29 {
		t.Fatalf("文件总数应取自分组请求清单，实际 %d", p.FilesTotal)
	}
	if p.BundlesTotal != 7 {
		t.Fatalf("bundle 总数应取自分组响应，实际 %d", p.BundlesTotal)
	}
	// 真实样本里每个文件都到了终态：10 完成 + 19 失败
	if p.FilesDone != 10 {
		t.Fatalf("完成文件数应为 10，实际 %d", p.FilesDone)
	}
	if p.FilesFailed != 19 {
		t.Fatalf("失败文件数应为 19，实际 %d", p.FilesFailed)
	}
	// 失败也算处理完：7 个 bundle 的文件全都到了终态，进度必须能走到 100%
	if p.BundlesDone != 7 {
		t.Fatalf("bundle 应全部结算（失败也算），实际 %d/7", p.BundlesDone)
	}
}

// 空 session（刚起、还没分组）：只能报 preparing，不能编一个总数出来。
func TestParseSessionProgressEmpty(t *testing.T) {
	p, err := ParseSessionProgress(bufio.NewScanner(strings.NewReader("")))
	if err != nil {
		t.Fatal(err)
	}
	if p.Phase != "preparing" || p.BundlesTotal != 0 || p.FilesTotal != 0 {
		t.Fatalf("空 session 应是 preparing 且无计数，实际 %+v", p)
	}
}

// 只有分组请求、还没有响应：处于 grouping，bundle 总数未知（0）。
func TestParseSessionProgressGroupingPending(t *testing.T) {
	line := `{"type":"llm_request","filePath":"__grouping__","messages":[{"role":"user","content":"[0] MODIFIED   a/b.go (+1/-0)\n[1] MODIFIED   a/b_test.go (+2/-0)"}]}`
	p, err := ParseSessionProgress(bufio.NewScanner(strings.NewReader(line + "\n")))
	if err != nil {
		t.Fatal(err)
	}
	if p.Phase != "grouping" {
		t.Fatalf("只有分组请求时应是 grouping，实际 %q", p.Phase)
	}
	if p.FilesTotal != 2 {
		t.Fatalf("文件清单应已解析出来，实际 %d", p.FilesTotal)
	}
	if p.BundlesTotal != 0 {
		t.Fatalf("分组还没出结果时不能编 bundle 数，实际 %d", p.BundlesTotal)
	}
}

// 组内还有文件没到终态时，这个 bundle 不能算完成。
func TestParseSessionProgressPartialBundles(t *testing.T) {
	lines := []string{
		`{"type":"llm_request","filePath":"__grouping__","messages":[{"role":"user","content":"[0] MODIFIED   a/x.go (+1/-0)\n[1] MODIFIED   a/y.go (+1/-0)"}]}`,
		`{"type":"llm_response","filePath":"__grouping__","content":"[{\"label\":\"g1\",\"files\":[0,1]}]"}`,
		`{"type":"review_item_done","filePath":"a/x.go"}`,
	}
	p, err := ParseSessionProgress(bufio.NewScanner(strings.NewReader(strings.Join(lines, "\n") + "\n")))
	if err != nil {
		t.Fatal(err)
	}
	if p.BundlesTotal != 1 || p.BundlesDone != 0 {
		t.Fatalf("组内还有文件没跑完，bundle 不能算完成: %+v", p)
	}
	if p.FilesDone != 1 || p.FilesTotal != 2 {
		t.Fatalf("文件计数不对: %+v", p)
	}
}

// 不在选中集合里的终态事件不能把计数撑爆（例如被 exclude 掉的文件）。
func TestParseSessionProgressIgnoresUnselected(t *testing.T) {
	lines := []string{
		`{"type":"llm_request","filePath":"__grouping__","messages":[{"role":"user","content":"[0] MODIFIED   a/x.go (+1/-0)"}]}`,
		`{"type":"llm_response","filePath":"__grouping__","content":"[{\"label\":\"g1\",\"files\":[0]}]"}`,
		`{"type":"review_item_done","filePath":"a/x.go"}`,
		`{"type":"review_item_done","filePath":"some/excluded.go"}`,
	}
	p, err := ParseSessionProgress(bufio.NewScanner(strings.NewReader(strings.Join(lines, "\n") + "\n")))
	if err != nil {
		t.Fatal(err)
	}
	if p.FilesDone != 1 {
		t.Fatalf("未选中的文件不应计入完成数，实际 %d", p.FilesDone)
	}
}

// 项目改过 repo_url 后，历史 session 会留在旧哈希目录下。
// 查找必须与 URL 无关，否则改一次 URL 进度就整片消失。
func TestFindSessionFileScansAllRepoDirs(t *testing.T) {
	home := t.TempDir()
	oldDir := filepath.Join(home, "prj_1", "sessions", "tmp-old-repo-hash")
	newDir := filepath.Join(home, "prj_1", "sessions", "tmp-new-repo-hash")
	for _, d := range []string{oldDir, newDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	oldFile := filepath.Join(oldDir, "s-old.jsonl")
	newFile := filepath.Join(newDir, "s-new.jsonl")
	now := time.Now()
	if err := os.WriteFile(oldFile, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newFile, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 旧文件明确早于本轮 started_at，必须被排除
	oldT := now.Add(-time.Hour)
	if err := os.Chtimes(oldFile, oldT, oldT); err != nil {
		t.Fatal(err)
	}
	got := FindSessionFile(home, "prj_1", now.Add(-time.Minute).Format(time.RFC3339Nano), "", "")
	if got != newFile {
		t.Fatalf("应选中本轮最新的 session: got %q want %q", got, newFile)
	}
}

// 同一项目里可能同时存在多个 session（手工跑过 ocr、另一个任务刚跑完）。
// 只按 mtime 选会把别人的 session 当成本轮进度——必须再用审查范围核对。
func TestFindSessionFileMatchesDiffRange(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "prj_1", "sessions", "tmp-repo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// 更新的那份是别的范围（手工探测），更旧的那份才是本轮的
	other := filepath.Join(dir, "s-other.jsonl")
	mine := filepath.Join(dir, "s-mine.jsonl")
	if err := os.WriteFile(other, []byte(`{"type":"session_start","diffFrom":"aaa","diffTo":"bbb"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mine, []byte(`{"type":"session_start","diffFrom":"base1","diffTo":"head1"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := os.Chtimes(other, now, now); err != nil {
		t.Fatal(err)
	}
	older := now.Add(-30 * time.Second)
	if err := os.Chtimes(mine, older, older); err != nil {
		t.Fatal(err)
	}

	got := FindSessionFile(home, "prj_1", now.Add(-time.Minute).Format(time.RFC3339Nano), "base1", "head1")
	if got != mine {
		t.Fatalf("应按 diff 范围选中本轮的 session: got %q want %q", got, mine)
	}
	// 范围对不上就返回空，而不是退回「随便给一个」
	if got := FindSessionFile(home, "prj_1", now.Add(-time.Minute).Format(time.RFC3339Nano), "x", "y"); got != "" {
		t.Fatalf("范围完全对不上时应返回空，实际 %q", got)
	}
}
