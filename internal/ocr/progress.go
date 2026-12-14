package ocr

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Progress 描述一次正在跑的审查「一共几个审查单元、已经跑完几个」。
//
// 为什么需要它：一次审查里 29 个文件可能被分成 7 个 bundle 并发跑，
// 用户看到的只有「执行中」三个字，既不知道要做多少、也不知道做到哪了。
// ocr 的最终结果里虽然有 groups，但那是**跑完才有**的——进度必须在运行中可得。
//
// 数据源是 ocr 自己写在 OCR_HOME 下的 session JSONL（它本来就要写，用来 --resume）。
// 这不是我们发明的格式，是 ocr 的现场；解析失败一律降级为「没有进度」，
// 绝不能因为读不懂 session 就让审查本身失败。
type Progress struct {
	// Phase: preparing（准备 diff/规则）| grouping（语义分组）| reviewing（并发审查）
	Phase string `json:"phase"`
	// BundlesTotal 是分组后确定的审查单元数；分组完成前为 0（此时还不知道要跑几个）
	BundlesTotal int `json:"bundles_total"`
	// BundlesDone 是「组内所有文件都到了终态」的单元数
	BundlesDone int `json:"bundles_done"`
	// FilesTotal 是过滤后要审的文件数（来自分组请求里的文件清单）
	FilesTotal int `json:"files_total"`
	// FilesDone / FilesFailed 都算「已处理」：只数成功的话，有失败文件的
	// 任务进度会永远停在 100% 以下，看起来像卡住了。
	FilesDone   int `json:"files_done"`
	FilesFailed int `json:"files_failed"`
}

// groupFileLine 匹配分组请求里的文件清单行，例如：
//
//	[12] MODIFIED   path/to/X.java (+5/-0)
//
// 必须带 (?m)：清单是多行文本，没有多行模式时 ^ 只匹配整段开头，
// 结果就是「只解析出第一个文件」——计数会静默偏小。
var groupFileLine = regexp.MustCompile(`(?m)^\[(\d+)\]\s+\S+\s+(\S+)`)

// ParseSessionProgress 从 session JSONL 推导进度。
//
// 只看四类事件，其余正文全部跳过——单次审查的 session 能到 16MB，
// 逐行完整反序列化既慢又没必要。
func ParseSessionProgress(sc *bufio.Scanner) (*Progress, error) {
	p := &Progress{Phase: "preparing"}
	index := map[int]string{} // 分组请求里的 [i] -> path
	var bundles [][]string
	done := map[string]struct{}{}
	failed := map[string]struct{}{}
	sawGrouping := false

	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		switch {
		case has(line, `"type":"llm_request"`) && has(line, `"filePath":"__grouping__"`):
			sawGrouping = true
			p.Phase = "grouping"
			parseGroupingFileList(line, index)
		case has(line, `"type":"llm_response"`) && has(line, `"filePath":"__grouping__"`):
			bundles = parseGroupingPlan(line, index)
			p.Phase = "reviewing"
		case has(line, `"type":"review_item_done"`):
			if path := parseItemPath(line); path != "" {
				done[path] = struct{}{}
			}
		case has(line, `"type":"review_item_failed"`):
			if path := parseItemPath(line); path != "" {
				failed[path] = struct{}{}
			}
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}

	selected := make(map[string]struct{}, len(index))
	for _, path := range index {
		selected[path] = struct{}{}
	}
	p.FilesTotal = len(selected)
	for path := range done {
		if _, ok := selected[path]; ok {
			p.FilesDone++
		}
	}
	for path := range failed {
		if _, ok := selected[path]; ok {
			p.FilesFailed++
		}
	}

	p.BundlesTotal = len(bundles)
	for _, b := range bundles {
		if len(b) == 0 {
			continue
		}
		settled := true
		for _, f := range b {
			_, okDone := done[f]
			_, okFailed := failed[f]
			if !okDone && !okFailed {
				settled = false
				break
			}
		}
		if settled {
			p.BundlesDone++
		}
	}
	// 分组还没开始时无法知道要跑几个 bundle：只有拿到分组计划才进入 reviewing
	if !sawGrouping {
		p.Phase = "preparing"
	}
	return p, nil
}

func parseGroupingFileList(line []byte, into map[int]string) {
	var ev struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(line, &ev); err != nil {
		return
	}
	for _, m := range ev.Messages {
		if m.Role != "user" {
			continue
		}
		for _, mm := range groupFileLine.FindAllStringSubmatch(m.Content, -1) {
			i, err := strconv.Atoi(mm[1])
			if err != nil {
				continue
			}
			into[i] = mm[2]
		}
	}
}

func parseGroupingPlan(line []byte, index map[int]string) [][]string {
	var ev struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal(line, &ev); err != nil {
		return nil
	}
	var plan []struct {
		Label string `json:"label"`
		Files []int  `json:"files"`
	}
	if err := json.Unmarshal([]byte(ev.Content), &plan); err != nil {
		return nil
	}
	out := make([][]string, 0, len(plan))
	for _, b := range plan {
		paths := make([]string, 0, len(b.Files))
		for _, i := range b.Files {
			if path, ok := index[i]; ok {
				paths = append(paths, path)
			}
		}
		out = append(out, paths)
	}
	return out
}

// parseItemPath 取一条终态事件的路径。
//
// 只取 filePath：它是 ocr 给这一条的稳定标识；newPath/oldPath 在重命名场景下
// 会同时出现，把它们也算进来会让「一个文件」被数两次。
func parseItemPath(line []byte) string {
	var ev struct {
		FilePath string `json:"filePath"`
	}
	if err := json.Unmarshal(line, &ev); err != nil {
		return ""
	}
	return ev.FilePath
}

func has(b []byte, sub string) bool {
	return strings.Contains(string(b), sub)
}

// FindSessionFile 找这次运行对应的 session 文件。
//
// 运行中拿不到 session id（它要等结果落盘才知道），所以只能靠现场反查。
// 判据两条，缺一不可：
//
//  1. mtime 不早于 startedAt —— 排除上一轮遗留的 session；
//  2. session_start 里的 diffFrom/diffTo 与本轮范围一致 —— 排除同项目里
//     同时/刚跑过的其他 session（手工跑 ocr、另一个任务）。
//
// 为什么不在调用方拼出仓库子目录：ocr 用「cwd 里的 / 换成 -」分目录，而 cwd 是
// RepoCache 按 **当前** repo_url 哈希出来的目录。项目一旦改过 repo_url，历史
// session 就留在旧哈希目录下，按当前 URL 去拼会一个都找不到（实测踩过）。
// 扫描子目录与 URL 无关。
//
// 找不到就返回空串——进度是锦上添花，不能因为它让接口报错。
func FindSessionFile(ocrHome, projectID, startedAt, diffFrom, diffTo string) string {
	root := filepath.Join(ocrHome, projectID, "sessions")
	dirs, err := os.ReadDir(root)
	if err != nil {
		return ""
	}
	start, _ := time.Parse(time.RFC3339Nano, startedAt)
	best := ""
	var bestMod time.Time
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		sub := filepath.Join(root, d.Name())
		entries, derr := os.ReadDir(sub)
		if derr != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
				continue
			}
			info, ierr := e.Info()
			if ierr != nil {
				continue
			}
			// 允许 2 秒时钟抖动：ocr 建文件与我们把 started_at 落库是两次取时间
			if !start.IsZero() && info.ModTime().Before(start.Add(-2*time.Second)) {
				continue
			}
			path := filepath.Join(sub, e.Name())
			if !sessionMatchesRange(path, diffFrom, diffTo) {
				continue
			}
			if best == "" || info.ModTime().After(bestMod) {
				best = path
				bestMod = info.ModTime()
			}
		}
	}
	return best
}

// sessionMatchesRange 只读首行（session_start）核对审查范围。
//
// 范围对不上就说明这不是本轮那个 session。只读首行：session 能到 16MB，
// 为了判个范围把整个文件读一遍不值得。
func sessionMatchesRange(path, diffFrom, diffTo string) bool {
	if diffFrom == "" && diffTo == "" {
		return true
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	if !sc.Scan() {
		return false
	}
	var ev struct {
		DiffFrom string `json:"diffFrom"`
		DiffTo   string `json:"diffTo"`
	}
	if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
		return false
	}
	if diffFrom != "" && ev.DiffFrom != diffFrom {
		return false
	}
	if diffTo != "" && ev.DiffTo != diffTo {
		return false
	}
	return true
}

// ReadProgress 读 session 文件并解析进度。
func ReadProgress(path string) (*Progress, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	// session 里有超长行（整段 diff / 工具结果），默认 64KB 会直接失败
	sc.Buffer(make([]byte, 0, 1024*1024), 64*1024*1024)
	return ParseSessionProgress(sc)
}

// SortBundles 只是给测试用的稳定顺序，避免断言依赖 map 迭代顺序。
func SortBundles(b [][]string) [][]string {
	for _, g := range b {
		sort.Strings(g)
	}
	return b
}
