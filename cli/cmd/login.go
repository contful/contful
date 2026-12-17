// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/contful/contful/cli/internal/config"
	"github.com/contful/contful/cli/internal/output"
)

// loginOptions login 的选项。
type loginOptions struct {
	email    string
	password string
	mfaCode  string
}

// newLoginCmd contful login（P1，JWT 通道；PRD §8.1 / arch U8）。
//
// 流程与 Console 完全一致（admin/internal/handler/auth.go）：
//
//	GET  /auth/public/key  → {public_key, crypto_mode, token_id, token}
//	RSA(PKCS#1 v1.5) 加密 "password@@token" → base64
//	POST /auth/login       → {access_token, refresh_token} 或 {mfa_required, mfa_token}
//	POST /auth/mfa/verify  → {access_token, refresh_token}
//
// 国密（crypto_mode=sm）需要 SM2 实现（tjfoc/gmsm），v1.9 不引入：明确提示改用 API Token。
func newLoginCmd(a *appCtx) *cobra.Command {
	opts := &loginOptions{}
	cmd := &cobra.Command{
		Use:   "login",
		Short: "用账号密码登录（JWT 通道；也可以用 API Token 免登录）",
		Long: "登录后把 access_token 写入配置文件，之后不带 --token 也能调管理面接口。\n" +
			"密码优先取 --password / CONTFUL_PASSWORD，否则交互输入。MFA 走 --mfa-code 或交互输入。",
		Args: exactArgs(0),
		RunE: func(c *cobra.Command, args []string) error {
			return runLogin(a.context(c), a, opts)
		},
	}
	f := cmd.Flags()
	f.StringVar(&opts.email, "email", "", "登录邮箱")
	f.StringVar(&opts.password, "password", "", "登录密码（建议改用 CONTFUL_PASSWORD 环境变量，避免进 shell 历史）")
	f.StringVar(&opts.mfaCode, "mfa-code", "", "MFA 6 位动态码（服务端要求 MFA 时使用）")
	return cmd
}

// publicKeyResponse GET /auth/public/key 的响应。
type publicKeyResponse struct {
	PublicKey  string `json:"public_key"`
	CryptoMode string `json:"crypto_mode"`
	TokenID    string `json:"token_id"`
	Token      string `json:"token"`
	// SM2PublicKeyHex 仅 sm 模式返回。
	SM2PublicKeyHex string `json:"sm2_public_key_hex"`
}

// loginResponse POST /auth/login 与 /auth/mfa/verify 的响应（两种形态合一）。
type loginResponse struct {
	MFARequired  bool   `json:"mfa_required"`
	MFAToken     string `json:"mfa_token"`
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	User         *struct {
		ID    string `json:"id"`
		Email string `json:"email"`
	} `json:"user"`
}

// runLogin 执行登录。
func runLogin(ctx context.Context, a *appCtx, opts *loginOptions) error {
	if opts == nil {
		opts = &loginOptions{}
	}
	client, err := a.anonRawClient()
	if err != nil {
		return err
	}

	email := firstNonEmptyStr(opts.email)
	if email == "" {
		email = a.readLine("登录邮箱", "")
	}
	if email == "" {
		return output.UsageErrorf("缺少 --email")
	}

	password := firstNonEmptyStr(opts.password, os.Getenv(config.EnvPassword))
	if password == "" {
		password = a.readLine("登录密码（输入会回显）", "")
	}
	if password == "" {
		return output.UsageErrorf("缺少密码：用 --password 或设置 %s", config.EnvPassword)
	}

	var key publicKeyResponse
	if err := client.Get(ctx, "/auth/public/key", &key); err != nil {
		return err
	}
	if mode := strings.ToLower(strings.TrimSpace(key.CryptoMode)); mode != "" && mode != "rsa" {
		return output.UsageErrorf(
			"服务端 crypto_mode=%q（国密 SM2），CLI v1.9 只实现了 rsa；请改用 API Token：`contful init --token ctf_xxx`",
			key.CryptoMode)
	}
	if strings.TrimSpace(key.PublicKey) == "" || strings.TrimSpace(key.Token) == "" || strings.TrimSpace(key.TokenID) == "" {
		return errors.New("服务端 /auth/public/key 响应缺字段（public_key / token / token_id）")
	}

	encrypted, err := encryptPassword(key.PublicKey, password, key.Token)
	if err != nil {
		return fmt.Errorf("加密密码失败：%w", err)
	}

	payload := map[string]string{
		"email":              email,
		"encrypted_password": encrypted,
		"token_id":           key.TokenID,
		"rsa_token":          key.Token,
	}
	var resp loginResponse
	if err := client.Post(ctx, "/auth/login", payload, &resp); err != nil {
		return err
	}

	if resp.MFARequired || resp.AccessToken == "" {
		mfaToken := strings.TrimSpace(resp.MFAToken)
		if mfaToken == "" {
			return errors.New("服务端要求 MFA，但响应里没有 mfa_token")
		}
		code := firstNonEmptyStr(opts.mfaCode)
		if code == "" {
			code = a.readLine("MFA 动态码（6 位）", "")
		}
		if code == "" {
			return output.UsageErrorf("服务端要求 MFA：请用 --mfa-code 或交互输入 6 位动态码")
		}
		var verified loginResponse
		if err := client.Post(ctx, "/auth/mfa/verify",
			map[string]string{"mfa_token": mfaToken, "totp_code": code}, &verified); err != nil {
			return err
		}
		resp = verified
	}
	if resp.AccessToken == "" {
		return errors.New("登录响应里没有 access_token")
	}

	file, err := a.loadFile()
	if err != nil {
		return err
	}
	next := &config.File{
		BaseURL:      file.BaseURL,
		Token:        file.Token,
		SiteID:       file.SiteID,
		Output:       file.Output,
		Email:        email,
		AccessToken:  resp.AccessToken,
		RefreshToken: resp.RefreshToken,
	}
	if next.BaseURL == "" {
		// 用 --base-url / env 登录时，顺手把 base_url 落盘
		if base, err := a.baseURL(); err == nil {
			next.BaseURL = base
		}
	}
	if err := a.saveFile(next); err != nil {
		return err
	}
	a.cred = nil
	a.client = nil
	a.raw = nil

	mode, err := a.mode()
	if err != nil {
		return err
	}
	result := map[string]string{
		"email":        email,
		"auth_mode":    "jwt",
		"access_token": output.Mask(resp.AccessToken),
		"config":       a.configPath,
	}
	if mode == output.ModeJSON {
		return output.Render(a.out, result, mode)
	}
	return output.Render(a.out,
		fmt.Sprintf("登录成功：%s（access_token %s 已写入 %s）", email, output.Mask(resp.AccessToken), a.configPath),
		mode)
}

// encryptPassword RSA(PKCS#1 v1.5) 加密 "password@@token" 并 base64 编码。
//
// 明文格式与 admin/internal/handler/auth.go:142-149 严格对齐（服务端按 "@@" 切分
// 并校验后半段等于 rsa_token，防重放）。
func encryptPassword(pubKeyPEM, password, rsaToken string) (string, error) {
	pub, err := parseRSAPublicKeyPEM(pubKeyPEM)
	if err != nil {
		return "", err
	}
	cipher, err := rsa.EncryptPKCS1v15(rand.Reader, pub, []byte(password+"@@"+rsaToken))
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(cipher), nil
}

// parseRSAPublicKeyPEM 解析 PKIX/PKCS#1 的 RSA 公钥 PEM（与 admin 的 ParseRSAPublicKey 同口径）。
func parseRSAPublicKeyPEM(pubKeyPEM string) (*rsa.PublicKey, error) {
	block, _ := pem.Decode([]byte(pubKeyPEM))
	if block == nil {
		return nil, errors.New("公钥不是合法 PEM")
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		// 兼容 PKCS#1 形态
		if pkcs1, err2 := x509.ParsePKCS1PublicKey(block.Bytes); err2 == nil {
			return pkcs1, nil
		}
		return nil, fmt.Errorf("解析公钥失败：%w", err)
	}
	pub, ok := parsed.(*rsa.PublicKey)
	if !ok {
		return nil, errors.New("公钥不是 RSA 公钥")
	}
	return pub, nil
}

// newLogoutCmd contful logout（P1）。清掉本地 refresh_token / access_token。
func newLogoutCmd(a *appCtx) *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "退出登录（清除本地 refresh_token / access_token）",
		Args:  exactArgs(0),
		RunE: func(c *cobra.Command, args []string) error {
			return runLogout(a)
		},
	}
}

// runLogout 清本地会话凭据（API Token 不动 —— 那需要显式 `contful config set token ""`）。
func runLogout(a *appCtx) error {
	file, err := a.loadFile()
	if err != nil {
		return err
	}
	hadSession := file.AccessToken != "" || file.RefreshToken != ""
	next := &config.File{
		BaseURL: file.BaseURL,
		Token:   file.Token,
		SiteID:  file.SiteID,
		Output:  file.Output,
		Email:   file.Email,
	}
	if err := a.saveFile(next); err != nil {
		return err
	}
	a.cred = nil
	a.client = nil
	a.raw = nil

	mode, err := a.mode()
	if err != nil {
		return err
	}
	if mode == output.ModeJSON {
		return output.Render(a.out, map[string]any{
			"logged_out":    hadSession,
			"config":        a.configPath,
			"token_kept":    next.Token != "",
			"access_token":  "",
			"refresh_token": "",
		}, mode)
	}
	if !hadSession {
		return output.Render(a.out, "本地没有会话凭据（未做任何修改）", mode)
	}
	return output.Render(a.out, fmt.Sprintf("已退出登录（%s 里的 access_token / refresh_token 已清除）", a.configPath), mode)
}
