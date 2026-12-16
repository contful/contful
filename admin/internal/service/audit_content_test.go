// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package service

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/contful/contful/admin/internal/model"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// TestContentLogOptionsOrder 验证 LogContent 的选项组合顺序：
// 基础选项（site / resource / 默认 details）在前、调用方选项在后，
// 因此调用方的 WithDetails(...) 会完整替换默认的 "schema_id=<uuid>"。
func TestContentLogOptionsOrder(t *testing.T) {
	siteID := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	schemaID := uuid.MustParse("22222222-2222-2222-2222-222222222222")
	entryID := uuid.MustParse("33333333-3333-3333-3333-333333333333")

	tests := []struct {
		name        string
		callerOpts  []LogOption
		wantDetails string
		wantIP      string
		wantUA      string
	}{
		{
			name:        "no caller options → default details from schema id",
			callerOpts:  nil,
			wantDetails: "schema_id=" + schemaID.String(),
		},
		{
			name:        "caller details replaces default details (not appended)",
			callerOpts:  []LogOption{WithDetails("schema_id=" + schemaID.String() + ";status=draft->published;version=2")},
			wantDetails: "schema_id=" + schemaID.String() + ";status=draft->published;version=2",
		},
		{
			name: "caller ip/ua do not disturb base options",
			callerOpts: []LogOption{
				WithIPAddress("10.0.0.1"),
				WithUserAgent("contful-test/1.0"),
				WithDetails("schema_id=" + schemaID.String() + ";version=7"),
			},
			wantDetails: "schema_id=" + schemaID.String() + ";version=7",
			wantIP:      "10.0.0.1",
			wantUA:      "contful-test/1.0",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			auditLog := &model.AuditLog{}
			applyLogOptions(auditLog, contentLogOptions(siteID, schemaID, entryID, tt.callerOpts...))

			// 基础选项始终生效
			if auditLog.SiteID == nil || *auditLog.SiteID != siteID {
				t.Fatalf("SiteID = %v, want %v", auditLog.SiteID, siteID)
			}
			if auditLog.ResourceType != "entry" {
				t.Fatalf("ResourceType = %q, want %q", auditLog.ResourceType, "entry")
			}
			if auditLog.ResourceID == nil || *auditLog.ResourceID != entryID {
				t.Fatalf("ResourceID = %v, want %v", auditLog.ResourceID, entryID)
			}

			// 调用方选项优先
			if auditLog.Details != tt.wantDetails {
				t.Fatalf("Details = %q, want %q", auditLog.Details, tt.wantDetails)
			}
			if auditLog.IPAddress != tt.wantIP {
				t.Fatalf("IPAddress = %q, want %q", auditLog.IPAddress, tt.wantIP)
			}
			if auditLog.UserAgent != tt.wantUA {
				t.Fatalf("UserAgent = %q, want %q", auditLog.UserAgent, tt.wantUA)
			}
		})
	}
}

// TestContentLogOptionsCallerCannotBeSwallowed 回归守卫：
// 修复前 WithDetails("schema_id=...") 排在 opts 末尾（后应用覆盖先应用），
// 调用方传入的 details 会被吃掉。这里断言调用方 details 一定生效。
func TestContentLogOptionsCallerCannotBeSwallowed(t *testing.T) {
	siteID := uuid.New()
	schemaID := uuid.New()
	entryID := uuid.New()

	const callerDetails = "schema_id=keep-me;status=published->draft;version=3"

	auditLog := &model.AuditLog{}
	applyLogOptions(auditLog, contentLogOptions(siteID, schemaID, entryID, WithDetails(callerDetails)))

	if auditLog.Details != callerDetails {
		t.Fatalf("Details = %q, want %q (caller details were swallowed)", auditLog.Details, callerDetails)
	}
	if strings.Count(auditLog.Details, "schema_id=") != 1 {
		t.Fatalf("Details = %q, want exactly one schema_id= prefix", auditLog.Details)
	}
}

// TestContentLogOptionsDoNotMutateCallerSlice 验证 contentLogOptions 不会改写调用方传入的 opts 切片。
func TestContentLogOptionsDoNotMutateCallerSlice(t *testing.T) {
	siteID := uuid.New()
	schemaID := uuid.New()
	entryID := uuid.New()

	callerOpts := make([]LogOption, 0, 4)
	callerOpts = append(callerOpts, WithDetails("schema_id=caller;version=1"))

	all := contentLogOptions(siteID, schemaID, entryID, callerOpts...)

	if len(callerOpts) != 1 {
		t.Fatalf("caller opts length = %d, want 1", len(callerOpts))
	}
	if len(all) != 4 {
		t.Fatalf("composed opts length = %d, want 4 (3 base + 1 caller)", len(all))
	}

	// 再次应用同一批调用方选项仍然得到调用方的 details（说明切片未被破坏）
	auditLog := &model.AuditLog{}
	applyLogOptions(auditLog, all)
	if auditLog.Details != "schema_id=caller;version=1" {
		t.Fatalf("Details = %q, want caller details", auditLog.Details)
	}
}

// newAuditTestContext 构造一个带请求的 Gin 测试上下文（不启动 HTTP 服务）。
func newAuditTestContext(t *testing.T) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/admin/api/v1/content/entries", nil)
	c.Request.Header.Set("User-Agent", "contful-test/1.0")
	return c
}

// TestLogContentFromGinSkipsWithoutUser 上下文里没有操作人时应跳过写入并返回 nil，
// 且不会触碰 auditRepo / configSvc（此处两者均为 nil，若被触碰会 panic）。
func TestLogContentFromGinSkipsWithoutUser(t *testing.T) {
	c := newAuditTestContext(t)
	svc := &AuditService{}

	if err := svc.LogContentFromGin(c, "entry:create", uuid.New(), uuid.New(), uuid.New()); err != nil {
		t.Fatalf("LogContentFromGin() error = %v, want nil", err)
	}
}

// TestLogContentFromGinSkipsInvalidUserType 上下文中 user 类型不符时应跳过写入并返回 nil。
func TestLogContentFromGinSkipsInvalidUserType(t *testing.T) {
	c := newAuditTestContext(t)
	c.Set("user", "not-a-uuid")
	svc := &AuditService{}

	if err := svc.LogContentFromGin(c, "entry:create", uuid.New(), uuid.New(), uuid.New()); err != nil {
		t.Fatalf("LogContentFromGin() error = %v, want nil", err)
	}
}

// TestGinOperatorID 表驱动覆盖三种上下文状态。
func TestGinOperatorID(t *testing.T) {
	userID := uuid.New()

	tests := []struct {
		name   string
		setup  func(c *gin.Context)
		wantOK bool
		wantID uuid.UUID
	}{
		{
			name:   "missing user key",
			setup:  func(c *gin.Context) {},
			wantOK: false,
			wantID: uuid.Nil,
		},
		{
			name:   "wrong type",
			setup:  func(c *gin.Context) { c.Set("user", 12345) },
			wantOK: false,
			wantID: uuid.Nil,
		},
		{
			name:   "valid uuid",
			setup:  func(c *gin.Context) { c.Set("user", userID) },
			wantOK: true,
			wantID: userID,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newAuditTestContext(t)
			tt.setup(c)

			gotID, gotOK := ginOperatorID(c)
			if gotOK != tt.wantOK {
				t.Fatalf("ok = %v, want %v", gotOK, tt.wantOK)
			}
			if gotID != tt.wantID {
				t.Fatalf("id = %v, want %v", gotID, tt.wantID)
			}
		})
	}
}

// TestApplyLogOptionsOrder 后应用的选项覆盖先应用的选项（applyLogOptions 的契约）。
func TestApplyLogOptionsOrder(t *testing.T) {
	auditLog := &model.AuditLog{}
	applyLogOptions(auditLog, []LogOption{
		WithDetails("first"),
		WithDetails("second"),
		WithResourceType("entry"),
		WithResourceType("schema"),
	})

	if auditLog.Details != "second" {
		t.Fatalf("Details = %q, want %q", auditLog.Details, "second")
	}
	if auditLog.ResourceType != "schema" {
		t.Fatalf("ResourceType = %q, want %q", auditLog.ResourceType, "schema")
	}
}
