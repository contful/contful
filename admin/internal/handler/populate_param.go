// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package handler

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// 本文件是 ?populate= 参数解析的 admin 侧实现（v1.7.0：只支持 1 跳展开）。
//
// 为什么会有两份实现：admin 与 openapi 是两个独立 Go module（无 go.work、无共享
// package、两个 Dockerfile 各 COPY 自己的 module），无法零成本共享一份代码
// （见 ai/release-arch-v1.7.0.md §12-U1）。
//
// 因此约定：**规则与错误文案必须与 openapi/internal/service/populate.go 的
// ParsePopulate 逐条一致**，两端各自保留一张同表用例（populate_param_test.go
// 与 populate_test.go / populate_parse_test.go）守住漂移。

const (
	// maxPopulateFields 单请求可点名展开的字段数上限（去重后计数，Q2：超限 400 不静默截断）
	maxPopulateFields = 5

	// maxPopulateNameLen 字段名长度上限（与 contful_fields.name 的 varchar(200) 对齐）
	maxPopulateNameLen = 200
)

// populateNameRe 字段名白名单：只允许字母 / 数字 / 下划线 / 连字符。
//
// 作用有二：
//  1. 防缓存 key 注入 —— 白名单外的名字永远拼不出坏的缓存 key（R4④）；
//  2. 与 contful_fields.name 的真实取值集合对齐，避免把 typo 变成一次无用的 SQL。
//
// 长度由 maxPopulateNameLen 单独判定（正则先做字符集，再判长度，避免超长输入进正则）。
var populateNameRe = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// parsePopulate 解析 ?populate=（逗号分隔的 relation 字段名）。
//
// 规则（与 openapi 侧 service.ParsePopulate 逐条一致，见 ai/release-arch-v1.7.0.md §10.2）：
//  1. 空串 / 全空白 / 全空段 → (nil, nil)：等价于"未请求 populate"，调用方不得改变响应（AC1）；
//  2. 逗号分隔、逐项 TrimSpace、空段忽略；
//  3. 含 "." → 报错，"nested populate is not supported (max depth 1): <name>"（深度 2 排 v1.7.1）；
//  4. 名字超长或不匹配 ^[A-Za-z0-9_-]+$ → 报错，"invalid populate field name: <name>"；
//  5. 去重后 > maxPopulateFields → 报错，"too many populate fields (max 5, got N)"；
//  6. 返回**已排序**切片（canonical，供缓存 key 与同参命中，AC10）。
//
// 错误文案统一指出"哪一项超限"（Q2）：深度 / 字段数 / 名字 三类各自可指认。
// 纯函数：不依赖 DB 与 gin.Context，便于表驱动单测。
func parsePopulate(raw string) ([]string, error) {
	segments := strings.Split(raw, ",")
	fields := make([]string, 0, maxPopulateFields)
	seen := make(map[string]struct{}, len(segments))

	for _, segment := range segments {
		name := strings.TrimSpace(segment)
		if name == "" {
			continue // 空段忽略（规则 2）
		}
		if strings.Contains(name, ".") {
			// 规则 3：1 跳上限。"." 本身也在白名单之外，但深度问题要先给出可指认的文案（AC9）
			return nil, fmt.Errorf("nested populate is not supported (max depth 1): %s", name)
		}
		if len(name) > maxPopulateNameLen || !populateNameRe.MatchString(name) {
			return nil, fmt.Errorf("invalid populate field name: %s", name)
		}
		if _, dup := seen[name]; dup {
			continue // 规则 5 前半：先去重，再计数（重复段不占上限）
		}
		seen[name] = struct{}{}
		fields = append(fields, name)
	}

	if len(fields) == 0 {
		// 规则 1：?populate= / ?populate=, / ?populate= , 一律等同于"未请求 populate"
		return nil, nil
	}
	if len(fields) > maxPopulateFields {
		return nil, fmt.Errorf("too many populate fields (max %d, got %d)", maxPopulateFields, len(fields))
	}

	sort.Strings(fields) // 规则 6：canonical
	return fields, nil
}
