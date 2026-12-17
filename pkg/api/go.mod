// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

// 独立 Go module：Contful 共享 HTTP 客户端（v1.9，arch §12.2 / T07）。
//
// 硬约束（arch F35）：本 module **不得** import github.com/contful/contful/admin/... 或
// github.com/contful/contful/openapi/... —— 那两个 module 的契约类型都在 internal/ 下，
// Go 的 internal 可见性规则在编译期就禁止了这种依赖，因此 DTO 必须自带（见 types.go）。
//
// 零第三方依赖：只用标准库（net/http / encoding/json / mime/multipart），
// 这样 CLI（E4）通过 replace 引用时不会把依赖面传染过去。
module github.com/contful/contful/pkg/api

go 1.27.5
