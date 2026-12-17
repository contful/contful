// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package service

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/contful/contful/admin/internal/model"
	"github.com/google/uuid"
)

// 本文件 = T03 的 service 侧守卫，与 relation_ref_shapes_test.go **分工不重叠**：
//
//	relation_ref_shapes_test.go : relationRefsOf 的落库形态表 + resolveFieldItems 的保序/去重
//	本文件                     : (1) 收集阶段的"忽略"规则（非 relation 字段 / 未点名字段 / 空 refs）
//	                             (2) AC9 的 ref 上限（>200 → ErrPopulateTooManyRefs，且计数是去重后）
//	                             (3) 上限常量的取值对齐
//
// 全部用例都**不触 DB**：EntryService.entryRepo 故意留 nil。
// 一旦某条用例真的走到 SQL，nil repo 会 panic → 测试立刻失败，这本身就是断言的一部分
// （本仓库没有 DB fixture，见 ai/release-arch-v1.7.0.md §9.2 的说明）。
//
// ⚠️ 不在此文件/本包重复声明 TestParsePopulate（T01 已声明在 handler 包）与本包既有测试函数名。

// refValueOf 构造一个 relation 字段值的落库形态 {"refs":[{schema,id}…]}
func refValueOf(ids ...string) model.JSONB {
	refs := make([]interface{}, 0, len(ids))
	for _, id := range ids {
		refs = append(refs, map[string]interface{}{"schema": "schema-" + id, "id": id})
	}
	return model.JSONB{"refs": refs}
}

// relationEntry 构造一个只带 1 个 relation 字段值的条目
func relationEntry(entryID, fieldName string, value model.JSONB) *model.Entry {
	return &model.Entry{
		ID: uuid.New(),
		Values: []model.EntryValue{{
			EntryID: uuid.MustParse(entryID),
			Field:   &model.Field{Name: fieldName, FieldType: "relation"},
			Value:   value,
		}},
	}
}

// TestPopulateRelationsSkipsNonRelationAndUnselectedFields 收集阶段的忽略规则（无 DB 往返）。
//
// 三种"没有可解析 ref"的情形必须让 PopulateRelations 直接返回 (nil, nil)：
//   - 字段名不在 populate 列表里（未点名的 relation 字段不展开，AC5 的 admin 侧对应）；
//   - 字段类型不是 relation（media/text 等字段即使名叫 populate 参数也不能被当引用解析）；
//   - relation 字段值里没有 refs（空/形态不符）→ 不算 ref。
func TestPopulateRelationsSkipsNonRelationAndUnselectedFields(t *testing.T) {
	s := &EntryService{} // entryRepo 留 nil：走到 SQL 就会 panic

	validID := uuid.New().String()

	t.Run("未点名的 relation 字段", func(t *testing.T) {
		entries := []*model.Entry{relationEntry(uuid.New().String(), "author", refValueOf(validID))}
		got, err := s.PopulateRelations(nil, uuid.Nil, entries, []string{"tags"})
		if got != nil || err != nil {
			t.Errorf("未点名的字段不应被展开: got=(%#v, %v), want (nil, nil)", got, err)
		}
	})

	t.Run("非 relation 字段", func(t *testing.T) {
		entries := []*model.Entry{{
			ID: uuid.New(),
			Values: []model.EntryValue{{
				Field: &model.Field{Name: "author", FieldType: "text"}, // 非 relation
				Value: model.JSONB{"value": "张三"},
			}},
		}}
		got, err := s.PopulateRelations(nil, uuid.Nil, entries, []string{"author"})
		if got != nil || err != nil {
			t.Errorf("text 字段不应被当作引用解析: got=(%#v, %v), want (nil, nil)", got, err)
		}
	})

	t.Run("relation 字段值为空或形态不符", func(t *testing.T) {
		for _, value := range []model.JSONB{
			{},
			{"refs": []interface{}{}},
			{"refs": "not-an-array"},
			{"value": "plain text"},
			{"refs": []interface{}{map[string]interface{}{"schema": "s"}}}, // 缺 id
		} {
			entries := []*model.Entry{relationEntry(uuid.New().String(), "author", value)}
			got, err := s.PopulateRelations(nil, uuid.Nil, entries, []string{"author"})
			if got != nil || err != nil {
				t.Errorf("value=%#v 不应产生解析结果: got=(%#v, %v), want (nil, nil)", value, got, err)
			}
		}
	})

	t.Run("Field 为 nil 的孤儿 value 不 panic", func(t *testing.T) {
		entries := []*model.Entry{{
			ID:     uuid.New(),
			Values: []model.EntryValue{{Value: refValueOf(validID)}},
		}}
		if got, err := s.PopulateRelations(nil, uuid.Nil, entries, []string{"author"}); got != nil || err != nil {
			t.Errorf("Field 为 nil 时应跳过: got=(%#v, %v), want (nil, nil)", got, err)
		}
	})

	t.Run("entries 中含 nil 元素不 panic", func(t *testing.T) {
		got, err := s.PopulateRelations(nil, uuid.Nil, []*model.Entry{nil}, []string{"author"})
		if got != nil || err != nil {
			t.Errorf("nil entry 应被跳过: got=(%#v, %v), want (nil, nil)", got, err)
		}
	})
}

// makeRefIDs 生成 n 个互不相同的 UUID 字符串
func makeRefIDs(n int) []string {
	ids := make([]string, 0, n)
	for i := 0; i < n; i++ {
		ids = append(ids, uuid.New().String())
	}
	return ids
}

// TestPopulateRelationsRejectsTooManyRefs AC9：单请求 ref 总数 > 200 → ErrPopulateTooManyRefs。
//
// 这里能脱离 DB 断言，是因为上限判定发生在 SQL 之前（PopulateRelations 的 ② 步）：
// entryRepo 留 nil，若没拦住就会 panic。
// 文案必须指出 "max 200" 与真实数量（Q2：不静默截断，且能指认超限项）。
func TestPopulateRelationsRejectsTooManyRefs(t *testing.T) {
	s := &EntryService{}

	ids := makeRefIDs(maxPopulateRefs + 1)                // 201 个不同 id
	value := refValueOf(append(ids, ids[:5]...)...)       // 再塞 5 个重复 id
	entries := []*model.Entry{relationEntry(uuid.New().String(), "author", value)}

	got, err := s.PopulateRelations(nil, uuid.Nil, entries, []string{"author"})
	if err == nil {
		t.Fatalf("201 个 ref 应报错，实际 got=%#v", got)
	}
	if got != nil {
		t.Errorf("报错时应返回 nil 结果，实际 %#v", got)
	}
	if !errors.Is(err, ErrPopulateTooManyRefs) {
		t.Fatalf("错误必须可 errors.Is(ErrPopulateTooManyRefs) 命中（handler 靠它映射 400）: %v", err)
	}

	msg := err.Error()
	for _, want := range []string{"too many refs to resolve", "max 200", "got 201"} {
		if !strings.Contains(msg, want) {
			t.Errorf("错误文案应包含 %q，实际 %q", want, msg)
		}
	}

	// 打包方式必须与 handler 的 400 文案契约一致（fmt.Errorf("%w: max %d, got %d", …)）
	wantWrapped := fmt.Sprintf("%v: max %d, got %d", ErrPopulateTooManyRefs, maxPopulateRefs, maxPopulateRefs+1)
	if msg != wantWrapped {
		t.Errorf("错误文案不符:\n want=%q\n  got=%q", wantWrapped, msg)
	}
}

// TestPopulateRelationsLimitCountsDedupedRefs 上限计的是**去重后的 ref id 数**
// （与实际下发给 SQL 的 IN 列表长度一致）：同一 id 被引用多次不重复计数。
//
// 断言方式：201 个不同 id（重复 5 次）→ 报 "got 201"（不是 206）。
// 反过来"200 个不同 id 重复 50 次"不该触发上限 —— 但那会走到 SQL（nil repo 会 panic），
// 故只能由上面的 got 计数断言 + 联调（AC9/AC3）覆盖，这里显式说明覆盖边界。
func TestPopulateRelationsLimitCountsDedupedRefs(t *testing.T) {
	s := &EntryService{}

	ids := makeRefIDs(maxPopulateRefs + 1)
	dups := make([]string, 0, len(ids)+50)
	dups = append(dups, ids...)
	for i := 0; i < 5; i++ {
		dups = append(dups, ids...)
	} // 5 倍重复
	entries := []*model.Entry{relationEntry(uuid.New().String(), "author", refValueOf(dups...))}

	_, err := s.PopulateRelations(nil, uuid.Nil, entries, []string{"author"})
	if !errors.Is(err, ErrPopulateTooManyRefs) {
		t.Fatalf("应命中 ErrPopulateTooManyRefs，实际 %v", err)
	}
	if !strings.Contains(err.Error(), fmt.Sprintf("got %d", maxPopulateRefs+1)) {
		t.Errorf("计数必须是去重后的 %d，实际 %q", maxPopulateRefs+1, err.Error())
	}
}

// TestPopulateRelationsLimitIsPerRequestAcrossEntries 上限是"整个请求"而非"每个条目"：
// 单个条目 101 个 ref × 2 个条目 = 202 个不同 id → 超限（AC9 的 request 口径）。
func TestPopulateRelationsLimitIsPerRequestAcrossEntries(t *testing.T) {
	s := &EntryService{}

	half := maxPopulateRefs/2 + 1 // 101
	entries := []*model.Entry{
		relationEntry(uuid.New().String(), "author", refValueOf(makeRefIDs(half)...)),
		relationEntry(uuid.New().String(), "author", refValueOf(makeRefIDs(half)...)),
	}

	_, err := s.PopulateRelations(nil, uuid.Nil, entries, []string{"author"})
	if err == nil {
		t.Fatal("2 个条目合计 202 个不同 ref 应超限")
	}
	if !errors.Is(err, ErrPopulateTooManyRefs) {
		t.Errorf("应命中 ErrPopulateTooManyRefs，实际 %v", err)
	}
	if !strings.Contains(err.Error(), fmt.Sprintf("got %d", half*2)) {
		t.Errorf("计数应跨条目累计为 %d，实际 %q", half*2, err.Error())
	}
}

// TestMaxPopulateRefsValue Q2 的上限常量对齐（改这个值必须同步 openapi 侧与文档 §10.2）。
func TestMaxPopulateRefsValue(t *testing.T) {
	if maxPopulateRefs != 200 {
		t.Errorf("maxPopulateRefs 应为 200，实际 %d", maxPopulateRefs)
	}
	if ErrPopulateTooManyRefs.Error() != "too many refs to resolve" {
		t.Errorf("哨兵文案应为 %q，实际 %q", "too many refs to resolve", ErrPopulateTooManyRefs.Error())
	}
}

// TestResolveOptionsZeroValueIsAdminSemantics v1.7.0 三处调用传零值：
// admin 侧必须能解析 draft（RequirePublished=false）且不做 locale 过滤。
// 该断言锁住"零值 = admin 语义"这条约定，防止有人把零值改成 requirePublished。
func TestResolveOptionsZeroValueIsAdminSemantics(t *testing.T) {
	var zero ResolveOptions
	if zero.RequirePublished {
		t.Error("ResolveOptions 零值必须是 RequirePublished=false（admin 需要看到 draft）")
	}
	if zero.Locale != "" {
		t.Error("ResolveOptions 零值必须是 Locale=\"\"（v1.7.0 不做 locale 过滤）")
	}
}
