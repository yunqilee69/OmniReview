package github

import "testing"

func TestParsePatchLinesBasic(t *testing.T) {
	// 新文件侧从第 10 行开始：3 行上下文 + 1 行新增 = 4 行，与 hunk 头 +10,4 一致
	patch := "@@ -10,3 +10,4 @@ func x() {\n ctxA\n ctxA2\n+added\n ctxB\n"
	got := parsePatchLines(patch)
	for _, want := range []int{10, 11, 12, 13} {
		if _, ok := got[want]; !ok {
			t.Fatalf("行 %d 应在可评论集合里，实际 %v", want, got)
		}
	}
	if len(got) != 4 {
		t.Fatalf("应恰好 4 行可评论，实际 %d: %v", len(got), got)
	}
}

func TestParsePatchLinesDeletionDoesNotConsumeNewLine(t *testing.T) {
	// 删除行不推进新侧行号
	patch := "@@ -5,3 +5,2 @@\n keep\n-removed\n keep2\n"
	got := parsePatchLines(patch)
	if _, ok := got[5]; !ok {
		t.Fatal("5 应在集合内")
	}
	if _, ok := got[6]; !ok {
		t.Fatal("删除行之后的新侧第 6 行应仍在集合内")
	}
	if _, ok := got[7]; ok {
		t.Fatalf("不该有第 7 行: %v", got)
	}
}

func TestParsePatchLinesMultipleHunks(t *testing.T) {
	patch := "@@ -1,2 +1,2 @@\n a\n+b\n" +
		"@@ -50,2 +60,2 @@\n c\n+d\n"
	got := parsePatchLines(patch)
	for _, want := range []int{1, 2, 60, 61} {
		if _, ok := got[want]; !ok {
			t.Fatalf("行 %d 缺失: %v", want, got)
		}
	}
	// 中间未覆盖的行不能出现在集合里——否则我们会发出注定 422 的评论
	if _, ok := got[30]; ok {
		t.Fatal("hunk 之间的行不应可评论")
	}
}

func TestParsePatchLinesEmptyOrNoNewlineMark(t *testing.T) {
	if got := parsePatchLines(""); len(got) != 0 {
		t.Fatalf("空 patch 应返回空集合, got %v", got)
	}
	patch := "@@ -1 +1 @@\n-old\n+new\n\\ No newline at end of file\n"
	got := parsePatchLines(patch)
	if len(got) != 1 {
		t.Fatalf("应只有 1 行可评论, got %v", got)
	}
}

func TestCommentableLinesSkipsFilesWithoutPatch(t *testing.T) {
	files := []PRFile{
		{Filename: "bin/logo.png", Patch: ""}, // 二进制文件没有 patch
		{Filename: "a.go", Patch: "@@ -1,1 +1,2 @@\n x\n+y\n"},
	}
	got := CommentableLines(files)
	if _, ok := got["bin/logo.png"]; ok {
		t.Fatal("无 patch 的文件不应出现在可评论表里")
	}
	if _, ok := got["a.go"][2]; !ok {
		t.Fatalf("a.go 第 2 行应可评论: %v", got)
	}
}

func TestHunkNewStartVariants(t *testing.T) {
	cases := []struct {
		hdr  string
		want int
		ok   bool
	}{
		{"@@ -1,3 +4,5 @@", 4, true},
		{"@@ -1 +1 @@", 1, true},
		{"@@ -10,0 +11,7 @@ func f() {", 11, true},
		{"@@  +1 @@", 1, true},
		{"garbage", 0, false},
		{"@@ -1,3 +0,0 @@", 0, false},
	}
	for _, c := range cases {
		got, ok := hunkNewStart(c.hdr)
		if ok != c.ok || (ok && got != c.want) {
			t.Fatalf("%q → (%d,%v), want (%d,%v)", c.hdr, got, ok, c.want, c.ok)
		}
	}
}

func TestParsePRURL(t *testing.T) {
	_, _, n, err := ParsePRURL("https://github.com/yunqilee69/nebula/pull/42")
	if err != nil || n != 42 {
		t.Fatalf("got n=%d err=%v", n, err)
	}
	if _, _, _, err := ParsePRURL("https://github.com/foo/bar"); err == nil {
		t.Fatal("非 PR 链接应报错")
	}
}
