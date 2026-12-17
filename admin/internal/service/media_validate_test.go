// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package service

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/contful/contful/admin/internal/model"
	"github.com/google/uuid"
)

// 本文件是 v1.8.0 T02（admin 写侧 media）的**纯函数**表驱动测试（不依赖 DB，共享知识第 25 条）。
//
// 覆盖：
//   - parseMediaRawValue：规则 1–5（形态 / uuid / 数量上限）
//   - checkMediaAssets：规则 6/7（存在性 + 站点隔离 + asset_types 白名单）
//   - mediaValueOf：规则 8（去重保序归一化）
//   - newValuesMediaDeltas / mediaDeltaDiff / negatedDeltas：used_count 差值口径
//   - parseAndValidateValues：media 清空路径 + relation 错误类型 + text_value 落值顺序
//
// 依赖真实 PostgreSQL 的部分（GetByIDsAndSite 的跨站/软删隔离、AdjustUsedCounts 的
// GREATEST 兜底、MediaAssetRefsByEntryIDs 的实际 SQL 结果）由
// repository/media_used_count_sql_test.go 的 SQL 字面量断言 + 联调验收覆盖。

// mediaID 生成一个确定性 UUID（第 n 个），便于把断言写成「ids[0] = mediaID(1)」
func mediaID(n int) uuid.UUID {
	return uuid.MustParse("11111111-1111-1111-1111-00000000000" + string(rune('0'+n)))
}

// TestParseMediaRawValueClearsOnEmpty 规则 1/3：nil / 缺省 / null / 空数组 → 清空（不报错）。
func TestParseMediaRawValueClearsOnEmpty(t *testing.T) {
	cases := []struct {
		name string
		in   interface{}
	}{
		{name: "nil", in: nil},
		{name: "object without asset_ids", in: map[string]interface{}{"other": "x"}},
		{name: "asset_ids null", in: map[string]interface{}{"asset_ids": nil}},
		{name: "asset_ids empty array", in: map[string]interface{}{"asset_ids": []interface{}{}}},
		{name: "asset_ids empty go slice", in: map[string]interface{}{"asset_ids": []string{}}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ids, err := parseMediaRawValue("cover", MediaConfig{}, c.in)
			if err != nil {
				t.Fatalf("parseMediaRawValue() err = %v, want nil", err)
			}
			if len(ids) != 0 {
				t.Errorf("parseMediaRawValue() = %v, want empty", ids)
			}
		})
	}
}

// TestParseMediaRawValueAcceptsSingleAsset 主路径：{"asset_ids":["<uuid>"]} → 1 个 id。
func TestParseMediaRawValueAcceptsSingleAsset(t *testing.T) {
	id := mediaID(1)
	got, err := parseMediaRawValue("cover", MediaConfig{}, map[string]interface{}{
		"asset_ids": []interface{}{id.String()},
	})
	if err != nil {
		t.Fatalf("parseMediaRawValue() err = %v, want nil", err)
	}
	want := []uuid.UUID{id}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parseMediaRawValue() = %v, want %v", got, want)
	}
}

// TestParseMediaRawValueDedupesBeforeCountCheck 规则 5 以「去重后」长度判定：
// 同一 id 写两遍不算多选（幂等写入，不因重复给 400）。
func TestParseMediaRawValueDedupesBeforeCountCheck(t *testing.T) {
	id := mediaID(1)
	got, err := parseMediaRawValue("cover", MediaConfig{}, map[string]interface{}{
		"asset_ids": []interface{}{id.String(), id.String()},
	})
	if err != nil {
		t.Fatalf("parseMediaRawValue() err = %v, want nil（重复 id 不算多选）", err)
	}
	if want := []uuid.UUID{id}; !reflect.DeepEqual(got, want) {
		t.Errorf("parseMediaRawValue() = %v, want %v", got, want)
	}
}

// TestParseMediaRawValueNormalizesWhitespaceUuid 元素允许首尾空白（与 mediaAssetIDsOf 一致）。
func TestParseMediaRawValueNormalizesWhitespaceUuid(t *testing.T) {
	id := mediaID(2)
	got, err := parseMediaRawValue("cover", MediaConfig{}, map[string]interface{}{
		"asset_ids": []interface{}{"  " + id.String() + "  "},
	})
	if err != nil {
		t.Fatalf("parseMediaRawValue() err = %v, want nil", err)
	}
	if want := []uuid.UUID{id}; !reflect.DeepEqual(got, want) {
		t.Errorf("parseMediaRawValue() = %v, want %v", got, want)
	}
}

// TestParseMediaRawValueErrorCases 规则 2/3/4/5 的失败文案（全部 → *FieldValueError → 400）。
func TestParseMediaRawValueErrorCases(t *testing.T) {
	idA := mediaID(3).String()
	idB := mediaID(4).String()

	cases := []struct {
		name       string
		cfg        MediaConfig
		in         interface{}
		wantReason string
	}{
		{
			// 规则 2：字符串塞进 media 字段（AC3 用例之一）
			name:       "string value",
			in:         idA,
			wantReason: "media value must be an object with asset_ids",
		},
		{
			name:       "number value",
			in:         float64(1),
			wantReason: "media value must be an object with asset_ids",
		},
		{
			name:       "bare array value",
			in:         []interface{}{idA},
			wantReason: "media value must be an object with asset_ids",
		},
		{
			name:       "bool value",
			in:         true,
			wantReason: "media value must be an object with asset_ids",
		},
		{
			// 规则 3：asset_ids 不是数组
			name:       "asset_ids is a string",
			in:         map[string]interface{}{"asset_ids": idA},
			wantReason: "asset_ids must be an array of strings",
		},
		{
			name:       "asset_ids is an object",
			in:         map[string]interface{}{"asset_ids": map[string]interface{}{"0": idA}},
			wantReason: "asset_ids must be an array of strings",
		},
		{
			// 规则 3：元素非字符串
			name:       "asset_ids element is a number",
			in:         map[string]interface{}{"asset_ids": []interface{}{float64(7)}},
			wantReason: "asset_ids must be an array of strings",
		},
		{
			name:       "asset_ids element is null",
			in:         map[string]interface{}{"asset_ids": []interface{}{nil}},
			wantReason: "asset_ids must be an array of strings",
		},
		{
			// 规则 4：非法 uuid
			name:       "invalid uuid at index 0",
			in:         map[string]interface{}{"asset_ids": []interface{}{"not-a-uuid"}},
			wantReason: "asset_ids[0] is not a valid uuid",
		},
		{
			name:       "invalid uuid at index 1",
			in:         map[string]interface{}{"asset_ids": []interface{}{idA, "nope"}},
			wantReason: "asset_ids[1] is not a valid uuid",
		},
		{
			// 规则 5：P0 单选硬限 1（AC3 用例之一）
			name:       "two assets single select",
			cfg:        MediaConfig{Multiple: false},
			in:         map[string]interface{}{"asset_ids": []interface{}{idA, idB}},
			wantReason: "media single select only accepts 1 asset, got 2",
		},
		{
			// 规则 5 的显式拒绝分支：配置 multiple=true，P0 仍拒绝（不静默截断）
			name:       "multiple true is still rejected in P0",
			cfg:        MediaConfig{Multiple: true},
			in:         map[string]interface{}{"asset_ids": []interface{}{idA, idB}},
			wantReason: "multi-select media is not supported yet (v1.8.0)",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := parseMediaRawValue("cover", c.cfg, c.in)
			if err == nil {
				t.Fatalf("parseMediaRawValue() err = nil, want error（ids=%v）", got)
			}
			if got != nil {
				t.Errorf("parseMediaRawValue() ids = %v, want nil（失败必须不返回值）", got)
			}

			var fve *FieldValueError
			if !errors.As(err, &fve) {
				t.Fatalf("err 类型 = %T, want *FieldValueError（handler 的 400 分支依赖它）", err)
			}
			if fve.Field != "cover" {
				t.Errorf("fve.Field = %q, want %q", fve.Field, "cover")
			}
			if fve.Reason != c.wantReason {
				t.Errorf("fve.Reason = %q, want %q", fve.Reason, c.wantReason)
			}
			if !errors.Is(err, ErrInvalidFieldValue) {
				t.Error("errors.Is(err, ErrInvalidFieldValue) = false, want true（F8）")
			}
			// US4：文案必须带字段名
			if wantMsg := "field cover: " + c.wantReason; err.Error() != wantMsg {
				t.Errorf("err.Error() = %q, want %q", err.Error(), wantMsg)
			}
		})
	}
}

// TestCheckMediaAssetsRules6And7 规则 6（存在性 + 站点隔离）/ 规则 7（asset_types 白名单）。
//
// assets 入参即 GetByIDsAndSite 的结果：跨站 / 软删的 id 不会出现在里面，因此「查不到」
// 与「不属于本站」在这里是同一分支、同一文案（不泄露存在性）。
func TestCheckMediaAssetsRules6And7(t *testing.T) {
	idA := mediaID(5)
	idB := mediaID(6)

	image := model.Asset{ID: idA, Type: model.AssetTypeImage}
	video := model.Asset{ID: idB, Type: model.AssetTypeVideo}

	cases := []struct {
		name       string
		cfg        MediaConfig
		ids        []uuid.UUID
		assets     []model.Asset
		wantReason string
	}{
		{
			name:   "empty ids always ok",
			ids:    nil,
			assets: nil,
		},
		{
			name:   "found, no whitelist",
			ids:    []uuid.UUID{idA},
			assets: []model.Asset{image},
		},
		{
			name:       "not found (cross-site / soft-deleted / missing)",
			ids:        []uuid.UUID{idA},
			assets:     nil,
			wantReason: "asset " + idA.String() + " not found in this site",
		},
		{
			name:       "second id not found",
			ids:        []uuid.UUID{idA, idB},
			assets:     []model.Asset{image},
			wantReason: "asset " + idB.String() + " not found in this site",
		},
		{
			name:   "whitelist hit",
			cfg:    MediaConfig{AssetTypes: []string{"image", "video"}},
			ids:    []uuid.UUID{idB},
			assets: []model.Asset{video},
		},
		{
			name:       "whitelist miss",
			cfg:        MediaConfig{AssetTypes: []string{"image"}},
			ids:        []uuid.UUID{idA, idB},
			assets:     []model.Asset{image, video},
			wantReason: "asset " + idB.String() + " type 'video' is not allowed, allowed: [image]",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := checkMediaAssets("cover", c.cfg, c.ids, c.assets)

			if c.wantReason == "" {
				if err != nil {
					t.Fatalf("checkMediaAssets() err = %v, want nil", err)
				}
				return
			}

			var fve *FieldValueError
			if !errors.As(err, &fve) {
				t.Fatalf("err = %v (%T), want *FieldValueError", err, err)
			}
			if fve.Reason != c.wantReason {
				t.Errorf("fve.Reason = %q, want %q", fve.Reason, c.wantReason)
			}
		})
	}
}

// TestMediaValueOfNormalizes 规则 8：去重保序 + 落库形态恒为 {"asset_ids":[…]}；空 → nil。
func TestMediaValueOfNormalizes(t *testing.T) {
	idA := mediaID(7)
	idB := mediaID(8)

	cases := []struct {
		name string
		ids  []uuid.UUID
		want map[string]interface{}
	}{
		{name: "nil", ids: nil, want: nil},
		{name: "empty", ids: []uuid.UUID{}, want: nil},
		{
			name: "single",
			ids:  []uuid.UUID{idA},
			want: map[string]interface{}{"asset_ids": []interface{}{idA.String()}},
		},
		{
			// 去重保序：B 保留第二次出现的位置之前的那一次，A 在其后
			name: "dedupe keeps first position",
			ids:  []uuid.UUID{idB, idA, idB},
			want: map[string]interface{}{"asset_ids": []interface{}{idB.String(), idA.String()}},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := mediaValueOf(c.ids)
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("mediaValueOf() = %#v, want %#v", got, c.want)
			}
		})
	}
}

// TestNewValuesMediaDeltas 新值路径的记账：只统计 field_type == "media" 的字段值，
// 同字段内重复 id 计 1，同一 asset 出现在两个 media 字段里计 2（(entry, field) 对数）。
func TestNewValuesMediaDeltas(t *testing.T) {
	idA := mediaID(1)
	idB := mediaID(2)

	coverField := model.Field{ID: mediaID(9), Name: "cover", FieldType: "media"}
	galleryField := model.Field{ID: uuid.MustParse("22222222-2222-2222-2222-222222222222"), Name: "gallery", FieldType: "media"}
	textField := model.Field{ID: uuid.MustParse("33333333-3333-3333-3333-333333333333"), Name: "title", FieldType: "text"}
	fields := []model.Field{coverField, galleryField, textField}

	cases := []struct {
		name   string
		values []model.EntryValue
		want   map[uuid.UUID]int
	}{
		{name: "no values", values: nil, want: nil},
		{
			name: "text field is not accounted",
			values: []model.EntryValue{
				{FieldID: textField.ID, Value: model.JSONB{"asset_ids": []interface{}{idA.String()}}},
			},
			want: nil,
		},
		{
			name: "unknown field id is skipped",
			values: []model.EntryValue{
				{FieldID: uuid.MustParse("44444444-4444-4444-4444-444444444444"), Value: model.JSONB{"asset_ids": []interface{}{idA.String()}}},
			},
			want: nil,
		},
		{
			name: "single media value",
			values: []model.EntryValue{
				{FieldID: coverField.ID, Value: model.JSONB{"asset_ids": []interface{}{idA.String()}}},
			},
			want: map[uuid.UUID]int{idA: 1},
		},
		{
			// 同字段内重复 id 计 1
			name: "duplicate id in same field counts once",
			values: []model.EntryValue{
				{FieldID: coverField.ID, Value: model.JSONB{"asset_ids": []interface{}{idA.String(), idA.String()}}},
			},
			want: map[uuid.UUID]int{idA: 1},
		},
		{
			// 两个 media 字段指向同一 asset → 计 2（(entry, field) 对数）
			name: "same asset in two fields counts twice",
			values: []model.EntryValue{
				{FieldID: coverField.ID, Value: model.JSONB{"asset_ids": []interface{}{idA.String()}}},
				{FieldID: galleryField.ID, Value: model.JSONB{"asset_ids": []interface{}{idA.String(), idB.String()}}},
			},
			want: map[uuid.UUID]int{idA: 2, idB: 1},
		},
		{
			name: "cleared media value (nil) is skipped",
			values: []model.EntryValue{
				{FieldID: coverField.ID, Value: nil},
			},
			want: nil,
		},
		{
			name: "dirty value shape is skipped (no asset_ids)",
			values: []model.EntryValue{
				{FieldID: coverField.ID, Value: model.JSONB{"media_id": idA.String()}},
			},
			want: nil,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := newValuesMediaDeltas(fields, c.values)
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("newValuesMediaDeltas() = %#v, want %#v", got, c.want)
			}
		})
	}
}

// TestNewValuesMediaDeltasRequiresFieldType 回归守卫：字段表里 FieldType 为空 / 非 media
// 一律不进记账（共享知识第 17 条：未登记类型绝不进引用路径）。
func TestNewValuesMediaDeltasRequiresFieldType(t *testing.T) {
	idA := mediaID(3)
	empty := model.Field{ID: mediaID(4), Name: "x", FieldType: ""}

	got := newValuesMediaDeltas([]model.Field{empty}, []model.EntryValue{
		{FieldID: empty.ID, Value: model.JSONB{"asset_ids": []interface{}{idA.String()}}},
	})
	if got != nil {
		t.Errorf("newValuesMediaDeltas() = %#v, want nil（FieldType 为空不算 media）", got)
	}
}

// TestMediaDeltaDiff Update 的差分语义：new − old，0 值剔除，全 0 → nil（不产生 UPDATE）。
func TestMediaDeltaDiff(t *testing.T) {
	idA := mediaID(1)
	idB := mediaID(2)
	idC := mediaID(3)

	cases := []struct {
		name   string
		before map[uuid.UUID]int
		after  map[uuid.UUID]int
		want   map[uuid.UUID]int
	}{
		{name: "nil both", before: nil, after: nil, want: nil},
		{
			name:   "unchanged value produces no delta",
			before: map[uuid.UUID]int{idA: 1},
			after:  map[uuid.UUID]int{idA: 1},
			want:   nil,
		},
		{
			name:   "replaced asset",
			before: map[uuid.UUID]int{idA: 1},
			after:  map[uuid.UUID]int{idB: 1},
			want:   map[uuid.UUID]int{idA: -1, idB: 1},
		},
		{
			name:   "cleared media value only decrements",
			before: map[uuid.UUID]int{idA: 1},
			after:  nil,
			want:   map[uuid.UUID]int{idA: -1},
		},
		{
			name:   "filled from empty only increments",
			before: nil,
			after:  map[uuid.UUID]int{idA: 1},
			want:   map[uuid.UUID]int{idA: 1},
		},
		{
			// 部分变化：B 不变（剔除），A 退场，C 进场
			name:   "partial change",
			before: map[uuid.UUID]int{idA: 1, idB: 1},
			after:  map[uuid.UUID]int{idB: 1, idC: 1},
			want:   map[uuid.UUID]int{idA: -1, idC: 1},
		},
		{
			name:   "count drop from 2 to 1",
			before: map[uuid.UUID]int{idA: 2},
			after:  map[uuid.UUID]int{idA: 1},
			want:   map[uuid.UUID]int{idA: -1},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := mediaDeltaDiff(c.before, c.after)
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("mediaDeltaDiff() = %#v, want %#v", got, c.want)
			}
		})
	}
}

// TestNegatedDeltas Delete / BatchDelete 的扣减：全部取负；空 → nil；0 值不落 map。
func TestNegatedDeltas(t *testing.T) {
	idA := mediaID(1)
	idB := mediaID(2)

	cases := []struct {
		name string
		in   map[uuid.UUID]int
		want map[uuid.UUID]int
	}{
		{name: "nil", in: nil, want: nil},
		{name: "empty", in: map[uuid.UUID]int{}, want: nil},
		{name: "zero only", in: map[uuid.UUID]int{idA: 0}, want: nil},
		{
			name: "negates all",
			in:   map[uuid.UUID]int{idA: 2, idB: 1},
			want: map[uuid.UUID]int{idA: -2, idB: -1},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := negatedDeltas(c.in); !reflect.DeepEqual(got, c.want) {
				t.Errorf("negatedDeltas() = %#v, want %#v", got, c.want)
			}
		})
	}
}

// TestFieldValueErrorContract ErrInvalidFieldValue 哨兵 + 文案契约（handler 400 分支的唯一依据）。
func TestFieldValueErrorContract(t *testing.T) {
	err := newFieldValueError("cover", "asset x not found in this site")

	if err.Error() != "field cover: asset x not found in this site" {
		t.Errorf("err.Error() = %q", err.Error())
	}
	if !errors.Is(err, ErrInvalidFieldValue) {
		t.Error("errors.Is(err, ErrInvalidFieldValue) = false, want true")
	}
	// 包装后仍要能被 handler 识别（service 层可能用 %w 再包一层）
	wrapped := errors.New("outer: " + err.Error())
	if errors.Is(wrapped, ErrInvalidFieldValue) {
		t.Error("无关 error 不应被判为 ErrInvalidFieldValue")
	}
	var fve *FieldValueError
	if !errors.As(error(err), &fve) {
		t.Error("errors.As(err, *FieldValueError) = false, want true")
	}
}

// TestParseAndValidateValuesNoDB 不依赖 DB 的落值路径：
//   - 清空 media（nil）不查库、**不产生 entry_values 行**、不写 text_value；
//   - relation 非法值 → *FieldValueError（原先是裸 error → 500，F8）；
//   - text_value 的取值为「校验与归一化之后」的值（relation 语义不变）。
func TestParseAndValidateValuesNoDB(t *testing.T) {
	ctx := context.Background()
	siteID := mediaID(1)

	mediaField := model.Field{ID: mediaID(2), Name: "cover", FieldType: "media"}
	relationField := model.Field{
		ID:        mediaID(3),
		Name:      "author",
		FieldType: "relation",
		Config: model.JSONB{"relation": map[string]interface{}{
			"target_schemas": []interface{}{"post"},
			"multiple":       false,
		}},
	}
	titleField := model.Field{ID: mediaID(4), Name: "title", FieldType: "text"}

	// 没有任何仓储的 EntryService（nil repo）：只要不碰 DB 就可用
	svc := &EntryService{}

	t.Run("clearing media does not touch the database", func(t *testing.T) {
		values, err := svc.parseAndValidateValues(ctx, siteID,
			[]model.Field{mediaField}, uuid.New(), map[string]interface{}{"cover": nil})
		if err != nil {
			t.Fatalf("parseAndValidateValues() err = %v, want nil", err)
		}
		// v1.8.0 清空语义：clear = 值不存在 → **不产生 entry_values 行**（len == 0）。
		// 原断言是 len(values)==1 && values[0].Value == nil —— 纯函数层看不出的坑：
		// contful_entry_values.value 是 JSONB NOT NULL（db/init_pg.sql），
		// 落一行 value=NULL 会触发 SQLSTATE 23502 → 写入 500。
		if len(values) != 0 {
			t.Fatalf("len(values) = %d, want 0（清空不写 entry_values 行，否则违反 value NOT NULL）", len(values))
		}
	})

	t.Run("media with nil asset repo reports a non-400 error", func(t *testing.T) {
		// 装配缺陷（assetRepo 未注入）不是用户输入问题 → 不该被当成 400
		_, err := svc.parseAndValidateValues(ctx, siteID,
			[]model.Field{mediaField}, uuid.New(),
			map[string]interface{}{"cover": map[string]interface{}{
				"asset_ids": []interface{}{mediaID(5).String()},
			}})
		if err == nil {
			t.Fatal("parseAndValidateValues() err = nil, want error（assetRepo 未注入）")
		}
		if errors.Is(err, ErrInvalidFieldValue) {
			t.Errorf("err = %v, 不应判为 ErrInvalidFieldValue（这是 500 而非 400）", err)
		}
	})

	t.Run("relation invalid value becomes FieldValueError", func(t *testing.T) {
		_, err := svc.parseAndValidateValues(ctx, siteID,
			[]model.Field{relationField}, uuid.New(),
			map[string]interface{}{"author": map[string]interface{}{
				"refs": []interface{}{map[string]interface{}{"schema": "page", "id": mediaID(6).String()}},
			}})
		if err == nil {
			t.Fatal("parseAndValidateValues() err = nil, want error")
		}
		var fve *FieldValueError
		if !errors.As(err, &fve) {
			t.Fatalf("err = %v (%T), want *FieldValueError（F8：不能让 400 变 500）", err, err)
		}
		if !errors.Is(err, ErrInvalidFieldValue) {
			t.Error("errors.Is(err, ErrInvalidFieldValue) = false, want true")
		}
		if fve.Field != "author" || !strings.Contains(fve.Reason, "not allowed") {
			t.Errorf("fve = %+v, want field=author 且 reason 含 not allowed", fve)
		}
	})

	t.Run("relation text_value still holds the first ref id", func(t *testing.T) {
		refID := mediaID(7).String()
		values, err := svc.parseAndValidateValues(ctx, siteID,
			[]model.Field{relationField}, uuid.New(),
			map[string]interface{}{"author": map[string]interface{}{
				"refs": []interface{}{map[string]interface{}{"schema": "post", "id": refID}},
			}})
		if err != nil {
			t.Fatalf("parseAndValidateValues() err = %v, want nil", err)
		}
		if values[0].TextValue == nil || *values[0].TextValue != refID {
			t.Errorf("TextValue = %v, want %q（setAuxiliaryValue 移动后 relation 语义不变）",
				values[0].TextValue, refID)
		}
	})

	t.Run("text field auxiliary value unchanged", func(t *testing.T) {
		values, err := svc.parseAndValidateValues(ctx, siteID,
			[]model.Field{titleField}, uuid.New(),
			map[string]interface{}{"title": "hello"})
		if err != nil {
			t.Fatalf("parseAndValidateValues() err = %v, want nil", err)
		}
		if values[0].TextValue == nil || *values[0].TextValue != "hello" {
			t.Errorf("TextValue = %v, want %q", values[0].TextValue, "hello")
		}
	})
}

// TestParseAndValidateValuesClearedProducesNoRows 回归守卫（v1.8.0 联调阻断缺陷）：
// 「清空字段值」必须**不产生 entry_values 行**，而不是落一行 value = NULL。
//
// 缺陷现场：PUT/POST /admin/api/v1/content/entries 传 {"values":{"cover":null}} →
// `ERROR: null value in column "value" of relation "contful_entry_values" violates
// not-null constraint (SQLSTATE 23502)` → HTTP 500。存量通病：text 字段 {"title":null} 同样 500。
//
// 语义依据：release-arch-v1.8.0 §2.1「未填 / 清空 → 值不存在（不写 entry_values 行）」。
// 纯函数层守卫（不依赖 DB）：断言行的**存在与否**，这是 DB NOT NULL 约束在函数层的投影。
func TestParseAndValidateValuesClearedProducesNoRows(t *testing.T) {
	ctx := context.Background()
	siteID := mediaID(1)

	mediaField := model.Field{ID: mediaID(2), Name: "cover", FieldType: "media"}
	titleField := model.Field{ID: mediaID(3), Name: "title", FieldType: "text"}
	relationField := model.Field{
		ID:        mediaID(4),
		Name:      "author",
		FieldType: "relation",
		Config: model.JSONB{"relation": map[string]interface{}{
			"target_schemas": []interface{}{"post"},
			"multiple":       false,
		}},
	}
	fields := []model.Field{mediaField, titleField, relationField}

	// 没有任何仓储的 EntryService（nil repo）：清空路径不应产生任何 SQL
	svc := &EntryService{}

	// ① media 清空的三条形态（null / 空数组 / 空对象，外加 asset_ids:null）→ 0 行
	clearCases := []struct {
		name string
		in   interface{}
	}{
		{name: "media null", in: nil},
		{name: "media asset_ids empty array", in: map[string]interface{}{"asset_ids": []interface{}{}}},
		{name: "media empty object", in: map[string]interface{}{}},
		{name: "media asset_ids null", in: map[string]interface{}{"asset_ids": nil}},
		{name: "media object without asset_ids", in: map[string]interface{}{"other": "x"}},
	}

	for _, c := range clearCases {
		t.Run("cleared/"+c.name, func(t *testing.T) {
			values, err := svc.parseAndValidateValues(ctx, siteID,
				fields, uuid.New(), map[string]interface{}{"cover": c.in})
			if err != nil {
				t.Fatalf("parseAndValidateValues() err = %v, want nil（清空不是错误）", err)
			}
			if len(values) != 0 {
				t.Fatalf("len(values) = %d, want 0（清空 → 不写 entry_values 行，否则 value NOT NULL 违约）",
					len(values))
			}
		})
	}

	// ② text 字段清空 → 0 行（存量通病：{"title":null} 原先同样 500）
	t.Run("cleared/text null", func(t *testing.T) {
		values, err := svc.parseAndValidateValues(ctx, siteID,
			fields, uuid.New(), map[string]interface{}{"title": nil})
		if err != nil {
			t.Fatalf("parseAndValidateValues() err = %v, want nil", err)
		}
		if len(values) != 0 {
			t.Fatalf("len(values) = %d, want 0（text 清空同样不写行）", len(values))
		}
	})

	// ③ relation 清空 → 0 行（清空判定对所有字段类型通用）
	t.Run("cleared/relation null", func(t *testing.T) {
		values, err := svc.parseAndValidateValues(ctx, siteID,
			fields, uuid.New(), map[string]interface{}{"author": nil})
		if err != nil {
			t.Fatalf("parseAndValidateValues() err = %v, want nil", err)
		}
		if len(values) != 0 {
			t.Fatalf("len(values) = %d, want 0", len(values))
		}
	})

	// ④ 混合场景：一个字段合法值 + 一个字段清空 → 只落合法字段那一行
	t.Run("mixed/valid text kept, cleared media dropped", func(t *testing.T) {
		values, err := svc.parseAndValidateValues(ctx, siteID,
			fields, uuid.New(), map[string]interface{}{
				"title": "hello",
				"cover": nil,
			})
		if err != nil {
			t.Fatalf("parseAndValidateValues() err = %v, want nil", err)
		}
		if len(values) != 1 {
			t.Fatalf("len(values) = %d, want 1（只有 title 那一行）", len(values))
		}
		if values[0].FieldID != titleField.ID {
			t.Errorf("values[0].FieldID = %s, want %s（title）", values[0].FieldID, titleField.ID)
		}
		if values[0].Value == nil {
			t.Error("values[0].Value = nil, want 合法值（合法字段不得被清空逻辑波及）")
		}
		if values[0].TextValue == nil || *values[0].TextValue != "hello" {
			t.Errorf("values[0].TextValue = %v, want %q", values[0].TextValue, "hello")
		}
	})

	// ④b 混合场景（清空的是 text，保留的是 text）→ 只落保留那一行（守卫不会过度过滤）
	t.Run("mixed/cleared text dropped, valid text kept", func(t *testing.T) {
		second := model.Field{ID: mediaID(5), Name: "subtitle", FieldType: "text"}
		values, err := svc.parseAndValidateValues(ctx, siteID,
			append([]model.Field{titleField, second}, mediaField), uuid.New(),
			map[string]interface{}{
				"title":    nil,
				"subtitle": "sub",
			})
		if err != nil {
			t.Fatalf("parseAndValidateValues() err = %v, want nil", err)
		}
		if len(values) != 1 {
			t.Fatalf("len(values) = %d, want 1（只有 subtitle 那一行）", len(values))
		}
		if values[0].FieldID != second.ID {
			t.Errorf("values[0].FieldID = %s, want %s（subtitle）", values[0].FieldID, second.ID)
		}
	})

	// ⑤ 全清空 → 空切片（Update 路径 DeleteValues 之后不重建行 = 字段值被清掉）
	t.Run("all cleared yields empty slice", func(t *testing.T) {
		values, err := svc.parseAndValidateValues(ctx, siteID,
			fields, uuid.New(), map[string]interface{}{
				"title":  nil,
				"cover":  map[string]interface{}{"asset_ids": []interface{}{}},
				"author": nil,
			})
		if err != nil {
			t.Fatalf("parseAndValidateValues() err = %v, want nil", err)
		}
		if len(values) != 0 {
			t.Fatalf("len(values) = %d, want 0", len(values))
		}
	})

	// ⑥ 非法的 media 值（字符串）不能被「清空判定」短路掉，仍须 400
	t.Run("invalid media value still reports FieldValueError", func(t *testing.T) {
		_, err := svc.parseAndValidateValues(ctx, siteID,
			fields, uuid.New(), map[string]interface{}{"cover": "not-an-object"})
		if err == nil {
			t.Fatal("parseAndValidateValues() err = nil, want *FieldValueError")
		}
		var fve *FieldValueError
		if !errors.As(err, &fve) {
			t.Fatalf("err = %v (%T), want *FieldValueError（校验必须早于清空判定）", err, err)
		}
		if fve.Field != "cover" {
			t.Errorf("fve.Field = %q, want %q", fve.Field, "cover")
		}
	})
}

// TestParseAndValidateValuesNullLiteralStringIsText 回归守卫（Round 2，同一处 23502 的第二个入口）：
// 用户把字面量 `null` 这四个字母敲进 text 字段（`{"values":{"title":"null"}}`）时，
// 它是一段**文本**，不是「清空」。
//
// 缺陷现场：`json.Unmarshal([]byte("null"), &jsonValue)` 返回 err == nil 但把 map 置为
// typed nil → `entryValue.Value = JSONB(nil)`，且 `cleared` 为 false（value 是字符串非 nil）
// → 照常 append → `JSONB.Value()` 返回 SQL NULL → `value JSONB NOT NULL` 违约（23502 → 500）。
//
// 修法语义：按普通文本存成 `{"value":"null"}`（**不能**用「Value == nil 就跳过」捂住，
// 那会把用户真的输入的 "null" 文案静默丢掉 → 数据丢失）。
func TestParseAndValidateValuesNullLiteralStringIsText(t *testing.T) {
	ctx := context.Background()
	siteID := mediaID(1)

	titleField := model.Field{ID: mediaID(2), Name: "title", FieldType: "text"}
	svc := &EntryService{}

	cases := []struct {
		name      string
		fieldType string
	}{
		{name: "text", fieldType: "text"},
		{name: "rich_text", fieldType: "rich_text"},
		{name: "number", fieldType: "number"},
		{name: "date", fieldType: "date"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			field := titleField
			field.FieldType = c.fieldType

			values, err := svc.parseAndValidateValues(ctx, siteID,
				[]model.Field{field}, uuid.New(), map[string]interface{}{"title": "null"})
			if err != nil {
				t.Fatalf("parseAndValidateValues() err = %v, want nil", err)
			}
			if len(values) != 1 {
				t.Fatalf("len(values) = %d, want 1（\"null\" 是文本，不是清空，不能被丢）", len(values))
			}
			if values[0].Value == nil {
				t.Fatal("values[0].Value = nil, want {\"value\":\"null\"}（JSONB(nil) → SQL NULL → 23502）")
			}
			if want := (model.JSONB{"value": "null"}); !reflect.DeepEqual(values[0].Value, want) {
				t.Errorf("values[0].Value = %#v, want %#v", values[0].Value, want)
			}
			// 落库形态必须是可序列化的非 NULL 对象（DB NOT NULL 约束在函数层的投影）
			driverValue, err := values[0].Value.Value()
			if err != nil {
				t.Fatalf("Value.Value() err = %v, want nil", err)
			}
			if driverValue == nil {
				t.Error("Value.Value() = nil, want JSON 文本（nil 会撞 value JSONB NOT NULL）")
			}
			// text / rich_text 的辅助列仍是 "null" 文案
			if c.fieldType == "text" || c.fieldType == "rich_text" {
				if values[0].TextValue == nil || *values[0].TextValue != "null" {
					t.Errorf("values[0].TextValue = %v, want %q", values[0].TextValue, "null")
				}
			}
		})
	}

	// 对照：真正的 JSON null（Go 的 untyped nil）才是「清空」→ 0 行
	t.Run("untyped nil is still cleared", func(t *testing.T) {
		values, err := svc.parseAndValidateValues(ctx, siteID,
			[]model.Field{titleField}, uuid.New(), map[string]interface{}{"title": nil})
		if err != nil {
			t.Fatalf("parseAndValidateValues() err = %v, want nil", err)
		}
		if len(values) != 0 {
			t.Fatalf("len(values) = %d, want 0（只有 untyped nil 才是清空）", len(values))
		}
	})

	// 防御性兜底：畸形入参（进程内传 typed nil map）不得落出 value = NULL 的行
	t.Run("typed nil map never yields a NULL row", func(t *testing.T) {
		var typedNil map[string]interface{}
		values, err := svc.parseAndValidateValues(ctx, siteID,
			[]model.Field{titleField}, uuid.New(),
			map[string]interface{}{"title": typedNil})
		if err != nil {
			t.Fatalf("parseAndValidateValues() err = %v, want nil", err)
		}
		for i, v := range values {
			if v.Value == nil {
				t.Errorf("values[%d].Value = nil, want 非 NULL（会撞 value JSONB NOT NULL）", i)
			}
		}
	})

	// 其他 JSON 字符串仍按「JSON 解析优先」走（未被本次改动影响）
	t.Run("object json string still parsed into the object", func(t *testing.T) {
		values, err := svc.parseAndValidateValues(ctx, siteID,
			[]model.Field{titleField}, uuid.New(),
			map[string]interface{}{"title": `{"a":1}`})
		if err != nil {
			t.Fatalf("parseAndValidateValues() err = %v, want nil", err)
		}
		if len(values) != 1 {
			t.Fatalf("len(values) = %d, want 1", len(values))
		}
		if want := (model.JSONB{"a": float64(1)}); !reflect.DeepEqual(values[0].Value, want) {
			t.Errorf("values[0].Value = %#v, want %#v（既有 JSON 字符串解析语义不变）",
				values[0].Value, want)
		}
	})
}

// TestNewValuesMediaDeltasMatchesMediaDeltas 与 mediaDeltas 的口径一致性：
// 同一值形态下，新值路径（字段表补类型）与旧值路径（Preload 的 ev.Field 补类型）
// 必须得到完全相同的计数 —— 这是「值未改则不产生 UPDATE」的前提。
func TestNewValuesMediaDeltasMatchesMediaDeltas(t *testing.T) {
	idA := mediaID(8)
	field := model.Field{ID: mediaID(9), Name: "cover", FieldType: "media"}
	value := model.JSONB{"asset_ids": []interface{}{idA.String()}}

	byFieldTable := newValuesMediaDeltas([]model.Field{field},
		[]model.EntryValue{{FieldID: field.ID, Value: value}})
	byPreload := mediaDeltas([]model.EntryValue{{FieldID: field.ID, Value: value, Field: &field}})

	if !reflect.DeepEqual(byFieldTable, byPreload) {
		t.Errorf("两条统计路径不一致：newValuesMediaDeltas() = %#v, mediaDeltas() = %#v",
			byFieldTable, byPreload)
	}
}
