// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package audit

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/contful/contful/admin/internal/crypto"
	"github.com/contful/contful/admin/internal/model"
)

// signingKeyCtxKey context key 类型
type signingKeyCtxKey struct{}

// hasherCtxKey context key 类型（用于注入 HMAC 哈希器，支持 SM3 切换）
type hasherCtxKey struct{}

// WithSigningKey 将签名密钥注入 context（供 callback 使用）
func WithSigningKey(ctx context.Context, key string) context.Context {
	return context.WithValue(ctx, signingKeyCtxKey{}, key)
}

// WithHasher 将 HMAC 哈希器注入 context（供 callback 使用）。
// hasher 为 nil 时回退到 SHA-256（保持向后兼容）。
func WithHasher(ctx context.Context, hasher crypto.Hasher) context.Context {
	return context.WithValue(ctx, hasherCtxKey{}, hasher)
}

// getHasher 从 context 获取 Hasher，返回 nil 时调用方回退 SHA-256
func getHasher(ctx context.Context) crypto.Hasher {
	if ctx == nil {
		return nil
	}
	if h, ok := ctx.Value(hasherCtxKey{}).(crypto.Hasher); ok {
		return h
	}
	return nil
}

// 实体名常量：对外契约 —— 与 /integrity/verify?entity=<name> 的取值一致，
// 也是 DataSigner.Sign(entityType, ...) 的第一参。改这里等于改验签接口的 entity 语义。
const (
	// EntitySystemUsers 系统用户实体的验签名
	EntitySystemUsers = "system_users"
	// EntitySchemas 内容模型实体的验签名
	EntitySchemas = "schemas"
)

// Register 注册 GORM callbacks：审计表 / 系统用户表 / 内容模型表的 BeforeCreate / BeforeUpdate 签名
func Register(db *gorm.DB) {
	if db.Dialector.Name() != "postgres" {
		return
	}
	// 审计表（contful_audit_logs）
	db.Callback().Create().Before("gorm:create").Register("audit:sign_create", signBeforeCreate)
	// 业务表（contful_system_users + contful_schemas）
	db.Callback().Create().Before("gorm:create").Register("business:sign_create", signBusinessBeforeCreate)
	db.Callback().Update().Before("gorm:update").Register("business:sign_update", signBusinessBeforeUpdate)
}

// shouldSignAudit 判断 GORM callback 命中的表是否是需要计算 data_signature 的审计表。
//
// 为什么用真实表名而不是逻辑名（v1.9.2 A1 的根因）：
// GORM 的 processor.Execute 在跑任何 callback 之前先 stmt.Parse(stmt.Model)，而
// Statement.Parse 的最后一步是 `stmt.Table = stmt.Schema.Table`（gorm.io/gorm statement.go），
// 即 model 的 TableName()。所以 create 时 scope.Statement.Table 的实际值是
// **"contful_audit_logs"**，而不是逻辑名 "audit_logs"。
// v1.9.2 之前这里比的是 "audit_logs" → 回调永远提前 return → data_signature 恒为列默认值 ”
// （即「审计行恒无签名」）。
//
// 表名唯一事实源是 model.AuditLog.TableName()（不硬编码字符串，改表名不会漏改这里）。
// 未知表一律 false（early return，不给无关的表算签名）。
func shouldSignAudit(table string) bool {
	return table == model.AuditLog{}.TableName()
}

// businessEntityOf 把真实表名映射成 /integrity/verify 使用的 entity 名。
//
// 未命中的表返回 ("", false)：调用方 early return，非签名实体一行不动。
// 注意：**返回的是逻辑 entity 名而不是表名** —— DataSigner.Sign 的第一参与验签接口的
// entity 名共用这一份，这样修表名不会把 entity 名字改成 "contful_system_users"。
func businessEntityOf(table string) (string, bool) {
	switch table {
	case model.SystemUser{}.TableName():
		return EntitySystemUsers, true
	case model.ContentSchema{}.TableName():
		return EntitySchemas, true
	default:
		return "", false
	}
}

// signBeforeCreate 处理审计表（contful_audit_logs）的 BeforeCreate 签名
func signBeforeCreate(scope *gorm.DB) {
	if !shouldSignAudit(scope.Statement.Table) {
		return
	}

	if !scope.Statement.ReflectValue.IsValid() || !scope.Statement.ReflectValue.CanInterface() {
		return
	}

	auditLogValue := scope.Statement.ReflectValue.Interface()
	auditLog, ok := auditLogValue.(model.AuditLog)
	if !ok {
		return
	}

	signingKey := ""
	if ctx := scope.Statement.Context; ctx != nil {
		if key, ok := ctx.Value(signingKeyCtxKey{}).(string); ok {
			signingKey = key
		}
	}

	if signingKey == "" {
		scope.Statement.SetColumn("data_signature", "")
		return
	}

	// 签名要覆盖 id + created_time，而这两列目前靠 DB 默认值（gen_random_uuid() / now()）生成 ——
	// 回调执行时它们还是零值。不补的话签名算的是「全零 uuid + 零值时间」，落库后对不上，
	// /integrity/verify 必然报 signature_invalid（v1.9.2 对齐写读口径时补上）。
	applyAuditIdentity(scope, &auditLog)

	// 优先使用 context 注入的 Hasher（国密模式时为 SM3），回退 SHA-256
	scope.Statement.SetColumn("data_signature", SignAuditRow(&auditLog, signingKey, getHasher(scope.Statement.Context)))
}

// auditSigningKeyBytes 把 context 里的签名密钥还原成 HMAC 的 key 字节。
//
// 密钥形态必须与读侧一致：config 中心存的是 **hex**，service.NewIntegrityService 按
// hex.DecodeString 取 32 字节原像做 HMAC。v1.9.1 的写侧直接拿 hex 字符串当 key 用 ——
// 两把钥匙根本不同，验签必挂（与 payload 口径分歧同一个病：写读没共用一份实现）。
//
// 不是「合法 32 字节 hex」时退回原文，兼容把原始密钥直接塞进 context 的调用方。
func auditSigningKeyBytes(signingKey string) []byte {
	const signingKeyByteLen = 32 // 与 service.NewIntegrityService 的长度校验一致
	if decoded, err := hex.DecodeString(signingKey); err == nil && len(decoded) == signingKeyByteLen {
		return decoded
	}
	return []byte(signingKey)
}

// SignAuditRow 计算一条审计行的 data_signature（hex 编码）—— **写侧唯一实现点**。
//
// 读侧对应 service.IntegrityService.VerifyAuditLog：
//
//	同一份 payload（CanonicalAuditPayload）+ 同一把钥匙（hex 解码后的 32 字节）+ 同一个
//	HMAC（hasher 为 nil 时 SHA-256，否则用注入的 Hasher 做国密 SM3）。
//
// 任何一项不一致，/integrity/verify?entity=audit_log 就会对合法行报 signature_invalid。
func SignAuditRow(a *model.AuditLog, signingKey string, hasher crypto.Hasher) string {
	key := auditSigningKeyBytes(signingKey)
	payload := CanonicalAuditPayload(a)

	if hasher != nil {
		return hex.EncodeToString(hasher.HMAC(key, []byte(payload)))
	}

	h := hmac.New(sha256.New, key)
	h.Write([]byte(payload))
	return hex.EncodeToString(h.Sum(nil))
}

// applyAuditIdentity 补齐加签必须已知、但此刻仍是零值的两列：id 与 created_time。
//
// 只补零值（调用方显式给了就不动）。补成非零值后 GORM 会把它们写进 INSERT 的列
// （callbacks/create.go 结构体路径：FieldsWithDefaultDBValue 的非零值会 append 成列），
// 数据库不再走 gen_random_uuid() / now() —— 于是「签名覆盖的字段」与「真正落库的字段」
// 是同一份，回读后能逐字节复算出同一个 payload。
//
// created_time 取 time.Now().UTC().Truncate(time.Microsecond)：
//   - **精度**必须截到微秒 —— timestamptz 的存储精度是微秒，留着纳秒会使「签名时的
//     RFC3339Nano 串」与「回读后的串」不同（验签必挂）；
//   - **时区**已不影响签名 —— CanonicalAuditPayload 里 created_time 统一 `.UTC()`
//     （v1.9.2 M2），同一个瞬间在任何 TZ 的节点上都算出同一个串。这里直接给 UTC，
//     与 payload 口径一致，也省掉「必须跟 pgx 回读的 time.Local 对齐」的历史包袱。
//
// 同步用 SetColumn 写回 GORM statement（不只是改本地副本），否则落库值不会跟着变。
func applyAuditIdentity(scope *gorm.DB, a *model.AuditLog) {
	if a.ID == uuid.Nil {
		a.ID = uuid.New()
		scope.Statement.SetColumn("id", a.ID)
	}
	if a.CreatedTime.IsZero() {
		a.CreatedTime = time.Now().UTC().Truncate(time.Microsecond)
		scope.Statement.SetColumn("created_time", a.CreatedTime)
	}
}

// signBusinessBeforeCreate 处理业务签名表（contful_system_users / contful_schemas）的 BeforeCreate 签名
func signBusinessBeforeCreate(scope *gorm.DB) {
	signBusiness(scope)
}

// signBusinessBeforeUpdate 处理业务签名表（contful_system_users / contful_schemas）的 BeforeUpdate 签名
func signBusinessBeforeUpdate(scope *gorm.DB) {
	signBusiness(scope)
}

// signBusiness 对业务签名表（contful_system_users / contful_schemas）执行签名
func signBusiness(scope *gorm.DB) {
	entityType, ok := businessEntityOf(scope.Statement.Table)
	if !ok {
		return
	}

	signer := GetSigner(scope.Statement.Context)
	if signer == nil {
		return
	}

	if !scope.Statement.ReflectValue.IsValid() || !scope.Statement.ReflectValue.CanInterface() {
		return
	}

	var id uuid.UUID
	var payload string

	switch entityType {
	case EntitySystemUsers:
		u, ok := scope.Statement.ReflectValue.Interface().(model.SystemUser)
		if !ok {
			return
		}
		id = u.ID
		payload = fmt.Sprintf("email=%s&password_hash=%s&nickname=%s&status=%s&is_super_admin=%t",
			u.Email, u.PasswordHash, u.Nickname, u.Status, u.IsSuperAdmin)

	case EntitySchemas:
		s, ok := scope.Statement.ReflectValue.Interface().(model.ContentSchema)
		if !ok {
			return
		}
		id = s.ID
		payload = fmt.Sprintf("name=%s&slug=%s&description=%s&kind=%s&versioning_enabled=%t",
			s.Name, s.Slug, s.Description, s.Kind, s.VersioningEnabled)

	default:
		return
	}

	sig, err := signer.Sign(entityType, id, payload)
	if err != nil {
		return
	}
	scope.Statement.SetColumn("data_signature", sig)
}

// CanonicalAuditPayload 构建 AuditLog 的**规范 payload**（JSON 形态）—— 唯一事实源。
//
// 写侧（本包的 BeforeCreate 回调，落库前加签）与读侧
// （service.IntegrityService.buildAuditCanonicalPayload → /integrity/verify?entity=audit_log）
// **共用这一份**。
//
// 为什么必须共用（v1.9.2 A1）：v1.9.1 之前两边各写一份，形态（k=v& 拼接 vs JSON map）与
// 字段集都不同，只是被「回调恒提前 return、data_signature 恒为空」掩盖着。签名真的开始落库
// 之后，验签会对完全合法的行给出 valid=false / signature_invalid（假阳性）。
//
// 输出必须与 v1.9.1 的 service.buildAuditCanonicalPayload **逐字节一致**（既有验签口径不变）：
// map 由 json.Marshal 按 key 字典序输出；site_id / user_id / resource_id 仅在非 nil 时出现。
// golden 单测：本包 TestCanonicalAuditPayloadGolden + service TestBuildAuditCanonicalPayloadGolden。
//
// created_time 统一 `.UTC()`（v1.9.2 M2）：json.Marshal(time.Time) 输出 RFC3339Nano **带时区偏移**，
// 同一个瞬间在不同时区的节点上会得到不同的字符串 → 签名/验签落在不同 TZ 的节点上时假失败
// （写侧在 pod A、/integrity/verify 打到 pod B，且两 pod TZ 不同即复现）。归一化到 UTC 后
// 只与瞬间有关，与节点 TZ 无关。历史行本来没有签名（恒为空），无兼容问题。
// 精度仍是微秒（timestamptz 的存储精度），写侧 applyAuditIdentity 已 Truncate 到微秒。
func CanonicalAuditPayload(log *model.AuditLog) string {
	canonical := map[string]any{
		"id":            log.ID.String(),
		"action":        log.Action,
		"resource_type": log.ResourceType,
		"level":         string(log.Level),
		"category":      string(log.Category),
		"details":       log.Details,
		"ip_address":    log.IPAddress,
		"created_time":  log.CreatedTime.UTC(),
	}
	if log.SiteID != nil {
		canonical["site_id"] = log.SiteID.String()
	}
	if log.UserID != nil {
		canonical["user_id"] = log.UserID.String()
	}
	if log.ResourceID != nil {
		canonical["resource_id"] = log.ResourceID.String()
	}

	payload, _ := json.Marshal(canonical)
	return string(payload)
}
