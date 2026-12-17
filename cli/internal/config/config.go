// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

// Package config 负责 ~/.contful/config.yaml 的读写与凭据解析优先级（PRD §8.1）。
//
// 优先级（定稿，可测）：
//
//	base_url : --base-url        > CONTFUL_BASE_URL > 配置文件 > 报错
//	token    : --token           > CONTFUL_TOKEN    > 配置文件 > 报错（除非配置文件里有 JWT）
//	site_id  : --site            > CONTFUL_SITE_ID  > 配置文件 > 空（= 用 token 绑定站点）
//	output   : --json/--output   > CONTFUL_OUTPUT   > 配置文件 > table
//
// 本包**不** import cli/internal/output（避免把"错误分类"这类 CLI 表现层概念塞进配置层）：
// 调用方（cmd）负责把这里返回的错误归类为用法错误（退出码 2）。
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	// DirName 配置目录名（~/.contful）。
	DirName = ".contful"
	// FileName 配置文件名。
	FileName = "config.yaml"

	// EnvConfigPath 覆盖配置文件路径的环境变量（测试 / 多环境切换用）。
	EnvConfigPath = "CONTFUL_CONFIG"
	// EnvBaseURL 站点根地址。
	EnvBaseURL = "CONTFUL_BASE_URL"
	// EnvToken API Token（ctf_ 前缀）。
	EnvToken = "CONTFUL_TOKEN"
	// EnvSiteID 站点 ID。
	EnvSiteID = "CONTFUL_SITE_ID"
	// EnvOutput 输出模式（table|json）。
	EnvOutput = "CONTFUL_OUTPUT"
	// EnvPassword login 的密码（避免命令行明文进 shell 历史）。
	EnvPassword = "CONTFUL_PASSWORD"
)

// 输出模式（对外契约，与 output.Mode 同值）。
const (
	OutputTable = "table"
	OutputJSON  = "json"
)

// keys 配置键白名单（config get/set 只接受这些键，未知键一律报错）。
var keys = []string{
	"base_url", "token", "site_id", "output", "email", "access_token", "refresh_token",
}

// File ~/.contful/config.yaml 的磁盘形态。
//
// 字段顺序即 YAML 输出顺序（yaml.v3 按 struct 字段顺序编码），保证「读到再写回」
// 不会产生无意义的 git diff。
type File struct {
	BaseURL      string `yaml:"base_url,omitempty"`
	Token        string `yaml:"token,omitempty"`
	SiteID       string `yaml:"site_id,omitempty"`
	Output       string `yaml:"output,omitempty"`
	Email        string `yaml:"email,omitempty"`
	AccessToken  string `yaml:"access_token,omitempty"`
	RefreshToken string `yaml:"refresh_token,omitempty"`
}

// Flags 全局命令行 flag（root persistent flags）。
type Flags struct {
	BaseURL string
	Token   string
	SiteID  string
	Output  string
	JSON    bool
}

// Env 环境变量快照（显式传入而非各处 os.Getenv，便于表驱动测试）。
type Env struct {
	BaseURL string
	Token   string
	SiteID  string
	Output  string
}

// EnvFromOS 从进程环境读 CONTFUL_* 变量。
func EnvFromOS() Env {
	return Env{
		BaseURL: os.Getenv(EnvBaseURL),
		Token:   os.Getenv(EnvToken),
		SiteID:  os.Getenv(EnvSiteID),
		Output:  os.Getenv(EnvOutput),
	}
}

// Credential 解析后的生效凭据（CLI 全程只用它构造 client）。
type Credential struct {
	// BaseURL 站点根地址（四种写法都接受，pkg/api 的 deriveBaseURLs 负责推导）。
	BaseURL string
	// Token API Token（ctf_ 前缀）；与 JWT 同时存在时 Token 优先（pkg/api 的既有语义）。
	Token string
	// JWT 会话令牌（contful login 写入）。
	JWT string
	// SiteID 站点 ID；空 = 用 token 绑定站点（Token 通道由服务端回填）。
	SiteID string
	// Output 输出模式，归一化为 table / json。
	Output string
	// Email login 写入的账号（仅展示用）。
	Email string
}

// DefaultPath 配置文件路径：$CONTFUL_CONFIG > ~/.contful/config.yaml。
func DefaultPath() (string, error) {
	if p := strings.TrimSpace(os.Getenv(EnvConfigPath)); p != "" {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, DirName, FileName), nil
}

// Load 读配置文件。**文件不存在不算错误**（返回空 File），便于首次 `contful init`。
func Load(path string) (*File, error) {
	file := &File{}
	if strings.TrimSpace(path) == "" {
		return file, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return file, nil
		}
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if strings.TrimSpace(string(raw)) == "" {
		return file, nil
	}
	if err := yaml.Unmarshal(raw, file); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return file, nil
}

// Save 写配置文件（目录 0700、文件 0600 —— 里面有 token 明文）。
func Save(path string, file *File) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("config: empty config path")
	}
	if file == nil {
		return errors.New("config: nil config file")
	}
	payload, err := yaml.Marshal(file)
	if err != nil {
		return fmt.Errorf("encode config: %w", err)
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("create config dir %s: %w", dir, err)
		}
	}
	body := "# Contful CLI 配置文件（由 `contful init` / `contful config set` 生成）\n" + string(payload)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// Keys 支持的配置键（只读副本，避免调用方改包内白名单）。
func Keys() []string {
	out := make([]string, len(keys))
	copy(out, keys)
	return out
}

// Get 按键取值（未知键报错）。
func (f *File) Get(key string) (string, error) {
	if f == nil {
		f = &File{}
	}
	switch strings.TrimSpace(key) {
	case "base_url":
		return f.BaseURL, nil
	case "token":
		return f.Token, nil
	case "site_id":
		return f.SiteID, nil
	case "output":
		return f.Output, nil
	case "email":
		return f.Email, nil
	case "access_token":
		return f.AccessToken, nil
	case "refresh_token":
		return f.RefreshToken, nil
	default:
		return "", fmt.Errorf("unknown config key %q (supported: %s)", key, strings.Join(keys, ", "))
	}
}

// Set 按键赋值（校验 output 取值；未知键报错）。
func (f *File) Set(key, value string) error {
	if f == nil {
		return errors.New("config: nil config file")
	}
	value = strings.TrimSpace(value)
	switch strings.TrimSpace(key) {
	case "base_url":
		f.BaseURL = value
	case "token":
		f.Token = value
	case "site_id":
		f.SiteID = value
	case "output":
		mode, err := normalizeOutput(value)
		if err != nil {
			return err
		}
		f.Output = mode
	case "email":
		f.Email = value
	case "access_token":
		f.AccessToken = value
	case "refresh_token":
		f.RefreshToken = value
	default:
		return fmt.Errorf("unknown config key %q (supported: %s)", key, strings.Join(keys, ", "))
	}
	return nil
}

// normalizeOutput 归一化输出模式；空串 → table。
func normalizeOutput(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", OutputTable:
		return OutputTable, nil
	case OutputJSON:
		return OutputJSON, nil
	default:
		return "", fmt.Errorf("unknown output mode %q (want table or json)", raw)
	}
}

// Resolve 按「flag > env > 配置文件 > 报错」的优先级合成生效凭据（arch §15.1 E4 关键签名）。
//
// file 可为 nil（= 没有配置文件）。
func Resolve(flags Flags, env Env, file *File) (Credential, error) {
	if file == nil {
		file = &File{}
	}
	cred := Credential{}

	// base_url
	cred.BaseURL = firstNonEmpty(flags.BaseURL, env.BaseURL, file.BaseURL)
	if cred.BaseURL == "" {
		return cred, errors.New("base_url is required: pass --base-url, set " + EnvBaseURL + ", or run `contful init`")
	}

	// 凭据：--token > CONTFUL_TOKEN > 配置文件 token > 配置文件 access_token（JWT）> 报错
	token := firstNonEmpty(flags.Token, env.Token, file.Token)
	switch {
	case token != "":
		cred.Token = token
	case file.AccessToken != "":
		cred.JWT = file.AccessToken
	default:
		return cred, errors.New("no credentials: pass --token, set " + EnvToken + ", run `contful init`, or `contful login`")
	}

	// site_id：--site > CONTFUL_SITE_ID > 配置文件 > 空（token 绑定站点）
	cred.SiteID = firstNonEmpty(flags.SiteID, env.SiteID, file.SiteID)

	// output：--json（等价 --output json）> --output > CONTFUL_OUTPUT > 配置文件 > table
	rawOutput := firstNonEmpty(flags.Output, env.Output, file.Output)
	if flags.JSON {
		rawOutput = OutputJSON
	}
	mode, err := normalizeOutput(rawOutput)
	if err != nil {
		return cred, err
	}
	cred.Output = mode

	cred.Email = file.Email
	return cred, nil
}

// firstNonEmpty 返回第一个非空（trim 后）的字符串。
func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
