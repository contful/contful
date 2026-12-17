// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package yamlfs

import (
	"bytes"
	"fmt"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/contful/contful/pkg/api"
)

// PasswordPlaceholder password 字段在文件里的占位值。
//
// pull 只写占位符（不导出明文），push 遇到占位符**不覆盖**服务端值
// （PRD §8.4；v1.8.0 起已不允许新建 password 字段，这里只为存量字段可读）。
const PasswordPlaceholder = "***"

// BodyFieldName 与 Markdown 正文区对应的字段名（rich_text）。
const BodyFieldName = "body"

// frontmatterDelim YAML frontmatter 分隔线。
const frontmatterDelim = "---"

// EntryMeta frontmatter 里的 `contful:` 段（PRD §8.4）。
//
// status / version / created_time / updated_time 是**只读提示**：
// 状态变更请用 `contful entry publish|unpublish`，push 只用 version 做冲突检测。
type EntryMeta struct {
	ID          string `yaml:"id,omitempty"`
	Schema      string `yaml:"schema,omitempty"`
	Locale      string `yaml:"locale,omitempty"`
	Status      string `yaml:"status,omitempty"`
	Version     int    `yaml:"version,omitempty"`
	CreatedTime string `yaml:"created_time,omitempty"`
	UpdatedTime string `yaml:"updated_time,omitempty"`
}

// EntrySEO frontmatter 里的 `seo:` 段（→ entry 的 seo_title / seo_description / seo_keywords）。
type EntrySEO struct {
	Title       string   `yaml:"title,omitempty"`
	Description string   `yaml:"description,omitempty"`
	Keywords    []string `yaml:"keywords,omitempty"`
}

// entryFrontmatter 文件的 YAML 段（字段顺序 = YAML 输出顺序）。
type entryFrontmatter struct {
	Contful    EntryMeta      `yaml:"contful"`
	SEO        *EntrySEO      `yaml:"seo,omitempty"`
	SortWeight int            `yaml:"sort_weight"`
	Fields     map[string]any `yaml:"fields,omitempty"`
}

// EntryFile 条目文件的内存形态（frontmatter + Markdown 正文）。
//
// Fields 是**文件形态**的字段值（media 裸数组 / relation 引用列表）；
// 调 ToValues 之后才是服务端的 values 形态。
type EntryFile struct {
	Meta       EntryMeta
	SEO        *EntrySEO
	SortWeight int
	Fields     map[string]any
	// Body Markdown 正文（对应 body 字段；空串 = 无正文）。
	Body string
}

// EncodeEntry 把服务端 Entry 渲染成条目文件内容（pull）。
//
// schema 用于查字段类型（media / relation / password 的形态转换必须有它）。
func EncodeEntry(e *api.Entry, schema *api.Schema) ([]byte, error) {
	if e == nil {
		return nil, fmt.Errorf("yamlfs: EncodeEntry requires an entry")
	}
	fields, err := EncodeValues(e.Values, schema)
	if err != nil {
		return nil, err
	}

	doc := &EntryFile{
		Meta: EntryMeta{
			ID:          e.ID,
			Locale:      e.Locale,
			Status:      e.Status,
			Version:     e.Version,
			CreatedTime: e.CreatedTime,
			UpdatedTime: e.UpdatedTime,
		},
		SortWeight: e.SortWeight,
		Fields:     fields,
	}
	if schema != nil {
		doc.Meta.Schema = schema.Slug
	}
	if e.SEOTitle != "" || e.SEODescription != "" || len(e.SEOKeywords) > 0 {
		doc.SEO = &EntrySEO{
			Title:       e.SEOTitle,
			Description: e.SEODescription,
			Keywords:    e.SEOKeywords,
		}
	}
	// 正文：body 字段是字符串时搬到 Markdown 正文区（文件更好读，且 pull→push 幂等）。
	//
	// **只在 schema 真的声明了 body 字段时才搬**：删字段后的存量条目里 body 值是孤儿
	// （schema import --prune / Console 删字段都不会清洗 entries.values）。若此时也搬进
	// 正文区，ToValues 会以「schema has no body field」拒绝 → pull 写出的文件 push 不回去，
	// 该模型下所有带 body 值的条目 `push --all` 整体失败。
	if hasField(schema, BodyFieldName) {
		if raw, ok := doc.Fields[BodyFieldName]; ok {
			if text, isStr := raw.(string); isStr {
				doc.Body = text
				delete(doc.Fields, BodyFieldName)
			}
		}
	}
	return doc.Bytes()
}

// Bytes 渲染成最终文件内容：`---` + YAML + `---` + 正文。
func (f *EntryFile) Bytes() ([]byte, error) {
	if f == nil {
		return nil, fmt.Errorf("yamlfs: nil entry file")
	}
	fields := f.Fields
	if len(fields) == 0 {
		fields = nil
	}
	fm := entryFrontmatter{
		Contful:    f.Meta,
		SEO:        f.SEO,
		SortWeight: f.SortWeight,
		Fields:     fields,
	}
	payload, err := MarshalYAML(&fm)
	if err != nil {
		return nil, fmt.Errorf("encode entry yaml: %w", err)
	}

	var buf bytes.Buffer
	buf.WriteString(frontmatterDelim + "\n")
	buf.Write(payload)
	if !bytes.HasSuffix(payload, []byte("\n")) {
		buf.WriteString("\n")
	}
	buf.WriteString(frontmatterDelim + "\n")
	if body := f.Body; body != "" {
		buf.WriteString("\n")
		buf.WriteString(body)
		if !strings.HasSuffix(body, "\n") {
			buf.WriteString("\n")
		}
	}
	return buf.Bytes(), nil
}

// DecodeEntry 解析条目文件（Markdown+frontmatter 或纯 YAML）。
//
// 两种输入形态：
//
//  1. 以 `---` 起头 → 标准 frontmatter + 正文（pull 的产物）；
//  2. 纯 YAML（`entry create/update -f patch.yaml`）：
//     含 `fields` / `contful` / `seo` / `sort_weight` 任一顶层键 → 按 frontmatter 解析；
//     否则把整个映射当作字段值（`title: xxx` 这种最简写法）。
func DecodeEntry(data []byte) (*EntryFile, error) {
	yamlPart, body, err := splitFrontmatter(data)
	if err != nil {
		return nil, err
	}

	var probe map[string]any
	if len(bytes.TrimSpace(yamlPart)) > 0 {
		if err := yaml.Unmarshal(yamlPart, &probe); err != nil {
			return nil, fmt.Errorf("parse entry yaml: %w", err)
		}
	}

	doc := &EntryFile{Body: body, Fields: map[string]any{}}
	if hasFrontmatterKeys(probe) {
		var raw entryFrontmatter
		if err := yaml.Unmarshal(yamlPart, &raw); err != nil {
			return nil, fmt.Errorf("parse entry frontmatter: %w", err)
		}
		doc.Meta = raw.Contful
		doc.SEO = raw.SEO
		doc.SortWeight = raw.SortWeight
		if raw.Fields != nil {
			doc.Fields = raw.Fields
		}
		return doc, nil
	}
	if probe != nil {
		doc.Fields = probe
	}
	return doc, nil
}

// splitFrontmatter 把文件拆成 (YAML 段, Markdown 正文)。
//
// 正文的归一化：去掉紧跟分隔线的那一个空行、去掉末尾空白行 —— 这样
// pull → push → pull 的字节往返是稳定的（不会因为尾随换行产生无意义的 diff）。
func splitFrontmatter(data []byte) ([]byte, string, error) {
	text := string(data)
	if !strings.HasPrefix(text, frontmatterDelim) {
		return data, "", nil
	}
	// 去掉起始分隔线
	rest := text[len(frontmatterDelim):]
	rest = strings.TrimPrefix(rest, "\r")
	if !strings.HasPrefix(rest, "\n") {
		// `---foo` 这种不是 frontmatter → 整段当 YAML
		return data, "", nil
	}
	rest = rest[1:]

	// 找结束分隔线（行首的 ---）
	idx := indexOfDelimLine(rest)
	if idx < 0 {
		return nil, "", fmt.Errorf("parse entry: frontmatter is not terminated by %q", frontmatterDelim)
	}
	yamlPart := rest[:idx]
	tail := rest[idx+len(frontmatterDelim):]
	tail = strings.TrimPrefix(tail, "\r")
	tail = strings.TrimPrefix(tail, "\n")
	body := strings.TrimPrefix(tail, "\n") // 分隔线后的那一个空行
	body = strings.TrimRight(body, "\r\n \t")
	if body != "" {
		body += "\n"
	}
	return []byte(yamlPart), body, nil
}

// indexOfDelimLine 找「行首为 --- 且整行只有 ---」的位置（返回该行起点下标）。
func indexOfDelimLine(s string) int {
	const delim = frontmatterDelim
	for offset := 0; offset <= len(s); {
		if strings.HasPrefix(s[offset:], delim) {
			lineEnd := strings.IndexByte(s[offset:], '\n')
			candidate := s[offset:]
			if lineEnd >= 0 {
				candidate = candidate[:lineEnd]
			}
			if strings.TrimRight(candidate, "\r") == delim {
				return offset
			}
		}
		nl := strings.IndexByte(s[offset:], '\n')
		if nl < 0 {
			return -1
		}
		offset += nl + 1
	}
	return -1
}

// hasFrontmatterKeys 顶层是否出现 frontmatter 段名。
func hasFrontmatterKeys(m map[string]any) bool {
	if m == nil {
		return false
	}
	for _, key := range []string{"contful", "seo", "fields", "sort_weight"} {
		if _, ok := m[key]; ok {
			return true
		}
	}
	return false
}

// ToValues 把文件形态的字段值转成服务端 values 形态（media / relation 包装）。
//
// 额外校验：Markdown 正文有内容时，schema 必须存在 body 字段（否则报错，
// 避免「写了正文却被静默丢弃」）。
func (f *EntryFile) ToValues(schema *api.Schema) (map[string]any, error) {
	if f == nil {
		return nil, fmt.Errorf("yamlfs: nil entry file")
	}
	fields := make(map[string]any, len(f.Fields))
	for k, v := range f.Fields {
		fields[k] = v
	}
	if f.Body != "" {
		if _, exists := fields[BodyFieldName]; exists {
			return nil, fmt.Errorf("entry file defines %q both in fields and as markdown body", BodyFieldName)
		}
		if !hasField(schema, BodyFieldName) {
			return nil, fmt.Errorf("entry file has a markdown body but schema %s has no %q field",
				schemaSlug(schema), BodyFieldName)
		}
		fields[BodyFieldName] = f.Body
	}
	return DecodeValues(fields, schema)
}

// DecodeValues 文件形态 → 服务端 values。
//
//	media    : ["<asset-uuid>"]                    → {"asset_ids": [...]}
//	relation : [{schema_id, entry_id}]              → {"refs": [{schema, id}, ...]}
//	password : "***"（占位符）                       → 原样带上，由调用方在合并时保留服务端值
//	其余类型 : 直传
func DecodeValues(fields map[string]any, schema *api.Schema) (map[string]any, error) {
	out := make(map[string]any, len(fields))
	names := sortedKeys(fields)
	for _, name := range names {
		value := fields[name]
		field := fieldOf(schema, name)
		if field == nil {
			out[name] = value // schema 里没有这个字段（孤儿值）→ 原样透传
			continue
		}
		switch field.FieldType {
		case "media":
			converted, err := decodeMedia(name, value)
			if err != nil {
				return nil, err
			}
			out[name] = converted
		case "relation":
			converted, err := decodeRelation(name, value)
			if err != nil {
				return nil, err
			}
			out[name] = converted
		default:
			out[name] = value
		}
	}
	return out, nil
}

// EncodeValues 服务端 values → 文件形态（media / relation 解包；password 写占位符）。
func EncodeValues(values map[string]any, schema *api.Schema) (map[string]any, error) {
	out := make(map[string]any, len(values))
	names := sortedKeys(values)
	for _, name := range names {
		value := values[name]
		field := fieldOf(schema, name)
		if field == nil {
			out[name] = value
			continue
		}
		switch field.FieldType {
		case "media":
			converted, err := encodeMedia(name, value)
			if err != nil {
				return nil, err
			}
			out[name] = converted
		case "relation":
			converted, err := encodeRelation(name, value)
			if err != nil {
				return nil, err
			}
			out[name] = converted
		case "password":
			// 不导出明文：有值就写占位符（值为空则连占位符都不写）
			if text, ok := value.(string); ok && text != "" {
				out[name] = PasswordPlaceholder
			}
		default:
			out[name] = value
		}
	}
	return out, nil
}

// decodeMedia 文件形态的 media 值 → {"asset_ids": [...]}。
//
// 已是服务端形态（含 asset_ids 的对象）→ 原样透传（手写文件 / 幂等比较用）。
func decodeMedia(name string, value any) (any, error) {
	switch typed := value.(type) {
	case nil:
		return nil, nil
	case []any:
		ids := make([]any, 0, len(typed))
		for i, item := range typed {
			str, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("field %s: asset id at index %d must be a string", name, i)
			}
			ids = append(ids, str)
		}
		return map[string]any{"asset_ids": ids}, nil
	case map[string]any:
		if _, ok := typed["asset_ids"]; ok {
			return typed, nil
		}
		return typed, nil
	default:
		return nil, fmt.Errorf("field %s: media value must be a list of asset ids (got %T)", name, value)
	}
}

// encodeMedia {"asset_ids": [...]} → 裸数组。
func encodeMedia(name string, value any) (any, error) {
	switch typed := value.(type) {
	case nil:
		return nil, nil
	case []any:
		return typed, nil
	case map[string]any:
		raw, ok := typed["asset_ids"]
		if !ok {
			return typed, nil // 非主路径形态 → 原样带出，不丢数据
		}
		ids, ok := raw.([]any)
		if !ok {
			return nil, fmt.Errorf("field %s: asset_ids must be an array", name)
		}
		return ids, nil
	default:
		return nil, fmt.Errorf("field %s: media value must be {\"asset_ids\": [...]} (got %T)", name, value)
	}
}

// decodeRelation 文件形态的 relation 值 → {"refs":[{"schema":..,"id":..}]}。
//
// 文件里两种写法都接受：{schema_id, entry_id}（PRD §8.4 的写法）与 {schema, id}（线上形态）。
func decodeRelation(name string, value any) (any, error) {
	switch typed := value.(type) {
	case nil:
		return nil, nil
	case []any:
		refs := make([]any, 0, len(typed))
		for i, item := range typed {
			ref, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("field %s: ref at index %d must be an object with schema and id", name, i)
			}
			schemaRef, idRef, err := refKeys(name, i, ref)
			if err != nil {
				return nil, err
			}
			refs = append(refs, map[string]any{"schema": schemaRef, "id": idRef})
		}
		return map[string]any{"refs": refs}, nil
	case map[string]any:
		raw, ok := typed["refs"]
		if !ok {
			return typed, nil
		}
		list, ok := raw.([]any)
		if !ok {
			return nil, fmt.Errorf("field %s: refs must be an array", name)
		}
		refs := make([]any, 0, len(list))
		for i, item := range list {
			ref, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("field %s: ref at index %d must be an object with schema and id", name, i)
			}
			schemaRef, idRef, err := refKeys(name, i, ref)
			if err != nil {
				return nil, err
			}
			refs = append(refs, map[string]any{"schema": schemaRef, "id": idRef})
		}
		return map[string]any{"refs": refs}, nil
	default:
		return nil, fmt.Errorf("field %s: relation value must be a list of {schema_id, entry_id} (got %T)", name, value)
	}
}

// encodeRelation {"refs":[...]} → [{schema_id, entry_id}]。
func encodeRelation(name string, value any) (any, error) {
	switch typed := value.(type) {
	case nil:
		return nil, nil
	case map[string]any:
		raw, ok := typed["refs"]
		if !ok {
			return typed, nil
		}
		list, ok := raw.([]any)
		if !ok {
			return nil, fmt.Errorf("field %s: refs must be an array", name)
		}
		refs := make([]any, 0, len(list))
		for i, item := range list {
			ref, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("field %s: refs[%d] must be an object with schema and id", name, i)
			}
			schemaRef, idRef, err := refKeys(name, i, ref)
			if err != nil {
				return nil, err
			}
			refs = append(refs, map[string]any{"schema_id": schemaRef, "entry_id": idRef})
		}
		return refs, nil
	case []any:
		return typed, nil
	default:
		return nil, fmt.Errorf("field %s: relation value must be {\"refs\": [...]} (got %T)", name, value)
	}
}

// refKeys 取一条引用的 (schema, id)，同时接受 {schema,id} 与 {schema_id,entry_id} 两种键名。
func refKeys(fieldName string, index int, ref map[string]any) (string, string, error) {
	schemaRef := firstNonEmptyStr(stringOf(ref["schema"]), stringOf(ref["schema_id"]))
	if schemaRef == "" {
		return "", "", fmt.Errorf("field %s: refs[%d].schema is required", fieldName, index)
	}
	idRef := firstNonEmptyStr(stringOf(ref["id"]), stringOf(ref["entry_id"]))
	if idRef == "" {
		return "", "", fmt.Errorf("field %s: refs[%d].id is required", fieldName, index)
	}
	return schemaRef, idRef, nil
}

// MergeValues 把 patch 覆盖到 remote 上（返回新 map，不改入参）。
//
// 合并语义（read-modify-write 的核心，R-6 的缓解手段）：
//   - patch 里出现的 key 一律**覆盖**（含显式 nil = 清空该字段）；
//   - remote 里 patch 未提及的 key **保留**（这是"无变更不写"与
//     "password 占位符不覆盖服务端值"成立的前提）。
func MergeValues(remote, patch map[string]any) map[string]any {
	out := make(map[string]any, len(remote)+len(patch))
	for k, v := range remote {
		out[k] = v
	}
	for k, v := range patch {
		out[k] = v
	}
	return out
}

// DropPasswordPlaceholders 从 patch 里剔除 password 占位符（"push 不覆盖"的落点）。
func DropPasswordPlaceholders(patch map[string]any, schema *api.Schema) map[string]any {
	out := make(map[string]any, len(patch))
	for name, value := range patch {
		field := fieldOf(schema, name)
		if field != nil && field.FieldType == "password" {
			if text, ok := value.(string); ok && (text == PasswordPlaceholder || text == "") {
				continue // 占位符 / 空值 → 不进 patch，服务端原值保留
			}
		}
		out[name] = value
	}
	return out
}

// fieldOf 在 schema 里按字段名查定义（schema 可为 nil）。
func fieldOf(schema *api.Schema, name string) *api.Field {
	if schema == nil {
		return nil
	}
	for i := range schema.Fields {
		if schema.Fields[i].Name == name {
			return &schema.Fields[i]
		}
	}
	return nil
}

// hasField schema 里是否有该字段。
func hasField(schema *api.Schema, name string) bool {
	return fieldOf(schema, name) != nil
}

// schemaSlug schema 的 slug（nil 安全，报错文案用）。
func schemaSlug(schema *api.Schema) string {
	if schema == nil {
		return "(none)"
	}
	return schema.Slug
}

// sortedKeys 有序返回 map 的键（确定性输出 / 报错顺序稳定）。
func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// stringOf 取值里的字符串（非字符串 → 空串）。
func stringOf(v any) string {
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

// firstNonEmptyStr 返回第一个非空串。
func firstNonEmptyStr(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
