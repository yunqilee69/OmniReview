package ocr

import "testing"

func TestFingerprintIgnoresLineDrift(t *testing.T) {
	// 同一个缺陷，行号因上方插入代码而位移——指纹必须不变。
	a := Comment{Path: "src/A.java", Category: "bug",
		ExistingCode: "for (int i = 0; i <= a.length; i++) {", StartLine: 23, EndLine: 23}
	b := a
	b.StartLine = 31
	b.EndLine = 31
	if Fingerprint(a) != Fingerprint(b) {
		t.Fatal("行号位移不应改变指纹")
	}
}

func TestFingerprintIgnoresWording(t *testing.T) {
	// 同一个缺陷，模型换了一套说法——指纹必须不变。
	const code = "for (int i = 0; i <= a.length; i++) {"
	a := Comment{Path: "src/A.java", Category: "bug", ExistingCode: code,
		Content: "循环条件导致数组越界"}
	b := Comment{Path: "src/A.java", Category: "bug", ExistingCode: code,
		Content: "The loop condition uses <=, so the final iteration throws AIOOBE."}
	if Fingerprint(a) != Fingerprint(b) {
		t.Fatal("措辞变化不应改变指纹")
	}
}

func TestFingerprintNormalizesWhitespace(t *testing.T) {
	a := Comment{Path: "src/A.java", Category: "bug", ExistingCode: "if  (x ==  null) {"}
	b := Comment{Path: "src/A.java", Category: "bug", ExistingCode: "if (x == null) {"}
	if Fingerprint(a) != Fingerprint(b) {
		t.Fatal("空白差异不应改变指纹")
	}
}

func TestFingerprintDistinguishesDifferentFindings(t *testing.T) {
	a := Comment{Path: "src/A.java", Category: "bug", ExistingCode: "for (int i = 0; i <= n; i++)"}
	b := Comment{Path: "src/A.java", Category: "bug", ExistingCode: `if (role == "admin")`}
	if Fingerprint(a) == Fingerprint(b) {
		t.Fatal("不同缺陷必须有不同的指纹")
	}
	// 同为该行代码，但类别不同 → 也应是不同发现
	c := b
	c.Category = "security"
	if Fingerprint(b) == Fingerprint(c) {
		t.Fatal("类别不同应是不同发现")
	}
}

func TestFingerprintFallsBackToContent(t *testing.T) {
	a := Comment{Path: "a.go", Category: "bug", Content: "缺少错误处理"}
	b := Comment{Path: "a.go", Category: "bug", Content: "缺少错误处理", ExistingCode: "   "}
	if Fingerprint(a) != Fingerprint(b) {
		t.Fatal("existing_code 为空时应退回 content")
	}
	if Fingerprint(a) == Fingerprint(Comment{Path: "a.go", Category: "bug", Content: "别的"}) {
		t.Fatal("不同 content 应产生不同指纹")
	}
}

func TestSeverityRank(t *testing.T) {
	if !AtLeast(SevCritical, SevHigh) {
		t.Fatal("critical 应 >= high")
	}
	if AtLeast(SevMedium, SevHigh) {
		t.Fatal("medium 不应 >= high")
	}
	// 未知等级按 medium：不能被静音
	if !AtLeast(Severity("weird"), SevMedium) {
		t.Fatal("未知等级应按 medium 处理")
	}
	if AtLeast(Severity("weird"), SevHigh) {
		t.Fatal("未知等级不应达到 high")
	}
	if got := Normalize(Severity("CRITICAL")); got != SevCritical {
		t.Fatalf("大小写不敏感，得到 %q", got)
	}
}
