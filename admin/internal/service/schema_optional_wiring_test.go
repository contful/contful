// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package service

import (
	"os"
	"strings"
	"testing"
)

// 本文件是 v1.9.3（方案 B / `Optional[T]` 三态）在 **service 接线层**的守卫
// （QA 复核轮补充，与 media_used_count_wiring_test.go 同一套路）。
//
// 为什么需要它：`model/optional_test.go` 钉住了三态解码，`schema_optional_test.go`
// 钉住了 clearableJSONB / nullableJSONB 两个翻译函数 —— 但**中间那层 `if req.X.IsSet()`
// 的接线**没有任何断言。真实的 Update / UpdateField 依赖 DB（本模块无 fixture），
// 一旦有人：
//
//	① 把 `if req.X.IsSet()` 改回 `if req.X.HasValue()` → `null` 清空静默失效（退化成 v1.9.1）；
//	② 把 `clearableJSONB` 换成 `nullableJSONB` → config/validation/display 落 NULL → 23502 → 500；
//	③ 删掉 `field.ConditionalDisplay = …` 那一行 → 本期新接的条件显示又哑掉；
//
// 代码照样编译、现有测试照样全绿。这里用源码包含断言把这三条钉死（纯字符串检查，无 DB 依赖）。

// schemaServiceSource 读取同包 service/schema.go 的源码。
func schemaServiceSource(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("schema.go")
	if err != nil {
		t.Fatalf("读取 service/schema.go 失败: %v", err)
	}
	return string(b)
}

// schemaMethodBody 切出 (s *SchemaService) 某个方法的源码段（到下一个顶层 func 为止）。
func schemaMethodBody(src, method string) (string, bool) {
	sig := "func (s *SchemaService) " + method + "("
	i := strings.Index(src, sig)
	if i < 0 {
		return "", false
	}
	rest := src[i:]
	if j := strings.Index(rest, "\nfunc "); j > 0 {
		return rest[:j], true
	}
	return rest, true
}

// stripLineComments 去掉整行注释与行尾注释，避免注释里的示例代码误伤负向断言。
func stripLineComments(src string) string {
	lines := strings.Split(src, "\n")
	for i, line := range lines {
		if idx := strings.Index(line, "//"); idx >= 0 {
			lines[i] = line[:idx]
		}
	}
	return strings.Join(lines, "\n")
}

// compactWhitespace 把连续空白压成单空格，让断言不受 gofmt 换行/对齐影响。
func compactWhitespace(src string) string {
	return strings.Join(strings.Fields(src), " ")
}

// TestOptionalThreeStatesWiredInSchemaService `IsSet()` 三态必须真的被 service 消费，
// 且每个字段走对了解空翻译（NOT NULL 列 → `{}`，可空列 → NULL）。
func TestOptionalThreeStatesWiredInSchemaService(t *testing.T) {
	src := schemaServiceSource(t)

	t.Run("ContentSchemaUpdate.DraftAutosaveInterval", func(t *testing.T) {
		body, ok := schemaMethodBody(src, "Update")
		if !ok {
			t.Fatal("未找到 (s *SchemaService) Update")
		}
		body = compactWhitespace(stripLineComments(body))

		// 三态入口：必须是 IsSet()（IsNull 会被漏掉；HasValue 会把「清空」判成「不改」）
		if !strings.Contains(body, "if req.DraftAutosaveInterval.IsSet() {") {
			t.Error("Update 里缺 `if req.DraftAutosaveInterval.IsSet()` —— 三态入口没了，null 清空会退化成不改")
		}
		// 落库形态：Ptr() 对 null 返回 nil（落 NULL），对 0 返回非 nil 指针（0 是合法值）
		if !strings.Contains(body, "ct.DraftAutosaveInterval = req.DraftAutosaveInterval.Ptr()") {
			t.Error("Update 里缺 `ct.DraftAutosaveInterval = req.DraftAutosaveInterval.Ptr()` —— 清空写不进 entity")
		}
		// 负向：HasValue()/Get() 都表达不了「清空」
		for _, bad := range []string{"DraftAutosaveInterval.HasValue()", "DraftAutosaveInterval.Get()"} {
			if strings.Contains(body, bad) {
				t.Errorf("Update 用了 %s —— 它把「显式 null」和「缺省」混成同一个结果", bad)
			}
		}
	})

	t.Run("FieldUpdate 的 5 个 Optional[JSONB]", func(t *testing.T) {
		body, ok := schemaMethodBody(src, "UpdateField")
		if !ok {
			t.Fatal("未找到 (s *SchemaService) UpdateField")
		}
		body = compactWhitespace(stripLineComments(body))

		// config / validation / display 是 JSONB NOT NULL → 清空只能落 `{}`
		for _, name := range []string{"Config", "Validation", "Display"} {
			want := "if req." + name + ".IsSet() { field." + name + " = clearableJSONB(req." + name + ")"
			if !strings.Contains(body, want) {
				t.Errorf("UpdateField 缺 `%s …` —— 要么三态入口没了，要么走错了解空翻译（这三个列 NOT NULL，落 NULL 会 500）", want)
			}
		}
		// default_value / conditional_display 可空 → 清空落 NULL
		for _, name := range []string{"DefaultValue", "ConditionalDisplay"} {
			want := "if req." + name + ".IsSet() { field." + name + " = nullableJSONB(req." + name + ")"
			if !strings.Contains(body, want) {
				t.Errorf("UpdateField 缺 `%s …` —— 条件显示/默认值的清空写不进 entity", want)
			}
		}
		// 负向：Optional 字段绝不能用 != nil 判断（编译期类型已变，但有人可能写 `IsSet() && req.X.Get() != nil`）
		for _, name := range []string{"Config", "Validation", "Display", "DefaultValue", "ConditionalDisplay"} {
			for _, bad := range []string{"req." + name + ".HasValue()", "req." + name + ".Get()"} {
				if strings.Contains(body, bad) {
					t.Errorf("UpdateField 用了 %s —— 它表达不了「清空」", bad)
				}
			}
		}
	})

	t.Run("CreateField 必须写 ConditionalDisplay（本期新接）", func(t *testing.T) {
		body, ok := schemaMethodBody(src, "CreateField")
		if !ok {
			t.Fatal("未找到 (s *SchemaService) CreateField")
		}
		if !strings.Contains(compactWhitespace(stripLineComments(body)), "ConditionalDisplay: req.ConditionalDisplay") {
			t.Error("CreateField 没有把 ConditionalDisplay 写进 entity —— 创建时传的条件显示会被静默丢弃")
		}
	})
}

// TestClearableAndNullableJSONBStayedSeparate 两个翻译函数的落点不能再被合并：
//
//	`clearableJSONB` → 非 nil 空对象（config/validation/display 三列 NOT NULL）
//	`nullableJSONB`  → nil（default_value/conditional_display 两列可空）
//
// 合并成一个（「清空一律落 NULL」或「一律落 {}」）都会出事：前者 23502，后者
// 让「没有默认值」变成一个看得见但读不出来的 `{}`。
func TestClearableAndNullableJSONBStayedSeparate(t *testing.T) {
	src := schemaServiceSource(t)

	clearable, ok := schemaServiceBody(src, "func clearableJSONB(")
	if !ok {
		t.Fatal("未找到 clearableJSONB（三个 NOT NULL 列的清空翻译）")
	}
	if !strings.Contains(compactWhitespace(stripLineComments(clearable)), "return model.JSONB{}") {
		t.Error("clearableJSONB 的清空分支不再返回空对象 —— config/validation/display 会落 NULL（23502）")
	}

	nullable, ok := schemaServiceBody(src, "func nullableJSONB(")
	if !ok {
		t.Fatal("未找到 nullableJSONB（两个可空列的清空翻译）")
	}
	if !strings.Contains(compactWhitespace(stripLineComments(nullable)), "return nil") {
		t.Error("nullableJSONB 的清空分支不再返回 nil —— default_value/conditional_display 清不掉")
	}
}

// schemaServiceBody 切出 schema.go 里一个顶层函数的源码段（到下一个顶层 func 为止）。
func schemaServiceBody(src, sig string) (string, bool) {
	i := strings.Index(src, sig)
	if i < 0 {
		return "", false
	}
	rest := src[i:]
	if j := strings.Index(rest, "\nfunc "); j > 0 {
		return rest[:j], true
	}
	return rest, true
}
