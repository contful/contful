// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package repository

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// 本文件是 Issue #114 的静态守卫（不依赖 DB）：
//
//	v1.3.0 的"表名统一加 contful_ 前缀"改造漏掉了整个 openapi 模块，
//	导致 openapi 除 /health 外全部路由 500。T01 已逐处修好，本测试把修复固化：
//	  1) 运行期断言：6 个 repository 模型的 TableName() 都以 contful_ 开头；
//	  2) 静态扫描：openapi 模块内不再出现"无前缀表名字面量"。
//
// 静态扫描的口径（为什么不是简单 grep）：
//   - 只检查字符串字面量：`var fields []Field` / `fmt.Errorf("failed to load fields")`
//     这类标识符与提示文案不是表名，直接 grep 会全是假阳性；
//   - 跳过 struct tag 行（含 json: / gorm:）：`Fields map[string]interface{} `json:"fields"``
//     （service/entry.go:48）是响应字段名，不是表名，这是已知假阳性；
//   - 跳过纯注释行：注释里的表名不影响生成的 SQL。

// tablePrefix 所有 openapi 表都必须带的前缀（真实表名见 db/init_pg.sql）。
const tablePrefix = "contful_"

// unprefixedTableNames openapi 侧涉及的全部裸表名。
var unprefixedTableNames = []string{
	"entries",
	"entry_values",
	"fields",
	"schemas",
	"tokens",
	"sites",
	"system_config",
	// v1.8.0：media 字段类型闭环新增 contful_assets 读取路径（repository/asset.go）。
	// 不把 assets 补进名单，新文件里误写裸表名就抓不到（评审 F2 / 共享知识第 24 条）。
	"assets",
}

// structTagMarkers 结构体标签行（json:/gorm:）里的字符串是字段名/列定义，不是表名。
var structTagMarkers = []string{"json:", "gorm:"}

// stringLiteralRe 匹配 Go 源码中的双引号字符串字面量（含转义序列）。
var stringLiteralRe = regexp.MustCompile(`"((?:[^"\\]|\\.)*)"`)

// rawStringLiteralRe 匹配反引号原始字符串字面量（单行内），用于裸 SQL 的 `...` 写法。
var rawStringLiteralRe = regexp.MustCompile("`([^`]*)`")

// sqlKeywordRe 判断一个字面量是否像 SQL（仓库内所有 SQL 关键字均为大写）。
var sqlKeywordRe = regexp.MustCompile(`\b(SELECT|FROM|JOIN|INTO|UPDATE|DELETE|TABLE)\b`)

// TestTableNamesPrefixed 运行期断言：repository 的 6 个模型都带 contful_ 前缀。
//
// 断言的是 TableName() 的返回值本身，不碰 DB —— 表名写错时 GORM 只会在查询时报
// "relation does not exist"，而那时已经是线上 500（Issue #114 的表现）。
func TestTableNamesPrefixed(t *testing.T) {
	var field Field
	var entryValue EntryValue
	var entry Entry
	var schema ContentSchema
	var token APIToken
	var asset Asset

	cases := []struct {
		model    string
		table    string
		wantName string
	}{
		{model: "Field", table: field.TableName(), wantName: tablePrefix + "fields"},
		{model: "EntryValue", table: entryValue.TableName(), wantName: tablePrefix + "entry_values"},
		{model: "Entry", table: entry.TableName(), wantName: tablePrefix + "entries"},
		{model: "ContentSchema", table: schema.TableName(), wantName: tablePrefix + "schemas"},
		{model: "APIToken", table: token.TableName(), wantName: tablePrefix + "tokens"},
		// v1.8.0：media 字段类型的资源读取路径（评审 F2：Asset 也要进运行期断言）
		{model: "Asset", table: asset.TableName(), wantName: tablePrefix + "assets"},
	}

	for _, tc := range cases {
		t.Run(tc.model, func(t *testing.T) {
			if !strings.HasPrefix(tc.table, tablePrefix) {
				t.Errorf("%s.TableName() = %q, want prefix %q", tc.model, tc.table, tablePrefix)
			}
			if tc.table != tc.wantName {
				t.Errorf("%s.TableName() = %q, want %q", tc.model, tc.table, tc.wantName)
			}
		})
	}
}

// TestNoUnprefixedTableNameLiterals 静态扫描：openapi 模块内不得出现无前缀表名字面量。
func TestNoUnprefixedTableNameLiterals(t *testing.T) {
	root := openapiModuleRoot(t)

	scanned := 0
	violations := make([]string, 0, 8)

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			// 跳过隐藏目录与第三方目录，避免把 fixture / 依赖算进来
			name := d.Name()
			if path != root && (strings.HasPrefix(name, ".") || name == "vendor" || name == "node_modules") {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}

		found, err := scanFileForBareTableNames(path)
		if err != nil {
			return err
		}
		scanned++
		violations = append(violations, found...)
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}

	// 扫描范围自检：至少应覆盖 repository(4) + main.go，避免根路径算错导致"零文件零违规"的假通过
	if scanned < 20 {
		t.Fatalf("only %d Go files scanned under %s; root path resolution is likely wrong", scanned, root)
	}

	for _, v := range violations {
		t.Errorf("unprefixed table name literal: %s", v)
	}
}

// openapiModuleRoot 返回 openapi 模块根目录（.../openapi）。
//
// 用测试文件自身的编译期路径推导，因此与 `go test` 的工作目录无关。
func openapiModuleRoot(t *testing.T) string {
	t.Helper()

	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		// 极端兜底：按 go test 的惯例（cwd = 包目录）推导
		root, err := filepath.Abs(filepath.Join("..", ".."))
		if err != nil {
			t.Fatalf("resolve openapi root: %v", err)
		}
		return root
	}

	// .../openapi/internal/repository/table_prefix_test.go → .../openapi
	root := filepath.Dir(filepath.Dir(filepath.Dir(thisFile)))
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("openapi module root %s has no go.mod: %v", root, err)
	}
	return root
}

// scanFileForBareTableNames 扫描单个 Go 文件，返回所有无前缀表名字面量的描述。
func scanFileForBareTableNames(path string) ([]string, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	violations := make([]string, 0, 4)
	for lineNo, line := range strings.Split(string(content), "\n") {
		if isStructTagLine(line) {
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue
		}

		for _, literal := range extractStringLiterals(line) {
			if name, ok := bareTableNameInLiteral(literal); ok {
				violations = append(violations, fmt.Sprintf(
					"%s:%d: %q → 期望 %q", path, lineNo+1, literal, tablePrefix+name))
			}
		}
	}
	return violations, nil
}

// isStructTagLine 是否为 struct tag 行（json:/gorm: 里的字符串是字段名或列定义）。
func isStructTagLine(line string) bool {
	for _, marker := range structTagMarkers {
		if strings.Contains(line, marker) {
			return true
		}
	}
	return false
}

// extractStringLiterals 取出单行内的所有字符串字面量内容（双引号与反引号两种写法）。
func extractStringLiterals(line string) []string {
	literals := make([]string, 0, 4)
	for _, m := range stringLiteralRe.FindAllStringSubmatch(line, -1) {
		literals = append(literals, m[1])
	}
	for _, m := range rawStringLiteralRe.FindAllStringSubmatch(line, -1) {
		literals = append(literals, m[1])
	}
	return literals
}

// bareTableNameInLiteral 判断一个字面量是否在引用无前缀表名，返回命中的裸表名。
//
// 三种形态（就是 Issue #114 实际出现的三种）：
//  1. 精确等于裸表名：`return "entries"`（TableName()）
//  2. 裸表名 + 空格开头（别名写法）：`Table("entry_values ev")`
//  3. 含 SQL 关键字的语句里的裸表名：`Joins("JOIN fields f ON ...")`、`Raw("SELECT ... FROM sites ...")`
//
// 注意："contful_fields" 里的 fields 前面是 `_`，属于标识符字符 → 不算命中（这正是修复后的形态）。
func bareTableNameInLiteral(literal string) (string, bool) {
	trimmed := strings.TrimSpace(literal)
	if trimmed == "" {
		return "", false
	}

	looksLikeSQL := sqlKeywordRe.MatchString(trimmed)

	for _, name := range unprefixedTableNames {
		// 形态 1：精确表名
		if trimmed == name {
			return name, true
		}
		// 形态 2：带别名的表名，如 "entry_values ev"
		if strings.HasPrefix(trimmed, name+" ") {
			return name, true
		}
		// 形态 3：SQL 语句里的裸表名（不能是 contful_xxx 的一部分）
		if looksLikeSQL && containsTableToken(trimmed, name) {
			return name, true
		}
	}
	return "", false
}

// containsTableToken 判断 s 中是否以独立标识符的形式出现 name。
//
// 前后都必须是"非标识符字符"，因此 contful_fields 中的 fields 不会命中。
func containsTableToken(s, name string) bool {
	for offset := 0; offset < len(s); {
		idx := strings.Index(s[offset:], name)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(name)

		beforeOK := start == 0 || !isIdentByte(s[start-1])
		afterOK := end == len(s) || !isIdentByte(s[end])
		if beforeOK && afterOK {
			return true
		}
		offset = start + 1
	}
	return false
}

// isIdentByte 是否为 Go/SQL 标识符字符（下划线、数字、字母）。
func isIdentByte(b byte) bool {
	return b == '_' ||
		(b >= 'a' && b <= 'z') ||
		(b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9')
}
