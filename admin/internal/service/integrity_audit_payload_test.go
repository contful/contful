// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package service

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/contful/contful/admin/internal/audit"
	"github.com/contful/contful/admin/internal/crypto"
	"github.com/contful/contful/admin/internal/model"
)

// 本文件是 v1.9.2 A1（对齐「写侧加签」与「读侧验签」口径）的**跨包一致性门禁**（不连 DB）。
//
// 背景：v1.9.1 之前写读两边各写一份实现，三处同时不一致（全被「回调恒提前 return、
// data_signature 恒为空」掩盖着）：
//
//	① payload 形态：写侧 "action=…&level=…"（k=v& 拼接），读侧 JSON map；
//	② payload 字段集：写侧无 id / resource_type / details / ip_address；
//	③ HMAC key：写侧把 config 里的 **hex 字符串**当 key，读侧用 hex 解码后的 32 字节原像；
//	④ 签名覆盖的 id / created_time：回调时还是零值（靠 DB default 生成），落库后对不上。
//
// 四条任何一条没对齐，/integrity/verify?entity=audit_log 都会对**合法行**报
// valid=false / signature_invalid（假阳性）。所以这里的用例就是「签一次 → 验一次」的闭环。

// auditTestKeyHex 与 config 中心同形态的签名密钥：64 个 hex 字符 → 32 字节原像
func auditTestKeyHex() string { return strings.Repeat("ab", 32) }

// auditTestRow 一条「真实调用方会落库」形态的审计行（id/created_time 已就位）
func auditTestRow() *model.AuditLog {
	siteID := uuid.MustParse("00000000-0000-0000-0000-0000000000a1")
	userID := uuid.MustParse("00000000-0000-0000-0000-0000000000a2")
	resourceID := uuid.MustParse("00000000-0000-0000-0000-0000000000a3")

	return &model.AuditLog{
		ID:           uuid.MustParse("00000000-0000-0000-0000-0000000000a0"),
		SiteID:       &siteID,
		UserID:       &userID,
		ResourceID:   &resourceID,
		Action:       "entry.publish",
		ResourceType: "entry",
		Level:        model.AuditLevelInfo,
		Category:     model.AuditTypeContent,
		Details:      ";actor=token:ci",
		IPAddress:    "10.0.0.1",
		CreatedTime:  time.Date(2026, 12, 18, 2, 0, 0, 123456000, time.UTC),
	}
}

// TestAuditWriteAndVerifyUseSamePayload 写侧与读侧的 payload 必须逐字节相同（唯一事实源）。
//
// 写侧 = audit.CanonicalAuditPayload（GORM BeforeCreate 回调加签用）
// 读侧 = IntegrityService.buildAuditCanonicalPayload（/integrity/verify?entity=audit_log 用）
func TestAuditWriteAndVerifyUseSamePayload(t *testing.T) {
	svc := &IntegrityService{}

	write := audit.CanonicalAuditPayload(auditTestRow())
	read := svc.buildAuditCanonicalPayload(auditTestRow())

	if write != read {
		t.Fatalf("写侧与验签用的 payload 不一致（口径又漂了）:\n  write=%s\n  read =%s", write, read)
	}

	// buildAuditCanonicalPayload 必须是委托，不是第四份实现
	src := integrityServiceSource(t)
	body, ok := integrityServiceMethodBody(src, "buildAuditCanonicalPayload")
	if !ok {
		t.Fatal("未找到 buildAuditCanonicalPayload")
	}
	if !strings.Contains(body, "audit.CanonicalAuditPayload(") {
		t.Error("buildAuditCanonicalPayload 必须委托给 audit.CanonicalAuditPayload（唯一事实源）")
	}
	if strings.Contains(body, "json.Marshal(") {
		t.Error("buildAuditCanonicalPayload 不得再自己 json.Marshal 一份 payload（A1 的成因）")
	}
}

// TestBuildAuditCanonicalPayloadGolden 验签 payload 的**逐字节 golden**（与 audit 包同源一份）。
//
// 这份输出就是 v1.9.1 的既有口径 —— 改它等于改所有历史签名与验签结论，必须是有意变更。
func TestBuildAuditCanonicalPayloadGolden(t *testing.T) {
	svc := &IntegrityService{}

	want := `{"action":"entry.publish","category":"content","created_time":"2026-12-18T02:00:00Z",` +
		`"details":"d","id":"00000000-0000-0000-0000-000000000001","ip_address":"1.2.3.4",` +
		`"level":"warn","resource_id":"00000000-0000-0000-0000-000000000004",` +
		`"resource_type":"entry","site_id":"00000000-0000-0000-0000-000000000002",` +
		`"user_id":"00000000-0000-0000-0000-000000000003"}`

	siteID := uuid.MustParse("00000000-0000-0000-0000-000000000002")
	userID := uuid.MustParse("00000000-0000-0000-0000-000000000003")
	resourceID := uuid.MustParse("00000000-0000-0000-0000-000000000004")

	log := &model.AuditLog{
		ID:           uuid.MustParse("00000000-0000-0000-0000-000000000001"),
		SiteID:       &siteID,
		UserID:       &userID,
		ResourceID:   &resourceID,
		Action:       "entry.publish",
		ResourceType: "entry",
		Level:        model.AuditLevelWarn,
		Category:     model.AuditTypeContent,
		Details:      "d",
		IPAddress:    "1.2.3.4",
		CreatedTime:  time.Date(2026, 12, 18, 2, 0, 0, 0, time.UTC),
	}

	if got := svc.buildAuditCanonicalPayload(log); got != want {
		t.Errorf("buildAuditCanonicalPayload =\n  %s\nwant\n  %s", got, want)
	}
}

// TestAuditSignThenVerifyRoundTrip 「签一次 → 验一次」闭环（A1 的核心验收）。
//
// 写侧用 audit.SignAuditRow（回调用的同一实现 + 同一把钥匙），读侧用 VerifyAuditLog。
// 任何一处口径不一致都会让 valid 变成 false / reason=signature_invalid。
func TestAuditSignThenVerifyRoundTrip(t *testing.T) {
	svc, err := NewIntegrityService(uuid.New(), auditTestKeyHex(), "HMAC-SHA256")
	if err != nil {
		t.Fatalf("NewIntegrityService 失败: %v", err)
	}

	log := auditTestRow()
	log.DataSignature = audit.SignAuditRow(log, auditTestKeyHex(), nil)

	vr, err := svc.VerifyAuditLog(log)
	if err != nil {
		t.Fatalf("VerifyAuditLog 返回错误: %v", err)
	}
	if vr.Valid == nil {
		t.Fatalf("valid = nil（reason=%q）—— 被当成「未签名」，说明签名没落上", vr.Reason)
	}
	if !*vr.Valid {
		t.Fatalf("valid = false, reason = %q —— 写侧与验签口径仍不一致", vr.Reason)
	}
}

// TestAuditVerifyDetectsTamper 闭环的另一半：改一个被签名覆盖的字段 → 必须验不过。
func TestAuditVerifyDetectsTamper(t *testing.T) {
	svc, err := NewIntegrityService(uuid.New(), auditTestKeyHex(), "HMAC-SHA256")
	if err != nil {
		t.Fatalf("NewIntegrityService 失败: %v", err)
	}

	log := auditTestRow()
	log.DataSignature = audit.SignAuditRow(log, auditTestKeyHex(), nil)

	log.Details = ";actor=token:someone-else" // 篡改

	vr, err := svc.VerifyAuditLog(log)
	if err != nil {
		t.Fatalf("VerifyAuditLog 返回错误: %v", err)
	}
	if vr.Valid == nil || *vr.Valid {
		t.Fatalf("篡改后仍验过：valid=%v reason=%q", vr.Valid, vr.Reason)
	}
	if vr.Reason != "signature_invalid" {
		t.Errorf("reason = %q, want signature_invalid", vr.Reason)
	}
}

// TestAuditVerifyUnsignedRowIsNotSigned 未签名（历史行 data_signature=”）→ valid=null / not_signed。
//
// 历史行不回填（审计表有防篡改 BEFORE UPDATE 触发器），所以「老行永远 not_signed」是预期行为。
func TestAuditVerifyUnsignedRowIsNotSigned(t *testing.T) {
	svc, err := NewIntegrityService(uuid.New(), auditTestKeyHex(), "HMAC-SHA256")
	if err != nil {
		t.Fatalf("NewIntegrityService 失败: %v", err)
	}

	log := auditTestRow() // DataSignature 为空

	vr, err := svc.VerifyAuditLog(log)
	if err != nil {
		t.Fatalf("VerifyAuditLog 返回错误: %v", err)
	}
	if vr.Valid != nil {
		t.Errorf("valid = %v, want nil（未签名）", *vr.Valid)
	}
	if vr.Reason != "not_signed" {
		t.Errorf("reason = %q, want not_signed", vr.Reason)
	}
}

// TestAuditSignThenVerifyRoundTripSM3 H1：crypto_mode=sm 下写侧 HMAC-SM3、读侧也必须 SM3。
//
// v1.9.1 因为 data_signature 恒为空，sm 模式下是 not_signed（不假阳性）；v1.9.2 修好 A1
// 之后新行有签名了，读侧若还固定 SHA-256，**合法行**会被判 signature_invalid。
func TestAuditSignThenVerifyRoundTripSM3(t *testing.T) {
	svc, err := NewIntegrityService(uuid.New(), auditTestKeyHex(), AlgHMACSM3)
	if err != nil {
		t.Fatalf("NewIntegrityService 失败: %v", err)
	}

	log := auditTestRow()
	// 写侧（GORM 回调）拿到的 Hasher 在 sm 模式下就是 SM3；这里用同一个 crypto.SM3Hasher
	sm3Sig := audit.SignAuditRow(log, auditTestKeyHex(), &crypto.SM3Hasher{})
	log.DataSignature = sm3Sig

	vr, err := svc.VerifyAuditLog(log)
	if err != nil {
		t.Fatalf("VerifyAuditLog 返回错误: %v", err)
	}
	if vr.Valid == nil {
		t.Fatalf("valid = nil（reason=%q）—— sm 模式下被当成未签名", vr.Reason)
	}
	if !*vr.Valid {
		t.Fatalf("valid = false, reason = %q —— 读侧哈希器没跟着 crypto_mode 走（H1 未修好）", vr.Reason)
	}
	if vr.Alg != AlgHMACSM3 {
		t.Errorf("result.alg = %q, want %q", vr.Alg, AlgHMACSM3)
	}

	// 反证：SM3 签名与 SHA-256 签名必须不同（否则这条用例是空的）
	shaSig := audit.SignAuditRow(log, auditTestKeyHex(), nil)
	if sm3Sig == shaSig {
		t.Error("SM3 与 SHA-256 签名相同 —— 测试构造有问题（Hasher 没生效？）")
	}

	// 交叉：把 SM3 签名丢给 SHA-256 的 service，必须验不过（确认判定真的在用哈希器）
	rsaSvc, err := NewIntegrityService(uuid.New(), auditTestKeyHex(), AlgHMACSHA256)
	if err != nil {
		t.Fatalf("NewIntegrityService 失败: %v", err)
	}
	if vr2, _ := rsaSvc.VerifyAuditLog(log); vr2.Valid == nil || *vr2.Valid {
		t.Errorf("SM3 签名不该被 SHA-256 的 service 验过：valid=%v reason=%q", vr2.Valid, vr2.Reason)
	}
}

// TestNewIntegrityServiceHasherFromAlg 算法名 → 哈希器的映射（H1 的判定点）。
func TestNewIntegrityServiceHasherFromAlg(t *testing.T) {
	keyHex := auditTestKeyHex()

	sm, err := NewIntegrityService(uuid.New(), keyHex, AlgHMACSM3)
	if err != nil {
		t.Fatalf("NewIntegrityService(sm) 失败: %v", err)
	}
	if _, ok := sm.hasher.(*crypto.SM3Hasher); !ok {
		t.Errorf("alg=HMAC-SM3 应注入 *crypto.SM3Hasher，实际 %T", sm.hasher)
	}

	// rsa 路径：hasher 必须为 nil → 走标准库 SHA-256（与 v1.9.1 逐字节一致）
	for _, alg := range []string{AlgHMACSHA256, "", "HMAC-SHA256"} {
		rsa, err := NewIntegrityService(uuid.New(), keyHex, alg)
		if err != nil {
			t.Fatalf("NewIntegrityService(%q) 失败: %v", alg, err)
		}
		if rsa.hasher != nil {
			t.Errorf("alg=%q 时 hasher 应为 nil（回退 SHA-256），实际 %T", alg, rsa.hasher)
		}
	}

	// 签名密钥为空（功能关闭）时 hasher 也要跟着 alg 走（不影响 not_enabled 分支，但保持自洽）
	off, err := NewIntegrityService(uuid.New(), "", AlgHMACSM3)
	if err != nil {
		t.Fatalf("NewIntegrityService(空密钥) 失败: %v", err)
	}
	if off.IsEnabled() {
		t.Error("空密钥不应 IsEnabled")
	}
	if _, ok := off.hasher.(*crypto.SM3Hasher); !ok {
		t.Errorf("空密钥分支的 hasher = %T, want *crypto.SM3Hasher", off.hasher)
	}
}

// TestIntegrityAlgForCryptoMode crypto_mode → 验签算法名。
func TestIntegrityAlgForCryptoMode(t *testing.T) {
	cases := []struct {
		mode string
		want string
	}{
		{crypto.ModeSM, AlgHMACSM3},
		{crypto.ModeRSA, AlgHMACSHA256},
		{"", AlgHMACSHA256},        // 未配置 → 默认
		{"garbage", AlgHMACSHA256}, // 未知 → 默认（不 panic、不放宽）
	}

	for _, tc := range cases {
		if got := IntegrityAlgForCryptoMode(tc.mode); got != tc.want {
			t.Errorf("IntegrityAlgForCryptoMode(%q) = %q, want %q", tc.mode, got, tc.want)
		}
	}
}

// TestHmacNilHasherEqualsSHA256Hasher rsa 模式「逐字节不变」的硬证据。
//
// v1.9.1 的 VerifyAuditLog 是 hmac.New(sha256.New, key) 手写；现在走 s.hasher =
// nil 的 hmac()。两者必须完全一样，否则所有既有（rsa 模式）审计签名会验不过。
func TestHmacNilHasherEqualsSHA256Hasher(t *testing.T) {
	key := []byte(strings.Repeat("ab", 32))
	payload := []byte(audit.CanonicalAuditPayload(auditTestRow()))

	svcNil := &IntegrityService{signingKey: key}
	svcSHA := &IntegrityService{signingKey: key, hasher: &crypto.SHA256Hasher{}}

	got := hex.EncodeToString(svcNil.hmac(payload))

	// v1.9.1 的写法（原样复刻）
	mac := hmac.New(sha256.New, key)
	mac.Write(payload)
	want := hex.EncodeToString(mac.Sum(nil))

	if got != want {
		t.Errorf("hasher=nil 的 hmac =\n  %s\nwant（v1.9.1 手写版）\n  %s", got, want)
	}
	if withSHA := hex.EncodeToString(svcSHA.hmac(payload)); withSHA != want {
		t.Errorf("crypto.SHA256Hasher 的 hmac =\n  %s\nwant\n  %s", withSHA, want)
	}
}

// TestAuditPayloadIgnoresNodeTimezone M2：同一个瞬间在不同 TZ 下必须算出同一个 payload。
//
// v1.9.2 之前 created_time 直接进 json.Marshal（RFC3339Nano 带偏移）——写侧在 UTC+8 的 pod、
// /integrity/verify 打到 UTC 的 pod 就会算出两个不同的串 → 合法行 signature_invalid。
func TestAuditPayloadIgnoresNodeTimezone(t *testing.T) {
	instant := time.Date(2026, 12, 18, 2, 0, 0, 123456000, time.UTC)
	shanghai := time.FixedZone("CST", 8*3600)
	newYork := time.FixedZone("EST", -5*3600)

	payloads := make([]string, 0, 3)
	for _, loc := range []*time.Location{time.UTC, shanghai, newYork} {
		log := auditTestRow()
		log.CreatedTime = instant.In(loc)
		payloads = append(payloads, audit.CanonicalAuditPayload(log))
	}

	for i := 1; i < len(payloads); i++ {
		if payloads[i] != payloads[0] {
			t.Errorf("不同 TZ 的 payload 不一致:\n  %s\n  %s", payloads[0], payloads[i])
		}
	}
	if !strings.Contains(payloads[0], `"created_time":"2026-12-18T02:00:00.123456Z"`) {
		t.Errorf("created_time 应是 UTC 的 RFC3339Nano（…Z），实际 payload = %s", payloads[0])
	}
}

// TestAuditVerifyAcrossTimezones 跨时区闭环：UTC+8 写入的签名，UTC 节点也能验过。
func TestAuditVerifyAcrossTimezones(t *testing.T) {
	svc, err := NewIntegrityService(uuid.New(), auditTestKeyHex(), AlgHMACSHA256)
	if err != nil {
		t.Fatalf("NewIntegrityService 失败: %v", err)
	}

	shanghai := time.FixedZone("CST", 8*3600)
	writeSide := auditTestRow()
	writeSide.CreatedTime = writeSide.CreatedTime.In(shanghai) // 东八区写入
	writeSide.DataSignature = audit.SignAuditRow(writeSide, auditTestKeyHex(), nil)

	readSide := auditTestRow()
	readSide.CreatedTime = readSide.CreatedTime.In(time.UTC) // UTC 节点验签
	readSide.DataSignature = writeSide.DataSignature

	vr, err := svc.VerifyAuditLog(readSide)
	if err != nil {
		t.Fatalf("VerifyAuditLog 返回错误: %v", err)
	}
	if vr.Valid == nil || !*vr.Valid {
		t.Fatalf("跨时区验签失败（M2 未修好）：valid=%v reason=%q", vr.Valid, vr.Reason)
	}
}

// TestAuditVerifyWrongKeyFails 换一把钥匙必验不过（确认 round-trip 不是「恒真」）。
func TestAuditVerifyWrongKeyFails(t *testing.T) {
	svc, err := NewIntegrityService(uuid.New(), strings.Repeat("cd", 32), "HMAC-SHA256")
	if err != nil {
		t.Fatalf("NewIntegrityService 失败: %v", err)
	}

	log := auditTestRow()
	log.DataSignature = audit.SignAuditRow(log, auditTestKeyHex(), nil)

	vr, err := svc.VerifyAuditLog(log)
	if err != nil {
		t.Fatalf("VerifyAuditLog 返回错误: %v", err)
	}
	if vr.Valid == nil || *vr.Valid {
		t.Fatalf("用错钥匙却验过了：valid=%v reason=%q", vr.Valid, vr.Reason)
	}
}

// integrityServiceSource 读取同包 service/integrity.go 的源码
func integrityServiceSource(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("integrity.go")
	if err != nil {
		t.Fatalf("读取 service/integrity.go 失败: %v", err)
	}
	return string(b)
}

// integrityServiceMethodBody 切出某个 (s *IntegrityService) 方法的源码段
func integrityServiceMethodBody(src, method string) (string, bool) {
	sig := "func (s *IntegrityService) " + method + "("
	i := strings.Index(src, sig)
	if i < 0 {
		return "", false
	}
	rest := src[i:]
	if j := strings.Index(rest[len(sig):], "\nfunc "); j >= 0 {
		return rest[:len(sig)+j], true
	}
	return rest, true
}
