// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package audit

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm/callbacks"

	"github.com/contful/contful/admin/internal/model"
)

// 本文件补 A1 的**最后一段**：SetColumn 之后，GORM 真的会把 id / created_time /
// data_signature 写进 INSERT 吗？（QA v1.9.2 追加）
//
// integrity_test.go 只验证到「statement 里的结构体被改对了」。但签名能不能被
// /integrity/verify 验过，取决于这三个值**是否真的进 INSERT 的列**：
//
//	id / created_time 两列在 model 上都带 DB 默认值（default:gen_random_uuid() / default:now()），
//	GORM 对这类列走 schema.FieldsWithDefaultDBValue：
//	  - 零值 → 不出现在 INSERT（DB 生成）→ 签名覆盖的 uuid/时间与落库值不同 → 验签必挂；
//	  - 非零 → callbacks.ConvertToCreateValues 会把列 append 进去（create.go 结构体分支）。
//
// 所以这里直接调 ConvertToCreateValues（gorm 组 INSERT 值的那一步，不连 DB）断言列与值。

// TestSignBeforeCreateValuesLandInInsert 签名覆盖的 id / created_time / data_signature
// 必须都出现在 INSERT 的列里，且值 == 签名时用的那一份。
func TestSignBeforeCreateValuesLandInInsert(t *testing.T) {
	const signingKey = "v1.9.2-insert-values-key"

	// 真实调用方形态：只填业务字段，id / created_time 靠回调补
	log := model.AuditLog{
		Action:   "asset.delete",
		Level:    model.AuditLevelInfo,
		Category: model.AuditTypeMedia,
	}

	db := newSignTestDB(t, model.AuditLog{}.TableName(), &log, WithSigningKey(context.Background(), signingKey))

	signBeforeCreate(db)
	if db.Error != nil {
		t.Fatalf("signBeforeCreate 产生错误: %v", db.Error)
	}

	// 签名值先存一份：ConvertToCreateValues 之后结构体可能被 DB 默认值逻辑再动
	signedID := log.ID
	signedTime := log.CreatedTime
	signedSig := log.DataSignature

	if signedID == uuid.Nil || signedTime.IsZero() || signedSig == "" {
		t.Fatalf("前置条件不成立：id=%v created_time=%v sig=%q", signedID, signedTime, signedSig)
	}

	// gorm.Open 会填 DB.NowFunc（gorm.go:352）；手搓的 *gorm.DB 没有，取 create.go:246 前必须补
	db.NowFunc = func() time.Time { return time.Now().Local() }

	values := callbacks.ConvertToCreateValues(db.Statement)

	got := make(map[string]any, len(values.Columns))
	for i, col := range values.Columns {
		if len(values.Values) == 0 || len(values.Values[0]) <= i {
			t.Fatalf("列 %s 在 Values 里没有对应位置", col.Name)
		}
		got[col.Name] = values.Values[0][i]
	}

	// ① id 必须进 INSERT 且就是被签名的那个
	if v, ok := got["id"]; !ok {
		t.Error("INSERT 没有 id 列 —— 落库用 gen_random_uuid()，与签名覆盖的 uuid 不同 → 验签必挂")
	} else if v != signedID {
		t.Errorf("INSERT 的 id = %v, want %v", v, signedID)
	}

	// ② created_time 必须进 INSERT 且就是被签名的那个
	if v, ok := got["created_time"]; !ok {
		t.Error("INSERT 没有 created_time 列 —— 落库用 now()，与签名覆盖的时间不同 → 验签必挂")
	} else if tt, ok := v.(time.Time); !ok || !tt.Equal(signedTime) {
		t.Errorf("INSERT 的 created_time = %v, want %v", v, signedTime)
	}

	// ③ data_signature 必须进 INSERT 且就是算出来的 HMAC（不是列默认值 ''）
	if v, ok := got["data_signature"]; !ok {
		t.Error("INSERT 没有 data_signature 列 —— 签名没落库（A1 的原症状）")
	} else if v != signedSig {
		t.Errorf("INSERT 的 data_signature = %v, want %v", v, signedSig)
	}

	if signedSig == "" {
		t.Error("data_signature 为空 —— 签名没算出来")
	}
}

// TestSignBeforeCreateNoKeyDoesNotFillIdentity 无密钥分支：不补 id / created_time（行为与 v1.9.1 一致）。
//
// 降级路径不该偷偷改写调用方的 id / created_time（那会让「未配置密钥」变成另一条写库口径）。
func TestSignBeforeCreateNoKeyDoesNotFillIdentity(t *testing.T) {
	log := model.AuditLog{
		Action:   "asset.delete",
		Level:    model.AuditLevelInfo,
		Category: model.AuditTypeMedia,
	}

	db := newSignTestDB(t, model.AuditLog{}.TableName(), &log, context.Background())

	signBeforeCreate(db)

	if log.ID != uuid.Nil {
		t.Errorf("无密钥时不应补 id，实际 %v", log.ID)
	}
	if !log.CreatedTime.IsZero() {
		t.Errorf("无密钥时不应补 created_time，实际 %v", log.CreatedTime)
	}
	if log.DataSignature != "" {
		t.Errorf("无密钥时 data_signature 应为空串，实际 %q", log.DataSignature)
	}
}

// TestSignBeforeCreateSkipsSliceDest 批量 Create（dest 是 slice）不被签名 —— 记录既有边界。
//
// GORM 的批量 create 里 ReflectValue 是 slice，回调取 .Interface() 得到 []model.AuditLog，
// 类型断言不到 model.AuditLog → early return。当前代码库里审计写入都是单条
// （repository/audit.go 的 Create/CreateWithSigningKey 传 *model.AuditLog），所以不触发；
// 这条只钉「一旦有人改成批量，签名会静默消失」这个边界。
func TestSignBeforeCreateSkipsSliceDest(t *testing.T) {
	logs := []model.AuditLog{{
		Action:   "asset.delete",
		Level:    model.AuditLevelInfo,
		Category: model.AuditTypeMedia,
	}}
	db := newSignTestDB(t, model.AuditLog{}.TableName(), &logs, WithSigningKey(context.Background(), "k"))

	signBeforeCreate(db)

	if logs[0].DataSignature != "" {
		t.Errorf("批量 create 不应被签名（既有边界），实际 %q", logs[0].DataSignature)
	}
}
