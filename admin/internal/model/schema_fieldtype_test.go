// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"reflect"
	"strings"
	"testing"
)

// 本文件是「字段类型白名单」的漂移守卫（v1.8.0 / Q7 / 共享知识第 23 条）。
//
// 唯一事实源是 AllowedFieldTypes；DTO 的 `binding:"oneof=…"` 是真正的闸门（F18）。
// 两者分处两个文件、两份字面量 → 一旦只改一处就会静默分叉（DTO 放行但服务层拒绝 =
// 用户看到 500；服务层放行但 DTO 接受 = 白名单形同虚设）。本测试用反射把 DTO tag
// 里的 oneof 列表读出来逐条比对，任何一处漏改都会 fail。

// oneofValuesOf 从 binding tag 里取出 oneof 白名单（保持声明的顺序）。
//
// binding 形如 `required,oneof=text rich_text …`：按 "," 切段，找到以 "oneof=" 开头的段，
// 再把该段按空格切成取值列表（validator/v10 的 oneof 语法即为空格分隔）。
func oneofValuesOf(t *testing.T, tag string) []string {
	t.Helper()

	for _, segment := range strings.Split(tag, ",") {
		if !strings.HasPrefix(segment, "oneof=") {
			continue
		}
		values := strings.Fields(strings.TrimPrefix(segment, "oneof="))
		if len(values) == 0 {
			t.Fatalf("binding tag 的 oneof 列表为空: %q", tag)
		}
		return values
	}
	t.Fatalf("binding tag 里没有 oneof 段: %q", tag)
	return nil
}

// bindingTagOf 用反射读取结构体某个字段的 `binding` tag。
func bindingTagOf(t *testing.T, structName string, sample interface{}, fieldName string) string {
	t.Helper()

	rt := reflect.TypeOf(sample)
	if rt.Kind() == reflect.Ptr {
		rt = rt.Elem()
	}
	// 结构体名与预期不符时直接 fail：重命名后本守卫必须被顺手更新，不允许静默跳过
	if rt.Name() != structName {
		t.Fatalf("反射类型名 = %q, want %q（结构体重命名请同步本测试）", rt.Name(), structName)
	}

	field, ok := rt.FieldByName(fieldName)
	if !ok {
		t.Fatalf("%s 找不到字段 %s", structName, fieldName)
	}
	tag, ok := field.Tag.Lookup("binding")
	if !ok {
		t.Fatalf("%s.%s 没有 binding tag", structName, fieldName)
	}
	return tag
}

// TestAllowedFieldTypesMatchDTOOneof 白名单与两处 DTO oneof 逐条（含顺序）一致。
func TestAllowedFieldTypesMatchDTOOneof(t *testing.T) {
	cases := []struct {
		name       string
		structName string
		sample     interface{}
	}{
		{name: "FieldCreate", structName: "FieldCreate", sample: FieldCreate{}},
		{name: "FieldUpdate", structName: "FieldUpdate", sample: FieldUpdate{}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tag := bindingTagOf(t, c.structName, c.sample, "FieldType")
			oneof := oneofValuesOf(t, tag)

			if !reflect.DeepEqual(oneof, AllowedFieldTypes) {
				t.Errorf("%s 的 oneof 与 AllowedFieldTypes 不一致（逐条含顺序）\n oneof: %v\n allow: %v",
					c.structName, oneof, AllowedFieldTypes)
			}
		})
	}
}

// TestAllowedFieldTypesExcludePassword v1.8.0 收口：password 不得出现在白名单或 oneof 里。
func TestAllowedFieldTypesExcludePassword(t *testing.T) {
	for _, ft := range AllowedFieldTypes {
		if ft == "password" {
			t.Fatal("AllowedFieldTypes 不得包含 password（v1.8.0 已收口）")
		}
		if strings.TrimSpace(ft) == "" {
			t.Error("AllowedFieldTypes 不应有空项")
		}
	}

	cases := []struct {
		name       string
		structName string
		sample     interface{}
	}{
		{name: "FieldCreate", structName: "FieldCreate", sample: FieldCreate{}},
		{name: "FieldUpdate", structName: "FieldUpdate", sample: FieldUpdate{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tag := bindingTagOf(t, c.structName, c.sample, "FieldType")
			for _, v := range oneofValuesOf(t, tag) {
				if v == "password" {
					t.Errorf("%s 的 oneof 仍包含 password", c.structName)
				}
			}
		})
	}

	if IsAllowedFieldType("password") {
		t.Error("IsAllowedFieldType(\"password\") = true, want false")
	}
}

// TestIsAllowedFieldType 判定函数与白名单同步；未登记类型一律拒绝。
func TestIsAllowedFieldType(t *testing.T) {
	for _, ft := range AllowedFieldTypes {
		if !IsAllowedFieldType(ft) {
			t.Errorf("IsAllowedFieldType(%q) = false, want true（白名单成员必须被接受）", ft)
		}
	}

	rejected := []string{"", " ", "text ", "Text", "MEDIA", "password", "unknown", "file", "image"}
	for _, ft := range rejected {
		if IsAllowedFieldType(ft) {
			t.Errorf("IsAllowedFieldType(%q) = true, want false", ft)
		}
	}
}

// TestAllowedFieldTypesNotEmpty 白名单不得被清空（清空 = 整个字段创建接口全 400）。
func TestAllowedFieldTypesNotEmpty(t *testing.T) {
	if len(AllowedFieldTypes) == 0 {
		t.Fatal("AllowedFieldTypes 为空")
	}
	seen := make(map[string]bool, len(AllowedFieldTypes))
	for _, ft := range AllowedFieldTypes {
		if seen[ft] {
			t.Errorf("AllowedFieldTypes 存在重复项 %q", ft)
		}
		seen[ft] = true
	}
}
