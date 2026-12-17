// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package repository

import (
	"context"
	"database/sql/driver"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/callbacks"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/schema"

	"github.com/contful/contful/admin/internal/model"
)

// 本文件是 v1.9.3（方案 B / `Optional[T]` 三态）在 **SQL 落库形态**上的判据（QA 复核轮补充）。
//
// 三态解码（model/optional_test.go）与 service 的翻译函数（service/schema_optional_test.go）
// 都已经被钉死，但两者之间还隔着**一段没人验证的推理**：
//
//	「service 把 field.DefaultValue 置成 nil 之后，gorm 的 Save() 到底会不会把它写进 UPDATE？」
//
// 为什么必须验证：`Field.Config/Validation/Display` 的 gorm tag 带 `default:'{}'`，
// `ContentSchema.DraftAutosaveInterval` 带 `default:null`。gorm 在 **INSERT** 时会对
// 「有默认值且是零值」的列跳过（改用 DB 默认值）—— 如果 UPDATE 也这么干，那么
// 「清空」会在 service 层正确、在 SQL 层静默失效（列保持旧值），清空功能整体落空。
//
// 结论（本文件钉住）：repository 的 Update 走 `db.Save(entity)`，Save 在**主键非零**时
// 走 update 分支并强制 `Selects=["*"]`（gorm.go 的 Save 实现）；`SelectAndOmitColumns`
// 把 `"*"` 展开成「每一列都 select」，于是 callbacks/update.go 的
// `if (ok || !isZero) && field.Updatable` 里 `ok==true` 恒成立 —— **零值（nil / 0）
// 一样进 SET**。所以 nil 真的会落成 SQL NULL。
//
// 做法与 internal/audit/integrity_insert_values_test.go 同款：手搓 *gorm.Statement
// （DryRun），直接调 gorm 组 SET 的那一步 `callbacks.ConvertToAssignments`，不连 DB。

// pgValue 把 SET 里的待写值翻成 **PG 真正收到的东西**（SQL NULL / `{}` 文本 / int64）。
//
// gorm 的 AddVar 只是把值塞进 stmt.Vars，最后一步由 database/sql 的
// DefaultParameterConverter 做归一化（driver.Valuer 调 Value()、nil 指针 → NULL、
// 非 nil 指针解引用）。这里直接复用同一个转换器，判据才落在 SQL 语义上，
// 而不是落在 gorm 的内部表示上（比如 `(*model.JSONB)(nil)` 这种「类型化 nil」）。
func pgValue(t *testing.T, v any) driver.Value {
	t.Helper()
	dv, err := driver.DefaultParameterConverter.ConvertValue(v)
	if err != nil {
		t.Fatalf("DefaultParameterConverter.ConvertValue(%#v) 失败: %v", v, err)
	}
	return dv
}

// saveUpdateSetByName 复刻 `db.Save(entity)` 的 UPDATE 分支，返回「列名 → 待写入值」。
//
// 关键的三点复刻：
//   - Selects = ["*"]（gorm.Save 在 !selectedUpdate 时自己 append 的那个）；
//   - Dest == Model（Save 里 `tx.Statement.Dest = value`，execute 时 Model 缺省取 Dest）；
//   - Model / Dest 都是同一个指针（才会走「所有字段都可写」的分支）。
func saveUpdateSetByName(t *testing.T, entity any, table string) map[string]any {
	t.Helper()

	parsed, err := schema.Parse(entity, &sync.Map{}, schema.NamingStrategy{})
	if err != nil {
		t.Fatalf("schema.Parse(%T) 失败: %v", entity, err)
	}

	stmt := &gorm.Statement{
		Table:        table,
		Schema:       parsed,
		Dest:         entity,
		Model:        entity,
		ReflectValue: reflect.ValueOf(entity).Elem(),
		Context:      context.Background(),
		Selects:      []string{"*"}, // gorm.Save 的固定行为
		// ConvertToAssignments 会给主键加 WHERE 子句（AddClause 写 Clauses）；
		// 手搓的 Statement 没有 gorm.Open 的初始化，必须自己补上这个 map。
		Clauses: map[string]clause.Clause{},
	}

	db := &gorm.DB{Config: &gorm.Config{DryRun: true}, Statement: stmt}
	stmt.DB = db
	db.NowFunc = func() time.Time { return time.Now().Local() } // 手搓 DB 没走 gorm.Open，AutoUpdateTime 要用

	set := callbacks.ConvertToAssignments(stmt)

	out := make(map[string]any, len(set))
	for _, assignment := range set {
		if assignment.Column.Name == "" {
			continue
		}
		out[assignment.Column.Name] = assignment.Value
	}
	if len(out) == 0 {
		t.Fatal("ConvertToAssignments 返回空 SET —— Save 不会发出任何 UPDATE 赋值（测试前置条件不成立）")
	}
	return out
}

// TestFieldSaveWritesNullOnClear 清空语义的最后一跳：
// `default_value` / `conditional_display` 置 nil → **必须**出现在 SET 里且值为 nil（SQL NULL）。
//
// 缺了这一条，「清空 default_value」会在 service 层通过、在 DB 层静默无效
// （列保持旧值，接口却返回 200）—— 这正是 v1.9.1 那个 keep workaround 的成因。
func TestFieldSaveWritesNullOnClear(t *testing.T) {
	field := &model.Field{
		ID:                 uuid.New(),
		ContentSchemaID:    uuid.New(),
		Name:               "title",
		Label:              "标题",
		FieldType:          "text",
		Config:             model.JSONB{},
		Validation:         model.JSONB{},
		Display:            model.JSONB{},
		DefaultValue:       nil, // nullableJSONB(Null[JSONB]())
		ConditionalDisplay: nil, // 同上
	}

	set := saveUpdateSetByName(t, field, model.Field{}.TableName())

	for _, col := range []string{"default_value", "conditional_display"} {
		v, ok := set[col]
		if !ok {
			t.Errorf("%s 不在 UPDATE 的 SET 里 —— 清空不会落库（gorm 把它当成零值跳过了）", col)
			continue
		}
		if dv := pgValue(t, v); dv != nil {
			t.Errorf("%s 落库 = %#v, want SQL NULL（清空必须真的写成 NULL）", col, dv)
		}
	}

	// config / validation / display 清空后是**空对象**（三列 JSONB NOT NULL），
	// 落库形态必须是 `{}` 文本而不是 SQL NULL —— 否则直接撞 23502 → 500。
	for _, col := range []string{"config", "validation", "display"} {
		v, ok := set[col]
		if !ok {
			t.Errorf("%s 不在 UPDATE 的 SET 里", col)
			continue
		}
		dv := pgValue(t, v)
		if dv == nil {
			t.Errorf("%s 落库 = SQL NULL —— 会撞 JSONB NOT NULL → 23502 → 500", col)
			continue
		}
		bytes, isBytes := dv.([]byte)
		if !isBytes {
			t.Errorf("%s 落库 = %#v (%T), 期望 JSON 文本", col, dv, dv)
			continue
		}
		if string(bytes) != "{}" {
			t.Errorf("%s 落库 = %s, want {}", col, bytes)
		}
	}
}

// TestFieldSaveWritesValueOnSet 有值（含 `{}`）时照常落库 —— 清空改造不能把「写值」搞坏。
func TestFieldSaveWritesValueOnSet(t *testing.T) {
	defaultValue := model.JSONB{"channel": "web"}
	conditional := model.JSONB{"field": "status", "equals": "published"}
	field := &model.Field{
		ID:                 uuid.New(),
		ContentSchemaID:    uuid.New(),
		Name:               "title",
		Label:              "标题",
		FieldType:          "text",
		Config:             model.JSONB{"max_length": float64(120)},
		Validation:         model.JSONB{"required": true},
		Display:            model.JSONB{"placeholder": "请输入"},
		DefaultValue:       &defaultValue,
		ConditionalDisplay: &conditional,
	}

	set := saveUpdateSetByName(t, field, model.Field{}.TableName())

	if v, ok := set["default_value"]; !ok {
		t.Error("default_value 不在 SET 里")
	} else if dv := pgValue(t, v); string(dv.([]byte)) != `{"channel":"web"}` {
		t.Errorf("default_value 落库 = %#v, want {\"channel\":\"web\"}", dv)
	}
	if v, ok := set["conditional_display"]; !ok {
		t.Error("conditional_display 不在 SET 里")
	} else if dv := pgValue(t, v); string(dv.([]byte)) != `{"equals":"published","field":"status"}` {
		t.Errorf("conditional_display 落库 = %#v, want {equals:published,field:status}", dv)
	}
}

// TestContentSchemaSaveWritesNullInterval `draft_autosave_interval` 清空 → 同一条链路的 NULL 落库。
//
// 该列 tag 是 `default:null`（model/schema.go:29）；如果 gorm 把「有默认值的零值列」
// 从 UPDATE 里剔掉，清空就会静默失效。
func TestContentSchemaSaveWritesNullInterval(t *testing.T) {
	ct := &model.ContentSchema{
		ID:                    uuid.New(),
		SiteID:                uuid.New(),
		Name:                  "文章",
		Slug:                  "article",
		Kind:                  model.ContentSchemaKindCollection,
		DraftAutosaveInterval: nil, // Ptr() 对 null 返回 nil
	}

	set := saveUpdateSetByName(t, ct, model.ContentSchema{}.TableName())

	v, ok := set["draft_autosave_interval"]
	if !ok {
		t.Fatal("draft_autosave_interval 不在 SET 里 —— null 清空会静默失效")
	}
	if dv := pgValue(t, v); dv != nil {
		t.Fatalf("draft_autosave_interval 落库 = %#v, want SQL NULL", dv)
	}
}

// TestContentSchemaSaveWritesZeroInterval `0` 是合法值，必须**照常**写进 SET。
//
// `*int` 指向 0 时 gorm 的 `isZero` 判定为 true，只有 `Selects=["*"]` 能救它。
// 若哪天有人把 Save 换成 `Updates(entity)`（不带 Select），`0` 会被静默跳过 ——
// 那会让 `/schemas` 的「关闭自动保存（0）」变成一个改不动的字段。
func TestContentSchemaSaveWritesZeroInterval(t *testing.T) {
	zero := 0
	ct := &model.ContentSchema{
		ID:                    uuid.New(),
		SiteID:                uuid.New(),
		Name:                  "文章",
		Slug:                  "article",
		Kind:                  model.ContentSchemaKindCollection,
		DraftAutosaveInterval: &zero,
	}

	set := saveUpdateSetByName(t, ct, model.ContentSchema{}.TableName())

	v, ok := set["draft_autosave_interval"]
	if !ok {
		t.Fatal("draft_autosave_interval=0 被跳过了 —— 0 是合法值，不是「不改」")
	}
	if dv := pgValue(t, v); dv != int64(0) {
		t.Fatalf("draft_autosave_interval 落库 = %#v, want int64(0)", dv)
	}
}
