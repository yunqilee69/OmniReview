package ocr

import (
	"crypto/sha1"
	"encoding/hex"
	"strings"
)

// Severity 等级，数值越大越严重。
type Severity string

const (
	SevCritical Severity = "critical"
	SevHigh     Severity = "high"
	SevMedium   Severity = "medium"
	SevLow      Severity = "low"
)

// Rank 返回可比较的等级。未知等级按 medium 处理：
// 宁可多报一条，也不要把一个没见过的等级当成噪音静音掉。
func Rank(s Severity) int {
	switch strings.ToLower(strings.TrimSpace(string(s))) {
	case "critical":
		return 4
	case "high":
		return 3
	case "medium", "":
		return 2
	case "low":
		return 1
	}
	return 2
}

// AtLeast 判断 s 是否达到阈值 min。
func AtLeast(s Severity, min Severity) bool {
	return Rank(s) >= Rank(min)
}

// Normalize 把常见写法收敛成 4 档，用于入库与展示。
func Normalize(s Severity) Severity {
	switch Rank(s) {
	case 4:
		return SevCritical
	case 3:
		return SevHigh
	case 1:
		return SevLow
	}
	return SevMedium
}

// Fingerprint 计算一条发现的稳定指纹。
//
// 设计要点（这三点都是踩过的坑）：
//
//  1. **不含行号**。开发智能体修掉一条问题后，后面的行会整体位移；把 start_line
//     放进指纹会让「同一个问题」在下一轮变成「一个新问题」，收敛判定直接失效。
//
//  2. **以 existing_code 为锚**，不用 content。content 是模型生成的措辞，
//     同一个问题换个温度就换一套说法；existing_code 是被命中的原始代码片段，
//     在问题本身没被修之前是字节稳定的。
//
//  3. 只做空白归一，不做语义归并。模糊匹配会把两个相邻的不同缺陷合并成一个，
//     那比多算几条新问题更危险——它会让你误判「已收敛」。
func Fingerprint(c Comment) string {
	anchor := c.ExistingCode
	if strings.TrimSpace(anchor) == "" {
		// 少数情况下模型只给描述不给原始片段，退回 content。
		anchor = c.Content
	}
	h := sha1.New()
	h.Write([]byte(normalize(c.Path)))
	h.Write([]byte{0})
	h.Write([]byte(normalize(c.Category)))
	h.Write([]byte{0})
	h.Write([]byte(normalize(anchor)))
	return hex.EncodeToString(h.Sum(nil))
}

// normalize 折叠空白并去首尾空格。
func normalize(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
