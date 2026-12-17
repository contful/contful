// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package graphql

import (
	"github.com/graphql-go/graphql"
)

// AssetType 文件资源类型（media 字段的返回形态）。
//
// v1.8.0 变更（D4 / 评审 F11）：**全字段可空**（原 id / url / filename 是 NonNull）。
// 理由：populate / media 类字段一律可空，不能把"数据缺失"变成"整个查询报错" ——
// 此前只要有 media 数据，`Cannot return null for non-nullable field Asset.url`
// 就会打挂整条查询（与 RelationRefType 的处理同源，共享知识第 22 条）。
//
// resolver 侧的对等保证（resolvers.go 的 case "media"）：
// 解析到完整 asset 时**返回完整对象**（url / filename 必有值）；
// asset 已被删 / 跨站 / 软删 → **整个字段返回 null**，绝不返回半残对象。
//
// 字段语义：`filename` = asset.original_name（原始文件名），`name` = asset.name（资源名），
// `thumbnail` = asset.thumbnail_url，`duration` 单位秒（仅音视频有值）。
var AssetType = graphql.NewObject(graphql.ObjectConfig{
	Name: "Asset",
	Fields: graphql.Fields{
		"id":        &graphql.Field{Type: graphql.ID},     // ← 去 NonNull（契约放宽）
		"url":       &graphql.Field{Type: graphql.String}, // ← 去 NonNull（F11 修复点）
		"filename":  &graphql.Field{Type: graphql.String}, // ← 去 NonNull（F11 修复点）
		"name":      &graphql.Field{Type: graphql.String}, // 新增（asset.name）
		"mimeType":  &graphql.Field{Type: graphql.String},
		"size":      &graphql.Field{Type: graphql.Int},
		"width":     &graphql.Field{Type: graphql.Int},
		"height":    &graphql.Field{Type: graphql.Int},
		"duration":  &graphql.Field{Type: graphql.Float},  // 新增（音视频时长，秒）
		"thumbnail": &graphql.Field{Type: graphql.String}, // 新增（thumbnail_url）
		"alt":       &graphql.Field{Type: graphql.String}, // 新增
		"title":     &graphql.Field{Type: graphql.String}, // 新增
	},
})

// RelationRefType relation 字段的引用摘要（Q3：摘要而非完整嵌套；完整嵌套排 v1.7.1）。
//
// 全字段**可空**（不加 NewNonNull）：拿不到就 null / []，绝不用 NonNull 把"数据缺失"
// 变成"整个查询报错"（与 media 的 D4 规矩同源，共享知识第 9 条）。
//
// ⚠️ 字段名 `schemaSlug` 的值是**内容模型 slug**（U3 定稿：refs 载荷里的 `schema` 是 UUID，
// 与 schema slug 同名不同义，因此字段名显式带 Slug 消除歧义）；REST 侧对应 `schema_slug`。
// 类型此前是 String（relation_id 时代恒为 null）→ v1.7.0 改为 [RelationRef]（breaking，
// 见 CHANGELOG 的 Changed 与迁移示例）。
var RelationRefType = graphql.NewObject(graphql.ObjectConfig{
	Name: "RelationRef",
	Fields: graphql.Fields{
		"id":         &graphql.Field{Type: graphql.ID},
		"schemaSlug": &graphql.Field{Type: graphql.String},
		"title":      &graphql.Field{Type: graphql.String},
		"slug":       &graphql.Field{Type: graphql.String},
	},
})

// SiteType 站点信息类型
var SiteType = graphql.NewObject(graphql.ObjectConfig{
	Name: "Site",
	Fields: graphql.Fields{
		"id":      &graphql.Field{Type: graphql.NewNonNull(graphql.ID)},
		"name":    &graphql.Field{Type: graphql.NewNonNull(graphql.String)},
		"slug":    &graphql.Field{Type: graphql.NewNonNull(graphql.String)},
		"locales": &graphql.Field{Type: graphql.NewList(graphql.String)},
	},
})

// PageInfoType Relay 分页信息
var PageInfoType = graphql.NewObject(graphql.ObjectConfig{
	Name: "PageInfo",
	Fields: graphql.Fields{
		"hasNextPage":     &graphql.Field{Type: graphql.NewNonNull(graphql.Boolean)},
		"hasPreviousPage": &graphql.Field{Type: graphql.NewNonNull(graphql.Boolean)},
		"startCursor":     &graphql.Field{Type: graphql.String},
		"endCursor":       &graphql.Field{Type: graphql.String},
		"totalCount":      &graphql.Field{Type: graphql.Int},
	},
})

// ContentSchemaInfoType 内容模型信息（用于 _schemas 查询）
var ContentSchemaInfoType = graphql.NewObject(graphql.ObjectConfig{
	Name: "ContentSchemaInfo",
	Fields: graphql.Fields{
		"id":          &graphql.Field{Type: graphql.NewNonNull(graphql.ID)},
		"name":        &graphql.Field{Type: graphql.NewNonNull(graphql.String)},
		"slug":        &graphql.Field{Type: graphql.NewNonNull(graphql.String)},
		"description": &graphql.Field{Type: graphql.String},
	},
})
