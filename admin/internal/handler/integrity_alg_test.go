// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package handler

import (
	"os"
	"strings"
	"testing"

	"github.com/contful/contful/admin/internal/service"
)

// 本文件是 v1.9.2 H1（国密 SM3 验签假阳性）的 handler 层守卫（不连 DB）。
//
// 背景：v1.9.1 把验签 alg 硬编码成 "HMAC-SHA256"。crypto_mode=sm 时写侧（GORM 回调）按
// 注入的 crypto.Hasher 算 HMAC-SM3，读侧按 SHA-256 复算 → 修好 A1（签名真的落库）之后，
// **合法行**被判 signature_invalid（v1.9.1 因为恒为空反而是 not_signed）。
//
// 这里钉两件事（真实 sm 往返在 service/integrity_audit_payload_test.go 里）：
//
//	① handler 不许再出现硬编码的 alg = "HMAC-SHA256"；
//	② alg 必须过 integrityAlg()（按 crypto_mode 选，且与写侧注入 Hasher 的条件对齐）。

// integrityHandlerSource 读取同包 handler/integrity.go 的源码
func integrityHandlerSource(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("integrity.go")
	if err != nil {
		t.Fatalf("读取 handler/integrity.go 失败: %v", err)
	}
	return string(b)
}

// TestIntegrityHandlerAlgNotHardcoded 验签 alg 不能写死（H1 的成因）。
func TestIntegrityHandlerAlgNotHardcoded(t *testing.T) {
	src := integrityHandlerSource(t)

	for _, gone := range []string{
		`alg = "HMAC-SHA256"`,
		`alg := "HMAC-SHA256"`,
	} {
		if strings.Contains(src, gone) {
			t.Errorf("handler/integrity.go 仍硬编码 %q —— sm 模式下合法行会被判 signature_invalid", gone)
		}
	}

	// Verify + BatchVerify 两个入口都要用 integrityAlg()
	if n := strings.Count(src, "alg := integrityAlg()"); n != 2 {
		t.Errorf("handler/integrity.go 里 `alg := integrityAlg()` 出现 %d 次，want 2（Verify + BatchVerify）", n)
	}
}

// TestIntegrityAlgDefaultsToSHA256 没有全局 crypto provider 时必须回退 HMAC-SHA256。
//
// 这个条件与 main.go 注入 audit.WithHasher 的条件严格对齐（`auditHasher != nil`
// ⇔ `config.GetCryptoProvider() != nil`）—— 写侧回退 SHA-256 时读侧也必须回退，
// 否则「Provider 不可用」这一档又会写读不一致。
func TestIntegrityAlgDefaultsToSHA256(t *testing.T) {
	// 单测里没有加载过 config（globalConfig / globalCryptoProvider 都是 nil）
	if got := integrityAlg(); got != service.AlgHMACSHA256 {
		t.Errorf("integrityAlg() = %q, want %q（默认回退）", got, service.AlgHMACSHA256)
	}
}

// TestIntegrityHandlerWiresAlgorithmIntoService 算法必须真的传进 NewIntegrityService。
func TestIntegrityHandlerWiresAlgorithmIntoService(t *testing.T) {
	src := integrityHandlerSource(t)

	if n := strings.Count(src, "service.NewIntegrityService(siteID, signingKey, alg)"); n != 2 {
		t.Errorf("NewIntegrityService 调用点 = %d, want 2（Verify + BatchVerify），且必须传 alg", n)
	}
}
