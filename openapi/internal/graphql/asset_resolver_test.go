// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package graphql

import (
	"testing"

	"github.com/contful/contful/openapi/internal/repository"
	"github.com/google/uuid"
	"github.com/graphql-go/graphql"
)

// 本文件是 v1.8.0 media 字段的 GraphQL 两层断言（纯函数，不连 DB）：
//
//	TestAssetTypeFieldsAreNullable       → 类型层（D4：全字段可空，R-3 的核心修复）
//	TestEntryToMapMedia*                 → 取值层（resolver 交出的 map 键名与降级形态）
//
// 为什么类型层必须测：AssetType 的 url / filename 曾是 NonNull，只要有 media 数据，
// `Cannot return null for non-nullable field Asset.url` 就会打挂整条查询（评审 F11）；
// 这类缺陷在 Go 侧不会编译报错，只能在类型定义上断言。
//
// 为什么取值层必须测：graphql-go 按名字从 map 取值 —— 键名写错不会报错，只会静默 null。

// mediaFieldValue 构造一个 media 字段值（主路径落库形态 {"asset_ids":[…]}）
func mediaFieldValue(fieldName string, assetIDs ...string) repository.EntryValue {
	arr := make([]interface{}, 0, len(assetIDs))
	for _, id := range assetIDs {
		arr = append(arr, id)
	}
	return repository.EntryValue{
		Field: repository.Field{Name: fieldName, FieldType: "media"},
		Value: repository.JSONBValue{"asset_ids": arr},
	}
}

// assetOf 构造一条媒体资源（带尺寸/时长/缩略图，模拟 upload 时落库的完整记录）
func assetOf(id uuid.UUID) repository.Asset {
	w, h := 1200, 630
	dur := 12.5
	thumb := "https://cdn.example.com/cover-thumb.png"
	return repository.Asset{
		ID:           id,
		SiteID:       uuid.New(),
		Type:         "image",
		Name:         "封面",
		OriginalName: "cover.png",
		MimeType:     "image/png",
		Size:         102400,
		Width:        &w,
		Height:       &h,
		Duration:     &dur,
		URL:          "https://cdn.example.com/cover.png",
		ThumbnailURL: &thumb,
		Alt:          "替代文本",
		Title:        "标题",
	}
}

// TestAssetTypeFieldsAreNullable D4：Asset 的**每个**字段都必须可空。
//
// 一旦哪个字段回到 NewNonNull，"数据缺失"就升级成"整条查询报错"（R-3 / 共享知识第 22 条）。
func TestAssetTypeFieldsAreNullable(t *testing.T) {
	fields := AssetType.Fields()
	want := []string{
		"id", "url", "filename", "name", "mimeType", "size",
		"width", "height", "duration", "thumbnail", "alt", "title",
	}

	if len(fields) != len(want) {
		t.Errorf("AssetType 有 %d 个字段, want %d（%v）", len(fields), len(want), want)
	}
	for _, name := range want {
		f, ok := fields[name]
		if !ok {
			t.Errorf("AssetType 缺少字段 %q", name)
			continue
		}
		if _, isNonNull := f.Type.(*graphql.NonNull); isNonNull {
			t.Errorf("Asset.%s 不应是 NonNull（D4：media/populate 类字段一律可空）", name)
		}
	}
}

// TestAssetTypeAcceptsNullQuery 一张含 media 字段的 schema 能在「值为 null」时正常执行。
//
// 这是 R-3 的**执行级**断言：类型放宽后，resolver 返回 nil 时不再触发
// "Cannot return null for non-nullable field Asset.url"。
func TestAssetTypeAcceptsNullQuery(t *testing.T) {
	queryType := graphql.NewObject(graphql.ObjectConfig{
		Name: "Query",
		Fields: graphql.Fields{
			"cover": &graphql.Field{
				Type: AssetType,
				Resolve: func(p graphql.ResolveParams) (interface{}, error) {
					return nil, nil // 模拟 asset 已删 → resolver 返回 nil
				},
			},
		},
	})

	schema, err := graphql.NewSchema(graphql.SchemaConfig{Query: queryType})
	if err != nil {
		t.Fatalf("含 AssetType 的 schema 构建失败: %v", err)
	}

	res := graphql.Do(graphql.Params{
		Schema:        schema,
		RequestString: `{ cover { id url filename name mimeType size width height duration thumbnail alt title } }`,
	})
	if len(res.Errors) > 0 {
		t.Fatalf("resolver 返回 nil 时不应有任何 GraphQL 错误: %v", res.Errors)
	}
	data, ok := res.Data.(map[string]interface{})
	if !ok {
		t.Fatalf("响应 data 类型 = %T", res.Data)
	}
	if v, exists := data["cover"]; !exists || v != nil {
		t.Errorf("cover 应为 null，实际 %#v", data)
	}
}

// TestEntryToMapMediaKeysMatchGraphQLType resolver 输出的 map 键必须与 AssetType 字段逐个对应。
func TestEntryToMapMediaKeysMatchGraphQLType(t *testing.T) {
	assetID := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	entry := repository.Entry{
		ID:     uuid.New(),
		Values: []repository.EntryValue{mediaFieldValue("cover", assetID.String())},
	}
	fields := []repository.Field{{Name: "cover", FieldType: "media"}}
	assets := map[uuid.UUID]repository.Asset{assetID: assetOf(assetID)}

	result := (&Resolver{}).entryToMap(&entry, fields, nil, assets)

	raw, ok := result["cover"]
	if !ok {
		t.Fatal("resolver 输出缺少 cover 键")
	}
	obj, ok := raw.(map[string]interface{})
	if !ok {
		t.Fatalf("cover 类型 = %T, want map[string]interface{}（单对象，不是数组）", raw)
	}

	wantKeys := make([]string, 0, len(AssetType.Fields()))
	for name := range AssetType.Fields() {
		wantKeys = append(wantKeys, name)
	}
	if len(obj) != len(wantKeys) {
		t.Errorf("resolver 输出键数 = %d, want %d（got=%v, type=%v）", len(obj), len(wantKeys), obj, wantKeys)
	}
	for _, name := range wantKeys {
		if _, exists := obj[name]; !exists {
			t.Errorf("resolver 输出缺少 Asset 声明的字段 %q（客户端会拿到 null）：%v", name, obj)
		}
	}

	// 契约：asset 存在时必须给出**完整对象**（url / filename 必有值）
	if obj["id"] != assetID.String() {
		t.Errorf("id = %v, want %s", obj["id"], assetID.String())
	}
	if obj["url"] != "https://cdn.example.com/cover.png" {
		t.Errorf("url = %v, want 落库 URL", obj["url"])
	}
	if obj["filename"] != "cover.png" {
		t.Errorf("filename = %v, want original_name %q", obj["filename"], "cover.png")
	}
	if obj["name"] != "封面" || obj["mimeType"] != "image/png" || obj["alt"] != "替代文本" || obj["title"] != "标题" {
		t.Errorf("name/mimeType/alt/title 不符: %v", obj)
	}
	if obj["size"] != 102400 {
		t.Errorf("size = %v（%T）, want 102400", obj["size"], obj["size"])
	}
	if obj["width"] != 1200 || obj["height"] != 630 {
		t.Errorf("width/height 不符: width=%v height=%v", obj["width"], obj["height"])
	}
	if obj["duration"] != 12.5 {
		t.Errorf("duration = %v, want 12.5", obj["duration"])
	}
	if obj["thumbnail"] != "https://cdn.example.com/cover-thumb.png" {
		t.Errorf("thumbnail = %v, want thumbnail_url", obj["thumbnail"])
	}
}

// TestEntryToMapMediaMissingAssetIsNull D4：解析不到完整 asset → 整个字段 null（绝不半残对象）。
func TestEntryToMapMediaMissingAssetIsNull(t *testing.T) {
	assetID := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	missingID := uuid.MustParse("99999999-9999-9999-9999-999999999999")
	fields := []repository.Field{{Name: "cover", FieldType: "media"}}

	t.Run("asset 已被删 / 跨站 / 软删", func(t *testing.T) {
		entry := repository.Entry{
			ID:     uuid.New(),
			Values: []repository.EntryValue{mediaFieldValue("cover", missingID.String())},
		}
		assets := map[uuid.UUID]repository.Asset{assetID: assetOf(assetID)}

		result := (&Resolver{}).entryToMap(&entry, fields, nil, assets)
		got, exists := result["cover"]
		if !exists {
			t.Fatal("resolver 输出应包含 cover 键（值为 nil）")
		}
		if got != nil {
			t.Errorf("解析不到 asset 时 cover 应为 nil，实际 %#v", got)
		}
	})

	t.Run("值里没有 asset_ids（脏数据 / 清空）", func(t *testing.T) {
		entry := repository.Entry{
			ID: uuid.New(),
			Values: []repository.EntryValue{{
				Field: repository.Field{Name: "cover", FieldType: "media"},
				Value: repository.JSONBValue{"value": "not-json"},
			}},
		}
		result := (&Resolver{}).entryToMap(&entry, fields, nil, nil)
		if got := result["cover"]; got != nil {
			t.Errorf("脏数据应降级为 nil，实际 %#v", got)
		}
	})

	t.Run("assets map 为 nil（无资源解析结果）", func(t *testing.T) {
		entry := repository.Entry{
			ID:     uuid.New(),
			Values: []repository.EntryValue{mediaFieldValue("cover", assetID.String())},
		}
		result := (&Resolver{}).entryToMap(&entry, fields, nil, nil)
		if got := result["cover"]; got != nil {
			t.Errorf("assets 为空时 cover 应为 nil，实际 %#v", got)
		}
	})

	t.Run("条目没有该 media 字段值", func(t *testing.T) {
		entry := repository.Entry{ID: uuid.New()}
		result := (&Resolver{}).entryToMap(&entry, fields, nil, nil)
		got, exists := result["cover"]
		if !exists || got != nil {
			t.Errorf("无字段值时应为 nil，实际 exists=%v got=%#v", exists, got)
		}
	})
}

// TestEntryToMapMediaIgnoresLegacyKeys 旧的 media_id / url 两个键**不再被读取**（评审 F5/F6）。
//
// 这两个键从未被写入过（写入侧无 media 分支），此前 resolver 读它们 → 恒 nil。
// v1.8.0 起 media 只认 {"asset_ids":[…]}；带旧键的残留数据降级为 nil，而不是吐出半残对象。
func TestEntryToMapMediaIgnoresLegacyKeys(t *testing.T) {
	assetID := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	entry := repository.Entry{
		ID: uuid.New(),
		Values: []repository.EntryValue{{
			Field: repository.Field{Name: "cover", FieldType: "media"},
			Value: repository.JSONBValue{
				"media_id": assetID.String(),
				"url":      "https://cdn.example.com/cover.png",
			},
		}},
	}
	fields := []repository.Field{{Name: "cover", FieldType: "media"}}
	assets := map[uuid.UUID]repository.Asset{assetID: assetOf(assetID)}

	result := (&Resolver{}).entryToMap(&entry, fields, nil, assets)
	if got := result["cover"]; got != nil {
		t.Errorf("旧键 media_id/url 不应再被读取（应降级为 nil），实际 %#v", got)
	}
}

// TestEntryToMapMediaNullableDimensions 空尺寸/空时长 → nil（不是 0），避免客户端误读为真实值。
func TestEntryToMapMediaNullableDimensions(t *testing.T) {
	assetID := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	entry := repository.Entry{
		ID:     uuid.New(),
		Values: []repository.EntryValue{mediaFieldValue("cover", assetID.String())},
	}
	fields := []repository.Field{{Name: "cover", FieldType: "media"}}
	// 一个没有任何尺寸信息的资源（例如 PDF / 未知格式）
	assets := map[uuid.UUID]repository.Asset{
		assetID: {
			ID:           assetID,
			Type:         "document",
			Name:         "手册",
			OriginalName: "manual.pdf",
			MimeType:     "application/pdf",
			Size:         512,
			URL:          "https://cdn.example.com/manual.pdf",
		},
	}

	result := (&Resolver{}).entryToMap(&entry, fields, nil, assets)
	obj, ok := result["cover"].(map[string]interface{})
	if !ok {
		t.Fatalf("cover 类型 = %T, want map[string]interface{}", result["cover"])
	}
	for _, key := range []string{"width", "height", "duration", "thumbnail"} {
		v, exists := obj[key]
		if !exists {
			t.Errorf("应保留 %s 键（值为 nil），%v", key, obj)
			continue
		}
		if v != nil {
			t.Errorf("%s = %#v, want nil（库中为 NULL，不得用 0 顶替）", key, v)
		}
	}
	// 存在性字段仍是完整对象
	if obj["url"] != "https://cdn.example.com/manual.pdf" || obj["filename"] != "manual.pdf" {
		t.Errorf("url/filename 应有值: %v", obj)
	}
}

// TestMapFieldTypeMediaIsAsset media 字段的 GraphQL 类型仍是单对象 Asset（多选 [Asset] 是 P1）。
func TestMapFieldTypeMediaIsAsset(t *testing.T) {
	got := mapFieldType("media")
	if got != graphql.Output(AssetType) {
		t.Fatalf("mapFieldType(\"media\") = %v, want AssetType", got)
	}
	if name := got.String(); name != "Asset" {
		t.Errorf("mapFieldType(\"media\") = %q, want %q（P0 单选恒为单对象）", name, "Asset")
	}
}
