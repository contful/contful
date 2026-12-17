// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/contful/contful/admin/internal/model"
	"github.com/contful/contful/admin/internal/crypto"
	"github.com/contful/contful/admin/internal/repository"

	"github.com/google/uuid"
)

const (
	// TokenPrefix API Token 前缀
	TokenPrefix = "ctf_"
	// TokenLength Token 随机部分长度
	TokenLength = 32
)

// APITokenService API Token 服务
type APITokenService struct {
	tokenRepo *repository.APITokenRepository
	crypter   crypto.Crypter

	// touchMu / lastTouch 支撑 TouchLastUsed 的「1 分钟 / token」节流（v1.9）。
	// 进程内节流（多副本部署下最坏情况是每个副本各写一次/分钟，可接受）。
	touchMu   sync.Mutex
	lastTouch map[uuid.UUID]time.Time
}

// tokenTouchInterval last_used 的写库节流窗口（arch §5.2：1 分钟/token）
const tokenTouchInterval = time.Minute

// NewAPITokenService 新建服务
// crypter: 加密器，由 NewCrypter(algorithm, secret) 创建
func NewAPITokenService(tokenRepo *repository.APITokenRepository, crypter crypto.Crypter) *APITokenService {
	return &APITokenService{tokenRepo: tokenRepo, crypter: crypter}
}

// GenerateToken 生成新的 Token，返回完整 Token、Hash、前缀
func (s *APITokenService) GenerateToken() (fullToken string, tokenHash string, prefix string, err error) {
	randomBytes := make([]byte, TokenLength)
	if _, err := rand.Read(randomBytes); err != nil {
		return "", "", "", fmt.Errorf("生成随机数失败: %w", err)
	}
	fullToken = TokenPrefix + hex.EncodeToString(randomBytes)
	hash := sha256.Sum256([]byte(fullToken))
	tokenHash = hex.EncodeToString(hash[:])
	prefix = fullToken[:10]
	return fullToken, tokenHash, prefix, nil
}

// Create 创建 API Token
//
// scopes（v1.9）：未传（nil）→ 落最小权限 ["read"]；空数组 / 含未知值 → 返回
// model 层的 scope 错误（上层 handler 映射 400），不静默丢弃也不默认放开。
func (s *APITokenService) Create(ctx context.Context, siteID, userID uuid.UUID, req *model.APITokenCreate) (*model.APIToken, string, error) {
	scopes, err := model.NormalizeScopes(req.Scopes)
	if err != nil {
		return nil, "", err
	}
	if scopes == nil {
		// 缺省：最小权限默认（见 arch §3.2 / D3）
		scopes = []string{model.ScopeRead}
	}

	// 有效期（v1.9.1 ①）：expires_in_days 与 expires_time 在此归一到 expires_time。
	// 原先只看 req.ExpiresTime → Console 传来的 expires_in_days 被静默忽略 → 永久。
	// 放在签发之前：入参非法（负天数 → 400）不该先生成一串随机 Token 再说。
	expires, eerr := model.ResolveExpiresTime(time.Now(), nil, req.ExpiresInDays, req.ExpiresTime)
	if eerr != nil {
		return nil, "", eerr
	}

	fullToken, tokenHash, prefix, err := s.GenerateToken()
	if err != nil {
		return nil, "", err
	}

	// 加密存储 Token
	encryptedToken, err := s.crypter.Encrypt([]byte(fullToken))
	if err != nil {
		return nil, "", fmt.Errorf("加密 Token 失败: %w", err)
	}

	token := &model.APIToken{
		ID:             uuid.New(),
		SiteID:         siteID,
		Name:           req.Name,
		Description:    req.Description,
		TokenPrefix:    prefix,
		TokenHash:      tokenHash,
		EncryptedToken: encryptedToken,
		Status:         model.TokenStatusActive,
		CreatedBy:      &userID,
		Scopes:         model.StringArray(scopes),
		ExpiresTime:    expires,
	}

	if err := s.tokenRepo.Create(ctx, token); err != nil {
		return nil, "", fmt.Errorf("创建 Token 失败: %w", err)
	}

	return token, fullToken, nil
}

// Get 获取 Token
func (s *APITokenService) Get(ctx context.Context, id uuid.UUID) (*model.APIToken, error) {
	return s.tokenRepo.GetByID(ctx, id)
}

// List 列出 Token
func (s *APITokenService) List(ctx context.Context, siteID uuid.UUID, filter *model.APITokenListFilter, page, pageSize int) (*model.APITokenListResponse, error) {
	tokens, total, err := s.tokenRepo.List(ctx, siteID, filter, page, pageSize)
	if err != nil {
		return nil, err
	}

	items := make([]model.APITokenResponse, len(tokens))
	for i, token := range tokens {
		items[i] = token.ToResponse()
	}

	return &model.APITokenListResponse{
		Items:    items,
		Total:    total,
		Page:     page,
		PageSize: pageSize,
	}, nil
}

// Update 更新 Token
//
// scopes（v1.9）：req.Scopes == nil（未传）→ 保持原值不动；
// 传了就必须是合法非空集合（[] → 400，未知值 → 400）。
func (s *APITokenService) Update(ctx context.Context, id uuid.UUID, req *model.APITokenUpdate) (*model.APIToken, error) {
	token, err := s.tokenRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}

	if req.Scopes != nil {
		scopes, serr := model.NormalizeScopes(*req.Scopes)
		if serr != nil {
			return nil, serr
		}
		if scopes == nil {
			// 指针非 nil 但内容为 nil 切片：与 [] 同义，按空集合拒绝
			return nil, model.ErrEmptyScopes
		}
		token.Scopes = model.StringArray(scopes)
	}

	if req.Name != nil {
		token.Name = *req.Name
	}
	if req.Description != nil {
		token.Description = *req.Description
	}
	// 有效期（v1.9.1 ①）：nil → 不动；0 → 清空（切成永久）；> 0 → now + N 天重算；
	// < 0 → 400。expires_time 显式给了以它为准（见 model.ResolveExpiresTime）。
	if expires, eerr := model.ResolveExpiresTime(time.Now(), token.ExpiresTime, req.ExpiresInDays, req.ExpiresTime); eerr != nil {
		return nil, eerr
	} else {
		token.ExpiresTime = expires
	}
	if req.Status != nil {
		token.Status = model.TokenStatus(*req.Status)
	}

	if err := s.tokenRepo.Update(ctx, token); err != nil {
		return nil, err
	}

	return token, nil
}

// Delete 删除 Token
func (s *APITokenService) Delete(ctx context.Context, id uuid.UUID) error {
	return s.tokenRepo.Delete(ctx, id)
}

// Revoke 撤销 Token
func (s *APITokenService) Revoke(ctx context.Context, id uuid.UUID) error {
	return s.tokenRepo.Revoke(ctx, id)
}

// Validate 验证 Token
func (s *APITokenService) Validate(ctx context.Context, tokenStr string) (*model.APIToken, error) {
	if !strings.HasPrefix(tokenStr, TokenPrefix) {
		return nil, errors.New("invalid token format")
	}
	hash := sha256.Sum256([]byte(tokenStr))
	tokenHash := hex.EncodeToString(hash[:])

	token, err := s.tokenRepo.GetByTokenHash(ctx, tokenHash)
	if err != nil {
		return nil, errors.New("invalid token")
	}
	if token.Status != model.TokenStatusActive {
		return nil, fmt.Errorf("token is %s", token.Status)
	}
	if token.ExpiresTime != nil && !token.ExpiresTime.IsZero() && token.ExpiresTime.Before(time.Now()) {
		token.Status = model.TokenStatusExpired
		s.tokenRepo.Update(ctx, token)
		return nil, errors.New("token expired")
	}
	// 更新最后使用时间和 IP（由调用方注入 IP）
	s.tokenRepo.UpdateLastUsed(ctx, token.ID)

	return token, nil
}

// ValidateForAuth 只读校验（v1.9 admin Token 通道鉴权用，arch §5.2）。
//
// 与 Validate 的区别：**没有任何写库副作用**（不改 status、不写 last_used）。
// 鉴权基线必须是纯读 —— 拒绝/不存在/过期的请求不应产生 DB 写。
//
// 错误一律用 model 层哨兵包装（%w），middleware 用 errors.Is 判定：
//
//	model.ErrTokenAuthExpired → 401 "token expired"
//	model.ErrTokenAuthInvalid → 401 "invalid token"（含不存在 / 已撤销 / 已软删）
//
// 内部原因保留在 error 文本里供日志使用（不对客户端输出原文）。
func (s *APITokenService) ValidateForAuth(ctx context.Context, rawToken string) (*model.APIToken, error) {
	if !strings.HasPrefix(rawToken, TokenPrefix) {
		return nil, fmt.Errorf("%w: missing %s prefix", model.ErrTokenAuthInvalid, TokenPrefix)
	}

	sum := sha256.Sum256([]byte(rawToken))
	tokenHash := hex.EncodeToString(sum[:])

	// GetByTokenHash 自带 status = 'active' 过滤，且 APIToken 有 gorm.DeletedAt →
	// 已撤销 / 非 active / 已软删 的行在这里统一查不到（= invalid token）。
	token, err := s.tokenRepo.GetByTokenHash(ctx, tokenHash)
	if err != nil {
		return nil, fmt.Errorf("%w: lookup failed: %v", model.ErrTokenAuthInvalid, err)
	}
	if token.Status != model.TokenStatusActive {
		return nil, fmt.Errorf("%w: token is %s", model.ErrTokenAuthInvalid, token.Status)
	}
	if token.ExpiresTime != nil && !token.ExpiresTime.IsZero() && token.ExpiresTime.Before(time.Now()) {
		return nil, fmt.Errorf("%w: expired at %s", model.ErrTokenAuthExpired, token.ExpiresTime.Format(time.RFC3339))
	}

	return token, nil
}

// TouchLastUsed 节流更新 last_used_time / last_used_ip（v1.9，arch §5.2）。
//
// 契约：
//   - **永不阻塞请求**：写库在独立 goroutine 里做（用独立 context，不用请求 ctx ——
//     响应发出后请求 ctx 会被取消）；
//   - **节流**：同一个 token 1 分钟内最多写一次（进程内 map + mutex）；
//   - **失败只记日志**：last_used 不是业务事实，写失败不能影响请求结果。
func (s *APITokenService) TouchLastUsed(ctx context.Context, t *model.APIToken, ip string) {
	if s == nil || t == nil || s.tokenRepo == nil {
		return
	}

	now := time.Now()

	s.touchMu.Lock()
	if s.lastTouch == nil {
		s.lastTouch = make(map[uuid.UUID]time.Time)
	}
	if last, ok := s.lastTouch[t.ID]; ok && now.Sub(last) < tokenTouchInterval {
		s.touchMu.Unlock()
		return
	}
	s.lastTouch[t.ID] = now
	s.touchMu.Unlock()

	tokenID := t.ID
	go func() {
		// 脱离请求生命周期：请求结束后 ctx 会被取消，届时写库必然失败
		writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()

		if err := s.tokenRepo.UpdateLastUsedWithIP(writeCtx, tokenID, now, ip); err != nil {
			log.Warn().Err(err).Str("token_id", tokenID.String()).Msg("update token last_used failed")
		}
	}()
}

// Regenerate 重新生成 Token（保留原 Token 的 ID 和权限）
func (s *APITokenService) Regenerate(ctx context.Context, id uuid.UUID) (*model.APIToken, string, error) {
	token, err := s.tokenRepo.GetByID(ctx, id)
	if err != nil {
		return nil, "", err
	}
	fullToken, tokenHash, prefix, err := s.GenerateToken()
	if err != nil {
		return nil, "", err
	}

	// 加密存储新 Token
	encryptedToken, err := s.crypter.Encrypt([]byte(fullToken))
	if err != nil {
		return nil, "", fmt.Errorf("加密 Token 失败: %w", err)
	}

	token.TokenHash = tokenHash
	token.TokenPrefix = prefix
	token.EncryptedToken = encryptedToken
	if err := s.tokenRepo.Update(ctx, token); err != nil {
		return nil, "", err
	}
	return token, fullToken, nil
}

// Export 导出 Token（解密并返回完整 Token）
func (s *APITokenService) Export(ctx context.Context, id uuid.UUID) (*model.APIToken, string, error) {
	token, err := s.tokenRepo.GetByID(ctx, id)
	if err != nil {
		return nil, "", err
	}

	if token.EncryptedToken == "" {
		return nil, "", errors.New("token not found or not exportable")
	}

	// 解密获取完整 Token
	fullToken, err := s.crypter.Decrypt(token.EncryptedToken)
	if err != nil {
		return nil, "", fmt.Errorf("解密 Token 失败: %w", err)
	}

	return token, string(fullToken), nil
}
