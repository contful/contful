// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package yamlfs

import (
	"strings"
	"testing"

	"github.com/contful/contful/pkg/api"
)

// sampleSchema 一个带 config/validation 的模型（模拟 admin Get 的响应）。
func sampleSchema() *api.Schema {
	interval := 30
	return &api.Schema{
		ID:                    "schema-1",
		SiteID:                "site-1",
		Name:                  "文章",
		Slug:                  "article",
		Description:           "博客文章",
		Kind:                  "collection",
		VersioningEnabled:     true,
		DraftAutosaveInterval: &interval,
		IsActive:              true,
		SortOrder:             1,
		CreatedBy:             "user-1",
		CreatedTime:           "2026-01-01T00:00:00Z",
		UpdatedTime:           "2026-02-01T00:00:00Z",
		Fields: []api.Field{
			{
				ID:                 "field-2",
				SchemaID:           "schema-1",
				Name:               "cover",
				Label:              "封面",
				FieldType:          "media",
				SortOrder:          2,
				Config:             map[string]any{"media": map[string]any{"asset_types": []any{"image"}, "multiple": true}},
				CreatedTime:        "2026-01-01T00:00:00Z",
				ConditionalDisplay: nil,
			},
			{
				ID:           "field-1",
				SchemaID:     "schema-1",
				Name:         "title",
				Label:        "标题",
				FieldType:    "text",
				SortOrder:    1,
				Validation:   map[string]any{"required": true, "max_length": float64(200)},
				DefaultValue: "无标题",
			},
		},
	}
}

// TestEncodeDecodeSchemaRoundTrip 导出 → 导入 → 再导出，字节必须完全一致。
func TestEncodeDecodeSchemaRoundTrip(t *testing.T) {
	schema := sampleSchema()

	doc, err := EncodeSchema(schema)
	if err != nil {
		t.Fatalf("EncodeSchema: %v", err)
	}
	first, err := doc.Bytes()
	if err != nil {
		t.Fatalf("Bytes: %v", err)
	}

	decoded, err := DecodeSchema(first)
	if err != nil {
		t.Fatalf("DecodeSchema: %v", err)
	}
	second, err := decoded.Bytes()
	if err != nil {
		t.Fatalf("Bytes(decoded): %v", err)
	}
	if string(first) != string(second) {
		t.Fatalf("二次导出产生了 diff：\n--- 第一次 ---\n%s\n--- 第二次 ---\n%s", first, second)
	}

	// 字段按 sort_order 排序
	if len(decoded.Fields) != 2 || decoded.Fields[0].Name != "title" || decoded.Fields[1].Name != "cover" {
		t.Fatalf("字段排序不符：%+v", decoded.Fields)
	}
	// 服务端字段（id/created_time）不进文件
	if decoded.ID != "schema-1" {
		t.Fatalf("id 应保留在文件里：%q", decoded.ID)
	}
	if decoded.Fields[0].DefaultValue != "无标题" {
		t.Fatalf("default_value 丢失：%#v", decoded.Fields[0].DefaultValue)
	}
	if decoded.Fields[1].Config["media"] == nil {
		t.Fatalf("config 未透传：%#v", decoded.Fields[1].Config)
	}
}

// TestDecodeSchemaValidation 必填项校验。
func TestDecodeSchemaValidation(t *testing.T) {
	tests := []struct {
		name string
		yaml string
	}{
		{"缺 slug", "name: x\nkind: collection\n"},
		{"缺 name", "slug: x\nkind: collection\n"},
		{"缺 kind", "name: x\nslug: y\n"},
		{"kind 非法", "name: x\nslug: y\nkind: page\n"},
		{"字段重复", "name: x\nslug: y\nkind: collection\nfields:\n  - name: a\n    field_type: text\n  - name: a\n    field_type: text\n"},
		{"字段缺 field_type", "name: x\nslug: y\nkind: collection\nfields:\n  - name: a\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := DecodeSchema([]byte(tc.yaml)); err == nil {
				t.Fatal("应校验失败")
			}
		})
	}
}

// TestSchemaMetaDiff 只返回差异项（幂等的基础）。
func TestSchemaMetaDiff(t *testing.T) {
	remote := sampleSchema()
	doc, err := EncodeSchema(remote)
	if err != nil {
		t.Fatalf("EncodeSchema: %v", err)
	}
	diff, err := SchemaMetaDiff(remote, doc)
	if err != nil {
		t.Fatalf("SchemaMetaDiff: %v", err)
	}
	if diff.Changed() || len(diff.Patch) != 0 || len(diff.Kept) != 0 {
		t.Fatalf("无差异时不应返回 patch/kept：%+v", diff)
	}

	doc.Name = "新名字"
	doc.SortOrder = 9
	doc.Description = ""
	diff, err = SchemaMetaDiff(remote, doc)
	if err != nil {
		t.Fatalf("SchemaMetaDiff: %v", err)
	}
	if !diff.Changed() {
		t.Fatal("应检测到差异")
	}
	if len(diff.Patch) != 3 {
		t.Fatalf("期望 3 项差异，实际 %v", diff.Patch)
	}
	if diff.Patch["name"] != "新名字" || diff.Patch["sort_order"] != 9 {
		t.Fatalf("差异项不符：%v", diff.Patch)
	}
	if desc, ok := diff.Patch["description"]; !ok || desc != "" {
		t.Fatalf("description 应被标记为改为空：%v", diff.Patch)
	}
	if got := strings.Join(diff.Keys(), ","); got != "description,name,sort_order" {
		t.Fatalf("Keys 应有序：%q", got)
	}
}

// TestSchemaMetaDiffUnclearableInterval 服务端表达不了清空的项（*int → null 清不掉）：
// 不进 patch、只进 kept，否则每次 import 都算出同一个差异 → 永不收敛。
func TestSchemaMetaDiffUnclearableInterval(t *testing.T) {
	interval := 30
	remote := sampleSchema()
	remote.DraftAutosaveInterval = &interval

	doc, err := EncodeSchema(remote)
	if err != nil {
		t.Fatalf("EncodeSchema: %v", err)
	}
	doc.DraftAutosaveInterval = nil // 用户把这一项从文件里删掉

	diff, err := SchemaMetaDiff(remote, doc)
	if err != nil {
		t.Fatalf("SchemaMetaDiff: %v", err)
	}
	if diff.Changed() {
		t.Fatalf("不可清空项不应进 patch：%v", diff.Patch)
	}
	if len(diff.Kept) != 1 || diff.Kept[0] != "draft_autosave_interval" {
		t.Fatalf("应记为 kept：%v", diff.Kept)
	}

	// 改成别的值是能生效的（就地改值）
	other := 60
	doc.DraftAutosaveInterval = &other
	diff, err = SchemaMetaDiff(remote, doc)
	if err != nil {
		t.Fatalf("SchemaMetaDiff: %v", err)
	}
	if diff.Patch["draft_autosave_interval"] != 60 || len(diff.Kept) != 0 {
		t.Fatalf("改值应进 patch：%+v", diff)
	}
}

// TestFieldDiff 字段级差异（只发改动的键）。
func TestFieldDiff(t *testing.T) {
	remote := &api.Field{
		ID:         "field-1",
		Name:       "title",
		Label:      "标题",
		FieldType:  "text",
		SortOrder:  1,
		Validation: map[string]any{"required": true},
	}
	file := &FieldFile{
		Name:       "title",
		Label:      "标题",
		FieldType:  "text",
		SortOrder:  1,
		Validation: map[string]any{"required": true},
	}
	if diff, err := FieldDiff(remote, file); err != nil || diff.Changed() || len(diff.Patch) != 0 {
		t.Fatalf("无差异时应空：%+v err=%v", diff, err)
	}

	file.Label = "新标签"
	file.Validation = map[string]any{"required": false}
	diff, err := FieldDiff(remote, file)
	if err != nil || !diff.Changed() {
		t.Fatalf("应检测到差异：%+v %v", diff, err)
	}
	if _, ok := diff.Patch["label"]; !ok {
		t.Fatalf("label 差异缺失：%v", diff.Patch)
	}
	if _, ok := diff.Patch["name"]; ok {
		t.Fatalf("未改动的 name 不应出现在 patch：%v", diff.Patch)
	}
	validation, ok := diff.Patch["validation"].(map[string]any)
	if !ok || validation["required"] != false {
		t.Fatalf("validation 差异不符：%v", diff.Patch["validation"])
	}
}

// TestFieldDiffClearUsesEmptyObject 清空 config/validation/display 要发 `{}` 而不是 null
// （*JSONB 的 null 在服务端等于"不改"，发 null 会永不收敛）。
func TestFieldDiffClearUsesEmptyObject(t *testing.T) {
	remote := &api.Field{
		ID:        "field-3",
		Name:      "cover",
		Label:     "封面",
		FieldType: "media",
		Config:    map[string]any{"media": map[string]any{"multiple": true}},
		Display:   map[string]any{"width": float64(2)},
	}
	file := &FieldFile{Name: "cover", Label: "封面", FieldType: "media"} // 文件里没有 config/display

	diff, err := FieldDiff(remote, file)
	if err != nil {
		t.Fatalf("FieldDiff: %v", err)
	}
	for _, key := range []string{"config", "display"} {
		raw, ok := diff.Patch[key]
		if !ok {
			t.Fatalf("%s 应进 patch：%v", key, diff.Patch)
		}
		if raw == nil {
			t.Fatalf("%s 不能发 null（服务端清不掉，会永不收敛）", key)
		}
		asMap, ok := raw.(map[string]any)
		if !ok || len(asMap) != 0 {
			t.Fatalf("%s 应发空对象 {}：%#v", key, raw)
		}
	}
}

// TestFieldDiffUnclearableDefaultValue default_value / conditional_display 的 null 清不掉 → kept。
func TestFieldDiffUnclearableDefaultValue(t *testing.T) {
	remote := &api.Field{
		ID:                 "field-1",
		Name:               "title",
		Label:              "标题",
		FieldType:          "text",
		DefaultValue:       "无标题",
		ConditionalDisplay: map[string]any{"field": "x"},
	}
	file := &FieldFile{Name: "title", Label: "标题", FieldType: "text"}

	diff, err := FieldDiff(remote, file)
	if err != nil {
		t.Fatalf("FieldDiff: %v", err)
	}
	if diff.Changed() {
		t.Fatalf("不可清空项不应进 patch：%v", diff.Patch)
	}
	if len(diff.Kept) != 2 {
		t.Fatalf("应记 2 项 kept：%v", diff.Kept)
	}
}

// TestSchemaCreatePayload 新建请求体：不带 is_active（ContentSchemaCreate 没这个字段）。
func TestSchemaCreatePayload(t *testing.T) {
	interval := 60
	doc := &SchemaFile{
		Name:                  "文章",
		Slug:                  "article",
		Kind:                  "collection",
		VersioningEnabled:     true,
		DraftAutosaveInterval: &interval,
		IsActive:              true,
		SortOrder:             2,
	}
	payload := SchemaCreatePayload(doc)
	if _, ok := payload["is_active"]; ok {
		t.Fatalf("ContentSchemaCreate 不接受 is_active：%v", payload)
	}
	if payload["slug"] != "article" || payload["kind"] != "collection" {
		t.Fatalf("payload 不符：%v", payload)
	}
	if payload["draft_autosave_interval"] != 60 {
		t.Fatalf("draft_autosave_interval 应为 60：%v", payload)
	}
}

// TestSplitFieldFile 单字段文件的往返（--split 形态）。
func TestSplitFieldFile(t *testing.T) {
	field := FieldFile{
		Name:      "cover",
		Label:     "封面",
		FieldType: "media",
		SortOrder: 3,
		Config:    map[string]any{"media": map[string]any{"multiple": true}},
	}
	payload, err := field.Bytes()
	if err != nil {
		t.Fatalf("Bytes: %v", err)
	}
	decoded, err := DecodeField(payload)
	if err != nil {
		t.Fatalf("DecodeField: %v", err)
	}
	if decoded.Name != field.Name || decoded.FieldType != field.FieldType || decoded.SortOrder != 3 {
		t.Fatalf("往返不一致：%+v", decoded)
	}
	if decoded.Config["media"] == nil {
		t.Fatalf("config 丢失：%+v", decoded.Config)
	}
}
