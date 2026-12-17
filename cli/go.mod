// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

// 独立 Go module：Contful CLI（v1.9，arch §12.2 / §15.1 E4）。
//
// 依赖面（arch §14）：cobra（命令树）+ yaml.v3（schema / entry frontmatter）。
// 与 pkg/api 的关系用 replace 走仓库内相对路径（沿用 contful-enterprise/admin/go.mod:107
// 的既有惯例）：`cd cli && go build ./...` 在任意工作目录下都能解析。
//
// MCP 相关依赖（github.com/mark3labs/mcp-go）属 E5，本 module 暂不引入。
module github.com/contful/contful/cli

go 1.27.5

require (
	github.com/contful/contful/pkg/api v0.0.0
	github.com/google/uuid v1.6.0
	github.com/mark3labs/mcp-go v1.10.0
	github.com/spf13/cobra v1.10.1
	gopkg.in/yaml.v3 v3.0.1
)

require (
	github.com/google/jsonschema-go v0.4.2 // indirect
	github.com/inconshreveable/mousetrap v1.1.0 // indirect
	github.com/santhosh-tekuri/jsonschema/v6 v6.0.2 // indirect
	github.com/spf13/cast v1.7.1 // indirect
	github.com/spf13/pflag v1.0.9 // indirect
	github.com/yosida95/uritemplate/v3 v3.0.2 // indirect
	golang.org/x/text v0.14.0 // indirect
	golang.org/x/time v0.14.0 // indirect
)

replace github.com/contful/contful/pkg/api => ../pkg/api
