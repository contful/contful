// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package audit

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"

	"github.com/contful/contful/admin/internal/model"
)

// 本文件是 v1.9.2 A1（contful_audit_logs.data_signature 恒为空）的门禁（不连 DB）。
//
// 根因：GORM 的 processor.Execute 在跑 callback 之前先 stmt.Parse(stmt.Model)，而
// Statement.Parse 的最后一步是 `stmt.Table = stmt.Schema.Table`（= model 的 TableName()）。
// 所以 create 时 scope.Statement.Table 的实际值是 **"contful_audit_logs"**；
// v1.9.2 之前回调里比的是逻辑名 "audit_logs" → 永远提前 return → 签名恒为空。
//
// 这里钉三件事：
//
//	① shouldSignAudit 认的是**真实表名**，且与 model.AuditLog.TableName() 同源（不硬编码）；
//	② businessEntityOf 把真实表名映射回**逻辑 entity 名**（"system_users" / "schemas"）——
//	   修表名判定不能顺手把 /integrity/verify 的 entity 名改掉；
//	③ 真的调用 signBeforeCreate：命中表名 → SetColumn("data_signature") 被调到且值 = HMAC，
//	   命中不到 → 一个字都不写。靠手搓 *gorm.DB / *gorm.Statement（不连 DB）走真实回调。

// newSignTestDB 手搓一个能跑签名回调的 *gorm.DB（DryRun，无连接）。
//
// 只填签名回调真正会碰的字段：Schema（SetColumn 靠它查字段）、ReflectValue（cast 成入参类型
// 取 ID/payload，也是 SetColumn 的写入目标）、Dest、Context。DB 必须指回 statement（AddError）。
func newSignTestDB(t *testing.T, table string, dest interface{}, ctx context.Context) *gorm.DB {
	t.Helper()

	parsed, err := schema.Parse(dest, &sync.Map{}, schema.NamingStrategy{})
	if err != nil {
		t.Fatalf("schema.Parse(%T) 失败: %v", dest, err)
	}

	stmt := &gorm.Statement{
		Table:        table,
		Schema:       parsed,
		Dest:         dest,
		ReflectValue: reflect.ValueOf(dest).Elem(),
		Context:      ctx,
	}

	db := &gorm.DB{Config: &gorm.Config{DryRun: true}, Statement: stmt}
	stmt.DB = db
	return db
}

// TestShouldSignAuditUsesRealTableName 表名判定必须认真实表名（根因守卫）。
func TestShouldSignAuditUsesRealTableName(t *testing.T) {
	real := model.AuditLog{}.TableName()

	if real != "contful_audit_logs" {
		t.Fatalf("model.AuditLog.TableName() = %q，与预期不符（表名唯一事实源变了？）", real)
	}
	if !shouldSignAudit(real) {
		t.Errorf("shouldSignAudit(%q) = false，应为 true（否则 data_signature 会重新恒为空）", real)
	}

	// 逻辑名（v1.9.1 之前写死的那个）必须**不**命中 —— 它就是根因
	for _, table := range []string{"audit_logs", "contful_audit_log", "audit", "", "contful_assets"} {
		if shouldSignAudit(table) {
			t.Errorf("shouldSignAudit(%q) = true，应为 false（未知表必须 early return）", table)
		}
	}
}

// TestBusinessEntityOfMapsRealTableNameToLogicalEntity 业务签名表的映射（同样恒不命中的根因守卫）。
//
// 关键：返回的是逻辑 entity 名（"system_users" / "schemas"），不是真实表名 ——
// DataSigner.Sign 的第一参与 /integrity/verify?entity= 共用这一份。
func TestBusinessEntityOfMapsRealTableNameToLogicalEntity(t *testing.T) {
	cases := []struct {
		table      string
		wantEntity string
		wantOK     bool
	}{
		{model.SystemUser{}.TableName(), EntitySystemUsers, true},
		{model.ContentSchema{}.TableName(), EntitySchemas, true},
		// v1.9.1 之前写死的逻辑名：必须落空（否则就是没修）
		{"system_users", "", false},
		{"schemas", "", false},
		{model.AuditLog{}.TableName(), "", false},
		{"contful_assets", "", false},
		{"", "", false},
	}

	for _, tc := range cases {
		entity, ok := businessEntityOf(tc.table)
		if ok != tc.wantOK || entity != tc.wantEntity {
			t.Errorf("businessEntityOf(%q) = (%q, %v), want (%q, %v)",
				tc.table, entity, ok, tc.wantEntity, tc.wantOK)
		}
	}

	// entity 名是 /integrity/verify 的对外契约，不能被表名修复带跑
	if EntitySystemUsers != "system_users" || EntitySchemas != "schemas" {
		t.Errorf("entity 常量被改：%q / %q（对外契约，不许动）", EntitySystemUsers, EntitySchemas)
	}
}

// TestSignBeforeCreateSignsAuditRow 真跑 signBeforeCreate：表名命中 → data_signature 被写入 HMAC。
func TestSignBeforeCreateSignsAuditRow(t *testing.T) {
	const signingKey = "v1.9.2-signing-key"

	created := time.Date(2026, 12, 18, 10, 30, 0, 0, time.UTC)
	siteID := uuid.New()
	userID := uuid.New()

	log := model.AuditLog{
		ID:          uuid.New(),
		SiteID:      &siteID,
		UserID:      &userID,
		Action:      "asset.delete",
		Level:       model.AuditLevelInfo,
		Category:    model.AuditTypeMedia,
		CreatedTime: created,
	}

	ctx := WithSigningKey(context.Background(), signingKey)
	db := newSignTestDB(t, model.AuditLog{}.TableName(), &log, ctx)

	signBeforeCreate(db)

	if db.Error != nil {
		t.Fatalf("signBeforeCreate 产生错误: %v", db.Error)
	}

	// 期望值 = HMAC-SHA256(signingKey, CanonicalAuditPayload)
	mac := hmac.New(sha256.New, []byte(signingKey))
	mac.Write([]byte(CanonicalAuditPayload(&log)))
	want := hex.EncodeToString(mac.Sum(nil))

	if log.DataSignature != want {
		t.Errorf("data_signature = %q, want %q（SetColumn 没被调到，或 payload 变了）", log.DataSignature, want)
	}
	if log.DataSignature == "" {
		t.Fatal("data_signature 仍为空 —— A1 没修好（表名判定还是没命中）")
	}
	if len(log.DataSignature) != 64 {
		t.Errorf("data_signature 长度 = %d, want 64（HMAC-SHA256 hex）", len(log.DataSignature))
	}
}

// TestSignBeforeCreateFillsIdentityBeforeSigning 签名覆盖 id / created_time → 加签前必须补值。
//
// 这两列靠 DB 默认值（gen_random_uuid() / now()），回调执行时还是零值。不补的话签名算的是
// 「全零 uuid + 零值时间」，落库后对不上，/integrity/verify 必然 signature_invalid。
func TestSignBeforeCreateFillsIdentityBeforeSigning(t *testing.T) {
	const signingKey = "v1.9.2-signing-key"

	// 故意不填 ID / CreatedTime（= 真实调用方的样子：audit service 只填业务字段）
	log := model.AuditLog{
		Action:   "asset.delete",
		Level:    model.AuditLevelInfo,
		Category: model.AuditTypeMedia,
	}

	db := newSignTestDB(t, model.AuditLog{}.TableName(), &log, WithSigningKey(context.Background(), signingKey))

	before := time.Now().Add(-time.Minute)
	signBeforeCreate(db)
	after := time.Now().Add(time.Minute)

	if db.Error != nil {
		t.Fatalf("signBeforeCreate 产生错误: %v", db.Error)
	}

	if log.ID == uuid.Nil {
		t.Fatal("id 仍为 uuid.Nil —— 签名会覆盖全零 uuid，落库后验签必挂")
	}
	if log.CreatedTime.IsZero() {
		t.Fatal("created_time 仍为零值 —— 签名会覆盖 0001-01-01，落库后验签必挂")
	}
	if log.CreatedTime.Before(before) || log.CreatedTime.After(after) {
		t.Errorf("created_time = %v，不在 [%v, %v] 区间内", log.CreatedTime, before, after)
	}
	// 精度必须是微秒（timestamptz 的存储精度）；留着纳秒会让 json.Marshal 的
	// RFC3339Nano 串与回读值不一致 → 验签失败
	if log.CreatedTime.Nanosecond()%int(time.Microsecond) != 0 {
		t.Errorf("created_time 未截到微秒：%v（纳秒位 %d）", log.CreatedTime, log.CreatedTime.Nanosecond())
	}
	// 时区固定 UTC：payload 里 created_time 也统一 .UTC()（v1.9.2 M2），
	// 跨时区节点不再影响签名（历史上要求与 pgx 回读的 time.Local 对齐，现已解耦）
	if log.CreatedTime.Location() != time.UTC {
		t.Errorf("created_time 的 Location = %v, want time.UTC", log.CreatedTime.Location())
	}

	// 签名必须正好覆盖**补完之后**的那一行
	mac := hmac.New(sha256.New, []byte(signingKey))
	mac.Write([]byte(CanonicalAuditPayload(&log)))
	if want := hex.EncodeToString(mac.Sum(nil)); log.DataSignature != want {
		t.Errorf("data_signature = %q, want %q（签名没覆盖补完 id/created_time 的行）", log.DataSignature, want)
	}
}

// TestSignBeforeCreateUsesDecodedHexKey 密钥形态必须与读侧一致：hex 解码后的 32 字节原像。
//
// config 中心存的是 hex，service.NewIntegrityService 按 hex 解码取 32 字节做 HMAC。
// v1.9.1 的写侧直接拿 hex 字符串当 key（64 字节）—— 两把钥匙不同，验签必挂。
func TestSignBeforeCreateUsesDecodedHexKey(t *testing.T) {
	keyHex := strings.Repeat("ab", 32) // 64 个 hex 字符 → 32 字节原像
	decoded, err := hex.DecodeString(keyHex)
	if err != nil {
		t.Fatalf("测试用 hex 密钥构造失败: %v", err)
	}

	log := model.AuditLog{
		ID:          uuid.New(),
		Action:      "asset.delete",
		Level:       model.AuditLevelInfo,
		Category:    model.AuditTypeMedia,
		CreatedTime: time.Date(2026, 12, 18, 10, 30, 0, 0, time.UTC),
	}

	db := newSignTestDB(t, model.AuditLog{}.TableName(), &log, WithSigningKey(context.Background(), keyHex))
	signBeforeCreate(db)
	if db.Error != nil {
		t.Fatalf("signBeforeCreate 产生错误: %v", db.Error)
	}

	payload := CanonicalAuditPayload(&log)

	wantMac := hmac.New(sha256.New, decoded)
	wantMac.Write([]byte(payload))
	want := hex.EncodeToString(wantMac.Sum(nil))

	if log.DataSignature != want {
		t.Errorf("data_signature = %q, want %q（写入侧必须用 hex 解码后的 32 字节原像做 HMAC key）",
			log.DataSignature, want)
	}

	// 反证：拿 hex 字符串字面量当 key 会得到另一个值（v1.9.1 的写法）
	oldMac := hmac.New(sha256.New, []byte(keyHex))
	oldMac.Write([]byte(payload))
	if log.DataSignature == hex.EncodeToString(oldMac.Sum(nil)) {
		t.Error("data_signature 仍是「hex 字符串当 key」的旧口径 —— 与 VerifyAuditLog 解不出来")
	}
}

// TestAuditSigningKeyBytesDecodesOnlyValid32ByteHex 密钥还原规则：只认合法 32 字节 hex，否则回退原文。
func TestAuditSigningKeyBytesDecodesOnlyValid32ByteHex(t *testing.T) {
	full := strings.Repeat("cd", 32)

	cases := []struct {
		name string
		key  string
		want []byte
	}{
		{"合法 32 字节 hex → 解码", full, mustHexDecode(t, full)},
		{"长度不足的 hex → 回退原文", strings.Repeat("cd", 16), []byte(strings.Repeat("cd", 16))},
		{"非 hex → 回退原文", "not-a-hex-key", []byte("not-a-hex-key")},
		{"空串 → 空", "", []byte{}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := auditSigningKeyBytes(tc.key)
			if string(got) != string(tc.want) {
				t.Errorf("auditSigningKeyBytes(%q) = %q, want %q", tc.key, got, tc.want)
			}
		})
	}
}

// mustHexDecode 测试用：解码 hex（失败即 Fatal）
func mustHexDecode(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatalf("hex.DecodeString(%q) 失败: %v", s, err)
	}
	return b
}

// TestApplyAuditIdentityKeepsExistingValues 调用方显式给了 id / created_time 就不动（只补零值）。
func TestApplyAuditIdentityKeepsExistingValues(t *testing.T) {
	id := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	created := time.Date(2026, 12, 18, 3, 0, 0, 123456000, time.UTC)

	log := model.AuditLog{ID: id, CreatedTime: created}
	db := newSignTestDB(t, model.AuditLog{}.TableName(), &log, context.Background())

	applyAuditIdentity(db, &log)

	if log.ID != id {
		t.Errorf("id 被改写了: %v, want %v", log.ID, id)
	}
	if !log.CreatedTime.Equal(created) {
		t.Errorf("created_time 被改写了: %v, want %v", log.CreatedTime, created)
	}
}

// TestApplyAuditIdentityWritesBackToStatement 补值必须同步写回 GORM statement。
//
// 只改本地副本（auditLog 是 ReflectValue.Interface() 的**值拷贝**）不会影响落库 ——
// 必须走 SetColumn，否则插进 DB 的仍是 gen_random_uuid() / now() 生成的值，与签名不符。
func TestApplyAuditIdentityWritesBackToStatement(t *testing.T) {
	// 传 &log 进去：ReflectValue 的 Elem 就是 log 本体，SetColumn 会真的改到它
	log := &model.AuditLog{Action: "asset.delete"}
	db := newSignTestDB(t, model.AuditLog{}.TableName(), log, context.Background())

	copied := *log // 回调内部对副本做补值
	applyAuditIdentity(db, &copied)

	if log.ID == uuid.Nil {
		t.Error("SetColumn(\"id\") 没写回 statement —— 落库的是 DB 生成的 uuid，与签名不符")
	}
	if !log.CreatedTime.Equal(copied.CreatedTime) {
		t.Error("SetColumn(\"created_time\") 没写回 statement —— 落库的是 DB 的 now()，与签名不符")
	}
	if log.ID != copied.ID {
		t.Errorf("id 两个副本不一致: %v vs %v", log.ID, copied.ID)
	}
}

// TestSignBeforeCreateNoKeyKeepsEmptySignature 无签名密钥时行为不变：落空串，不算签名。
func TestSignBeforeCreateNoKeyKeepsEmptySignature(t *testing.T) {
	log := model.AuditLog{
		ID:          uuid.New(),
		Action:      "asset.delete",
		Level:       model.AuditLevelInfo,
		Category:    model.AuditTypeMedia,
		CreatedTime: time.Date(2026, 12, 18, 10, 30, 0, 0, time.UTC),
		// 故意先塞一个脏值，确认分支真的把它清成 ""（降级语义，不是「不动」）
		DataSignature: "stale-signature",
	}

	db := newSignTestDB(t, model.AuditLog{}.TableName(), &log, context.Background())

	signBeforeCreate(db)

	if log.DataSignature != "" {
		t.Errorf("无签名密钥时 data_signature 应为空串，实际 %q", log.DataSignature)
	}
}

// TestSignBeforeCreateIgnoresOtherTables 未知表（含逻辑名）一律 early return，一个字段都不动。
func TestSignBeforeCreateIgnoresOtherTables(t *testing.T) {
	for _, table := range []string{"audit_logs", "contful_assets", ""} {
		t.Run("table="+table, func(t *testing.T) {
			log := model.AuditLog{
				ID:            uuid.New(),
				Action:        "asset.delete",
				Level:         model.AuditLevelInfo,
				Category:      model.AuditTypeMedia,
				CreatedTime:   time.Date(2026, 12, 18, 10, 30, 0, 0, time.UTC),
				DataSignature: "untouched",
			}
			ctx := WithSigningKey(context.Background(), "some-key")
			db := newSignTestDB(t, table, &log, ctx)

			signBeforeCreate(db)

			if log.DataSignature != "untouched" {
				t.Errorf("表 %q 不应被签名，data_signature 被改成了 %q", table, log.DataSignature)
			}
		})
	}
}

// TestSignBusinessSignsSystemUser 业务签名：表名命中 → 按逻辑 entity 名签名落库。
func TestSignBusinessSignsSystemUser(t *testing.T) {
	u := model.SystemUser{
		ID:           uuid.New(),
		Email:        "a@b.co",
		PasswordHash: "hash",
		Nickname:     "nick",
		Status:       "active",
	}
	ctx := WithSigner(context.Background(), &recordingSigner{})
	db := newSignTestDB(t, model.SystemUser{}.TableName(), &u, ctx)

	signBusiness(db)

	if u.DataSignature == "" {
		t.Fatal("system_users 行未被签名 —— 表名判定还是没命中（contful_system_users）")
	}
	if !strings.HasPrefix(u.DataSignature, EntitySystemUsers+":") {
		t.Errorf("签名必须以逻辑 entity 名开头，实际 %q", u.DataSignature)
	}
}

// TestSignBusinessIgnoresLogicalTableName 逻辑表名（v1.9.1 的写法）必须落空。
func TestSignBusinessIgnoresLogicalTableName(t *testing.T) {
	u := model.SystemUser{ID: uuid.New(), Email: "a@b.co", DataSignature: "untouched"}
	ctx := WithSigner(context.Background(), &recordingSigner{})
	db := newSignTestDB(t, "system_users", &u, ctx)

	signBusiness(db)

	if u.DataSignature != "untouched" {
		t.Errorf("逻辑表名 system_users 不应被签名，实际 %q", u.DataSignature)
	}
}

// TestCanonicalAuditPayloadGolden 规范 payload 的**逐字节 golden**（改它等于改所有历史签名）。
//
// 这份输出必须与 v1.9.1 的 service.buildAuditCanonicalPayload 一致 —— 否则 /integrity/verify
// 对既有行（以及新行）的结论会翻面。service 侧还有一份同源的 golden
// （TestBuildAuditCanonicalPayloadGolden），两份一起改才说明是有意变更口径。
func TestCanonicalAuditPayloadGolden(t *testing.T) {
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

	want := `{"action":"entry.publish","category":"content","created_time":"2026-12-18T02:00:00Z",` +
		`"details":"d","id":"00000000-0000-0000-0000-000000000001","ip_address":"1.2.3.4",` +
		`"level":"warn","resource_id":"00000000-0000-0000-0000-000000000004",` +
		`"resource_type":"entry","site_id":"00000000-0000-0000-0000-000000000002",` +
		`"user_id":"00000000-0000-0000-0000-000000000003"}`

	if got := CanonicalAuditPayload(log); got != want {
		t.Errorf("CanonicalAuditPayload =\n  %s\nwant\n  %s", got, want)
	}
}

// TestCanonicalAuditPayloadOmitsNilOptionals nil 的可选字段（历史行可能三者为 NULL）不出现。
//
// 出现与否会改变 JSON 串 → 改变签名。空字符串字段（details / ip_address / resource_type）
// 仍然出现（它们是 NOT NULL 语义的普通字段）。
func TestCanonicalAuditPayloadOmitsNilOptionals(t *testing.T) {
	log := &model.AuditLog{
		ID:          uuid.MustParse("00000000-0000-0000-0000-000000000005"),
		Action:      "system.boot",
		Level:       model.AuditLevelInfo,
		Category:    model.AuditTypeSystem,
		CreatedTime: time.Date(2026, 12, 18, 2, 0, 0, 0, time.UTC),
	}

	got := CanonicalAuditPayload(log)
	want := `{"action":"system.boot","category":"system","created_time":"2026-12-18T02:00:00Z",` +
		`"details":"","id":"00000000-0000-0000-0000-000000000005","ip_address":"",` +
		`"level":"info","resource_type":""}`

	if got != want {
		t.Errorf("CanonicalAuditPayload =\n  %s\nwant\n  %s", got, want)
	}

	for _, absent := range []string{"site_id", "user_id", "resource_id"} {
		if strings.Contains(got, absent) {
			t.Errorf("nil 的可选字段 %q 不应出现在 payload 里: %s", absent, got)
		}
	}
}

// recordingSigner 记录签名的 DataSigner（返回 entityType:entityID，便于断言 entity 名）。
type recordingSigner struct{}

// Sign 实现 audit.DataSigner
func (s *recordingSigner) Sign(entityType string, entityID uuid.UUID, payload string) (string, error) {
	return entityType + ":" + entityID.String(), nil
}

// Verify 实现 audit.DataSigner
func (s *recordingSigner) Verify(entityType string, entityID uuid.UUID, payload, signature string) (bool, error) {
	return signature == entityType+":"+entityID.String(), nil
}

// Algorithm 实现 audit.DataSigner
func (s *recordingSigner) Algorithm() string { return "recording" }
