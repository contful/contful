// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

// Package yamlfs 是 CLI 的「Git 化」文件层：schema YAML（PRD §8.5）与
// entry Markdown+frontmatter（PRD §8.4）的双向转换。
//
// 设计约束（arch §15.1 E4 Review 关注 ④⑤）：
//
//  1. **导出 → 导入 → 再导出，字节必须完全一致**（`git diff` 为空）。
//     因此：字段集合是封闭的（不带 id / created_time 这类服务端字段进文件）、
//     字段顺序固定（sort_order 稳定排序）、map 交给 yaml.v3 按键名排序；
//  2. 服务端的值形态（media `{"asset_ids":[]}` / relation `{"refs":[]}`）与文件形态
//     （裸数组 / 引用列表）互转，全部集中在 entry.go；
//  3. `password` 字段（v1.8.0 起已不允许新建，但存量仍可读）：pull 只写占位符
//     `***`，push 遇到占位符**不覆盖**服务端值。
package yamlfs

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/contful/contful/pkg/api"
)

// fileHeader 导出文件的头部注释（人工知道这文件从哪来、能不能手改）。
const fileHeader = "# 由 `contful schema export` 生成；`contful schema import` 可写回。\n" +
	"# 手改时请保持字段名与缩进（config/validation 按 field_type 原样透传）。\n"

// yamlIndent 文件缩进（2 空格，与 PRD §8.4 / §8.5 的示例一致）。
const yamlIndent = 2

// MarshalYAML 以统一缩进编码 YAML（所有文件都用它，保证往返字节稳定）。
func MarshalYAML(value any) ([]byte, error) {
	var buf bytes.Buffer
	encoder := yaml.NewEncoder(&buf)
	encoder.SetIndent(yamlIndent)
	if err := encoder.Encode(value); err != nil {
		return nil, fmt.Errorf("encode yaml: %w", err)
	}
	if err := encoder.Close(); err != nil {
		return nil, fmt.Errorf("close yaml encoder: %w", err)
	}
	return buf.Bytes(), nil
}

// SchemaFile schema YAML 的文件形态（PRD §8.5）。
//
// 与 api.Schema 的差异：**不含** id（新建时为空）/ created_by / created_time /
// updated_time 这类服务端字段（id 仅作参考保留在文件里，import 按 slug 匹配，
// 不看 id —— 见 SchemaMetaDiff 的说明）。
type SchemaFile struct {
	ID                    string      `yaml:"id,omitempty"`
	Name                  string      `yaml:"name"`
	Slug                  string      `yaml:"slug"`
	Description           string      `yaml:"description,omitempty"`
	Kind                  string      `yaml:"kind"`
	VersioningEnabled     bool        `yaml:"versioning_enabled"`
	DraftAutosaveInterval *int        `yaml:"draft_autosave_interval,omitempty"`
	IsActive              bool        `yaml:"is_active"`
	SortOrder             int         `yaml:"sort_order"`
	Fields                []FieldFile `yaml:"fields,omitempty"`
}

// FieldFile 单个字段的文件形态（不含 id / schema_id / created_time / updated_time）。
type FieldFile struct {
	Name               string         `yaml:"name"`
	Label              string         `yaml:"label"`
	Description        string         `yaml:"description,omitempty"`
	FieldType          string         `yaml:"field_type"`
	SortOrder          int            `yaml:"sort_order"`
	Config             map[string]any `yaml:"config,omitempty"`
	Validation         map[string]any `yaml:"validation,omitempty"`
	Display            map[string]any `yaml:"display,omitempty"`
	DefaultValue       any            `yaml:"default_value,omitempty"`
	ConditionalDisplay any            `yaml:"conditional_display,omitempty"`
}

// EncodeSchema 把服务端 Schema 转成文件形态（schema export）。
func EncodeSchema(s *api.Schema) (*SchemaFile, error) {
	if s == nil {
		return nil, fmt.Errorf("yamlfs: EncodeSchema requires a schema")
	}
	out := &SchemaFile{
		ID:                    s.ID,
		Name:                  s.Name,
		Slug:                  s.Slug,
		Description:           s.Description,
		Kind:                  s.Kind,
		VersioningEnabled:     s.VersioningEnabled,
		DraftAutosaveInterval: s.DraftAutosaveInterval,
		IsActive:              s.IsActive,
		SortOrder:             s.SortOrder,
	}
	if len(s.Fields) > 0 {
		out.Fields = make([]FieldFile, 0, len(s.Fields))
		for i := range s.Fields {
			out.Fields = append(out.Fields, encodeField(&s.Fields[i]))
		}
		// 稳定排序：先按 sort_order，相等时保持服务端返回的相对顺序
		sort.SliceStable(out.Fields, func(i, j int) bool {
			return out.Fields[i].SortOrder < out.Fields[j].SortOrder
		})
	}
	return out, nil
}

// encodeField api.Field → FieldFile。
func encodeField(f *api.Field) FieldFile {
	out := FieldFile{
		Name:               f.Name,
		Label:              f.Label,
		Description:        f.Description,
		FieldType:          f.FieldType,
		SortOrder:          f.SortOrder,
		Config:             cloneMap(f.Config),
		Validation:         cloneMap(f.Validation),
		Display:            cloneMap(f.Display),
		DefaultValue:       f.DefaultValue,
		ConditionalDisplay: f.ConditionalDisplay,
	}
	return out
}

// DecodeSchema 解析 schema YAML 文本（含 split 形态的单字段 YAML）。
//
// 校验：slug / name / kind 必填；字段名非空且不重复；field_type 非空。
func DecodeSchema(data []byte) (*SchemaFile, error) {
	file := &SchemaFile{}
	if err := yaml.Unmarshal(data, file); err != nil {
		return nil, fmt.Errorf("parse schema yaml: %w", err)
	}
	if err := file.Validate(); err != nil {
		return nil, err
	}
	return file, nil
}

// DecodeField 解析单个字段 YAML（schema export --split 的产物）。
func DecodeField(data []byte) (*FieldFile, error) {
	field := &FieldFile{}
	if err := yaml.Unmarshal(data, field); err != nil {
		return nil, fmt.Errorf("parse field yaml: %w", err)
	}
	if err := field.Validate(); err != nil {
		return nil, err
	}
	return field, nil
}

// Validate 校验 schema 文件的必填项（import 前）。
func (f *SchemaFile) Validate() error {
	if f == nil {
		return fmt.Errorf("yamlfs: nil schema file")
	}
	if strings.TrimSpace(f.Slug) == "" {
		return fmt.Errorf("schema file: slug is required")
	}
	if strings.TrimSpace(f.Name) == "" {
		return fmt.Errorf("schema file %s: name is required", f.Slug)
	}
	if strings.TrimSpace(f.Kind) == "" {
		return fmt.Errorf("schema file %s: kind is required (collection | single)", f.Slug)
	}
	if f.Kind != "collection" && f.Kind != "single" {
		return fmt.Errorf("schema file %s: kind must be collection or single (got %q)", f.Slug, f.Kind)
	}
	seen := make(map[string]bool, len(f.Fields))
	for i := range f.Fields {
		if err := f.Fields[i].Validate(); err != nil {
			return fmt.Errorf("schema file %s: %w", f.Slug, err)
		}
		if seen[f.Fields[i].Name] {
			return fmt.Errorf("schema file %s: duplicate field name %q", f.Slug, f.Fields[i].Name)
		}
		seen[f.Fields[i].Name] = true
	}
	return nil
}

// Validate 校验字段文件的必填项。
func (f *FieldFile) Validate() error {
	if strings.TrimSpace(f.Name) == "" {
		return fmt.Errorf("field: name is required")
	}
	if strings.TrimSpace(f.FieldType) == "" {
		return fmt.Errorf("field %s: field_type is required", f.Name)
	}
	return nil
}

// Bytes 把 schema 渲染成 YAML 字节（带头部注释）。
func (f *SchemaFile) Bytes() ([]byte, error) {
	payload, err := MarshalYAML(f)
	if err != nil {
		return nil, fmt.Errorf("encode schema yaml: %w", err)
	}
	return append([]byte(fileHeader), payload...), nil
}

// Bytes 把单个字段渲染成 YAML 字节（split 导出用）。
func (f FieldFile) Bytes() ([]byte, error) {
	payload, err := MarshalYAML(f)
	if err != nil {
		return nil, fmt.Errorf("encode field yaml: %w", err)
	}
	return payload, nil
}

// SchemaCreatePayload 生成 POST /content/schemas 的请求体。
//
// 注意 ContentSchemaCreate **没有** is_active（新建恒为 active），所以这里不带。
func SchemaCreatePayload(f *SchemaFile) map[string]any {
	payload := map[string]any{
		"name":               f.Name,
		"slug":               f.Slug,
		"description":        f.Description,
		"kind":               f.Kind,
		"versioning_enabled": f.VersioningEnabled,
		"sort_order":         f.SortOrder,
	}
	if f.DraftAutosaveInterval != nil {
		payload["draft_autosave_interval"] = *f.DraftAutosaveInterval
	}
	return payload
}

// Diff 一处差异的计算结果（schema 元数据级 / 字段级共用）。
//
// **清空语义（v1.9.3 / 方案 B）**：admin 的 `ContentSchemaUpdate` / `FieldUpdate` 里
// 可空字段改成了 `Optional[T]` 三态，JSON `null` 现在真的能清空 —— 所以**所有**清空
// 都进 Patch，统一用 `null` 表达：
//
//	标量字段（name / label / description …）→ 清空是 `""`（本来就是「改成空串」）
//	可空字段（draft_autosave_interval / default_value / conditional_display）→ `null`
//	  → admin 落 NULL
//	JSONB 三列（config / validation / display）→ `null`
//	  → admin 落 `{}`（这三列是 NOT NULL，落不了 NULL）
//
// v1.9.1 的那套 workaround（`Kept` 只提示不发请求 / 清空 config 发 `{}`）已撤销：
// 它只是「服务端表达不了清空」的补丁，现在类型系统已经能表达。
type Diff struct {
	// Patch 需要发给服务端的 PUT 请求体（只含真正有变化的键）；空 = 无需 PUT。
	Patch map[string]any
}

// Changed 是否需要发 PUT（幂等的关键）。
func (d Diff) Changed() bool { return len(d.Patch) > 0 }

// Keys 返回 Patch 键的排序列表（摘要 / 日志用）。
func (d Diff) Keys() []string {
	keys := make([]string, 0, len(d.Patch))
	for k := range d.Patch {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// SchemaMetaDiff 比较文件与服务端的 schema 元数据，只产出真正要发的差异项。
func SchemaMetaDiff(remote *api.Schema, file *SchemaFile) (Diff, error) {
	diff := Diff{Patch: map[string]any{}}
	if remote == nil || file == nil {
		return Diff{}, fmt.Errorf("yamlfs: SchemaMetaDiff requires both sides")
	}
	if file.Name != remote.Name {
		diff.Patch["name"] = file.Name
	}
	if file.Slug != remote.Slug {
		diff.Patch["slug"] = file.Slug
	}
	if file.Description != remote.Description {
		diff.Patch["description"] = file.Description
	}
	if file.Kind != remote.Kind {
		diff.Patch["kind"] = file.Kind
	}
	if file.VersioningEnabled != remote.VersioningEnabled {
		diff.Patch["versioning_enabled"] = file.VersioningEnabled
	}
	if !intPtrEqual(file.DraftAutosaveInterval, remote.DraftAutosaveInterval) {
		if file.DraftAutosaveInterval == nil {
			// 文件里没有这一项 = 清空 → 发 null（admin 侧 Optional[int] 落 NULL）。
			diff.Patch["draft_autosave_interval"] = nil
		} else {
			diff.Patch["draft_autosave_interval"] = *file.DraftAutosaveInterval
		}
	}
	if file.IsActive != remote.IsActive {
		diff.Patch["is_active"] = file.IsActive
	}
	if file.SortOrder != remote.SortOrder {
		diff.Patch["sort_order"] = file.SortOrder
	}
	if len(diff.Patch) == 0 {
		diff.Patch = nil
	}
	return diff, nil
}

// FieldCreatePayload 生成 POST /content/schemas/:id/fields 的请求体。
//
// admin 的 FieldCreate 要求 name / label / field_type 必填（binding），
// 其余是 JSONB / 可空字段。
func FieldCreatePayload(f *FieldFile) map[string]any {
	payload := map[string]any{
		"name":        f.Name,
		"label":       f.Label,
		"description": f.Description,
		"field_type":  f.FieldType,
		"sort_order":  f.SortOrder,
	}
	if len(f.Config) > 0 {
		payload["config"] = f.Config
	}
	if len(f.Validation) > 0 {
		payload["validation"] = f.Validation
	}
	if len(f.Display) > 0 {
		payload["display"] = f.Display
	}
	if f.DefaultValue != nil {
		payload["default_value"] = f.DefaultValue
	}
	if f.ConditionalDisplay != nil {
		payload["conditional_display"] = f.ConditionalDisplay
	}
	return payload
}

// FieldDiff 比较文件与服务端字段，只产出真正要发的差异项（语义同 SchemaMetaDiff）。
func FieldDiff(remote *api.Field, file *FieldFile) (Diff, error) {
	diff := Diff{Patch: map[string]any{}}
	if remote == nil || file == nil {
		return Diff{}, fmt.Errorf("yamlfs: FieldDiff requires both sides")
	}
	if file.Name != remote.Name {
		diff.Patch["name"] = file.Name
	}
	if file.Label != remote.Label {
		diff.Patch["label"] = file.Label
	}
	if file.Description != remote.Description {
		diff.Patch["description"] = file.Description
	}
	if file.FieldType != remote.FieldType {
		diff.Patch["field_type"] = file.FieldType
	}
	if file.SortOrder != remote.SortOrder {
		diff.Patch["sort_order"] = file.SortOrder
	}
	// config / validation / display 清空一律发 null（admin 侧 Optional[JSONB] 落 `{}`，
	// 三列是 NOT NULL 落不了 NULL —— 那是服务端的落库细节，CLI 不必关心）。
	if !equalJSONBColumn(file.Config, remote.Config) {
		diff.Patch["config"] = jsonbColumnPatchValue(file.Config)
	}
	if !equalJSONBColumn(file.Validation, remote.Validation) {
		diff.Patch["validation"] = jsonbColumnPatchValue(file.Validation)
	}
	if !equalJSONBColumn(file.Display, remote.Display) {
		diff.Patch["display"] = jsonbColumnPatchValue(file.Display)
	}
	// default_value / conditional_display 同样：文件里没有 = 清空 = null（admin 落 NULL）。
	// 但这两列的 `{}` 是**合法值**（「默认值/条件是一个空对象」），不能被当成清空
	// —— 与上面三列的区别见 jsonbColumnPatchValue 的注释。
	if !equalJSON(nullablePatchValue(file.DefaultValue), nullablePatchValue(remote.DefaultValue)) {
		diff.Patch["default_value"] = nullablePatchValue(file.DefaultValue)
	}
	if !equalJSON(nullablePatchValue(file.ConditionalDisplay), nullablePatchValue(remote.ConditionalDisplay)) {
		diff.Patch["conditional_display"] = nullablePatchValue(file.ConditionalDisplay)
	}
	if len(diff.Patch) == 0 {
		diff.Patch = nil
	}
	return diff, nil
}

// equalJSONBColumn 比较 config / validation / display 三列的「有效内容」：
// `{}` 与「没有」视为同一个东西（见 jsonbColumnPatchValue）。
// 两边同口径归一化，import 才不会为「空对象 vs 空」这种无意义差异反复发 PUT。
func equalJSONBColumn(a, b map[string]any) bool {
	return equalJSON(jsonbColumnPatchValue(a), jsonbColumnPatchValue(b))
}

// jsonbColumnPatchValue config / validation / display 的补丁值：有内容 → 原样；
// 空（文件里没有 / 显式 `{}`）→ **nil**（JSON `null` = 清空）。
//
// 为什么这三列要把 `{}` 也算清空：它们的文件形态是 `map[string]any` + `omitempty`，
// yaml.v3 把空 map 整个吃掉（与「没有」输出同一个字节，都是不写这个键）—— 服务端
// 存着 `{}` 时导出**不会**写出 `config: {}`。既然「`{}` 与没有」在文件里无法区分，
// 若把 `{}` 当「有值」，导出→导入每轮都会算出一次永不消失的差异（import 不收敛）。
//
// 因此 `{}` 与「没有」等价是**文件格式的既成事实**，不是取舍。
func jsonbColumnPatchValue(m map[string]any) any {
	if len(m) == 0 {
		return nil
	}
	return m
}

// nullablePatchValue default_value / conditional_display 的补丁值：**只有**「没有 /
// 显式 null / nil map」才是清空（→ nil，发 `null`）；`{}` 是**合法值**（「默认值是个
// 空对象」），原样发出去。
//
// 与上面三列的差别来自文件形态：这两个字段在 FieldFile 里是 `any`，yaml.v3 对 `any`
// 里的空 map **不**省略（`default_value: {}` 原样往返，实测）→ `{}` 能被表达，
// 就不该被当成清空吃掉（否则「默认值为空对象」又要变成不可表达 —— 正是本期在治的病）。
func nullablePatchValue(v any) any {
	if v == nil {
		return nil
	}
	// 类型化的 nil map（`map[string]any(nil)`）也算「没有」。
	if m, ok := v.(map[string]any); ok && m == nil {
		return nil
	}
	return v
}

// intPtrEqual 两个 *int 指针的值相等（都 nil 也算相等）。
func intPtrEqual(a, b *int) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// cloneMap 复制一份 map（nil → nil；空 map → nil，避免 yaml 输出 `{}`）。
func cloneMap(in map[string]any) map[string]any {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// canonicalJSON 把任意值序列化成「键有序」的 JSON 串（比较用）。
func canonicalJSON(v any) (string, error) {
	if v == nil {
		return "null", nil
	}
	payload, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(payload), nil
}

// equalJSON 深比较两个值（走 JSON 归一化：map 键序、数字形态差异都被抹平）。
func equalJSON(a, b any) bool {
	sa, errA := canonicalJSON(a)
	sb, errB := canonicalJSON(b)
	if errA != nil || errB != nil {
		return false
	}
	return sa == sb
}

// EqualValues 比较两组字段值（push 的幂等判定）。
func EqualValues(a, b map[string]any) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	return equalJSON(a, b)
}
