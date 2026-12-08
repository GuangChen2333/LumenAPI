// Package claude 只保留协议转换需要的 Claude 模型名判断。
package claude

import (
	"strings"
	"unicode"
)

func IsOpus55(model string) bool   { return normalizeModelID(model) == "claude-opus-5-5" }
func IsSonnet55(model string) bool { return normalizeModelID(model) == "claude-sonnet-5-5" }
func IsHaiku55(model string) bool  { return normalizeModelID(model) == "claude-haiku-5-5" }
func IsFable52(model string) bool  { return normalizeModelID(model) == "claude-fable-5-2" }
func IsMythos52(model string) bool { return normalizeModelID(model) == "claude-mythos-5-2" }

// normalizeModelID 去掉服务商前缀、区域前缀、日期后缀等,得到固定的模型 ID。
func normalizeModelID(model string) string {
	id := strings.ToLower(strings.TrimSpace(model))
	id = strings.TrimPrefix(id, "models/")
	if slash := strings.IndexByte(id, '/'); slash >= 0 {
		id = strings.TrimPrefix(strings.TrimSpace(id[slash+1:]), "models/")
	}
	for _, prefix := range []string{"us.", "eu.", "apac.", "jp.", "au.", "us-gov.", "global."} {
		id = strings.TrimPrefix(id, prefix)
	}
	id = strings.TrimPrefix(id, "anthropic.")
	id = strings.TrimSuffix(id, "-thinking")
	id = strings.NewReplacer("-5.5", "-5-5", "-5.2", "-5-2").Replace(id)
	// 去掉 -YYYYMMDD 日期后缀
	if len(id) >= 9 && id[len(id)-9] == '-' {
		digits := true
		for _, r := range id[len(id)-8:] {
			if !unicode.IsDigit(r) {
				digits = false
				break
			}
		}
		if digits {
			id = id[:len(id)-9]
		}
	}
	return id
}
