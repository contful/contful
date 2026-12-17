// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestResolvePriority 凭据解析优先级（PRD §8.1）。
func TestResolvePriority(t *testing.T) {
	file := &File{
		BaseURL: "https://file.example.com",
		Token:   "ctf_file",
		SiteID:  "site-file",
		Output:  OutputTable,
	}

	tests := []struct {
		name    string
		flags   Flags
		env     Env
		file    *File
		want    Credential
		wantErr string
	}{
		{
			name:  "文件兜底",
			flags: Flags{},
			env:   Env{},
			file:  file,
			want:  Credential{BaseURL: "https://file.example.com", Token: "ctf_file", SiteID: "site-file", Output: "table"},
		},
		{
			name:  "env 覆盖文件",
			flags: Flags{},
			env:   Env{BaseURL: "https://env.example.com", Token: "ctf_env", SiteID: "site-env"},
			file:  file,
			want:  Credential{BaseURL: "https://env.example.com", Token: "ctf_env", SiteID: "site-env", Output: "table"},
		},
		{
			name:  "flag 覆盖 env 与文件",
			flags: Flags{BaseURL: "https://flag.example.com", Token: "ctf_flag", SiteID: "site-flag"},
			env:   Env{BaseURL: "https://env.example.com", Token: "ctf_env", SiteID: "site-env"},
			file:  file,
			want:  Credential{BaseURL: "https://flag.example.com", Token: "ctf_flag", SiteID: "site-flag", Output: "table"},
		},
		{
			name:  "--json 等价 --output json 且优先于 --output table",
			flags: Flags{Output: "table", JSON: true},
			file:  file,
			want:  Credential{BaseURL: "https://file.example.com", Token: "ctf_file", SiteID: "site-file", Output: "json"},
		},
		{
			name:  "site 缺省为空（用 token 绑定站点）",
			flags: Flags{},
			file:  &File{BaseURL: "https://x.example.com", Token: "ctf_x"},
			want:  Credential{BaseURL: "https://x.example.com", Token: "ctf_x", Output: "table"},
		},
		{
			name:  "只有 JWT 时走 jwt 通道",
			flags: Flags{},
			file:  &File{BaseURL: "https://x.example.com", AccessToken: "jwt-abc"},
			want:  Credential{BaseURL: "https://x.example.com", JWT: "jwt-abc", Output: "table"},
		},
		{
			name:    "没有 base_url 报错",
			flags:   Flags{Token: "ctf_x"},
			env:     Env{},
			file:    &File{},
			wantErr: "base_url is required",
		},
		{
			name:    "没有任何凭据报错",
			flags:   Flags{},
			env:     Env{},
			file:    &File{BaseURL: "https://x.example.com"},
			wantErr: "no credentials",
		},
		{
			name:    "非法 output 报错",
			flags:   Flags{BaseURL: "https://x.example.com", Token: "ctf_x", Output: "yaml"},
			wantErr: "unknown output mode",
		},
		{
			name:  "file 为 nil 也能解析（靠 flag）",
			flags: Flags{BaseURL: "https://x.example.com", Token: "ctf_x"},
			file:  nil,
			want:  Credential{BaseURL: "https://x.example.com", Token: "ctf_x", Output: "table"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Resolve(tc.flags, tc.env, tc.file)
			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("期望报错 %q，实际成功：%+v", tc.wantErr, got)
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("错误文案不含 %q：%v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("意外错误：%v", err)
			}
			if got != tc.want {
				t.Fatalf("凭据不符：\n got %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

// TestSaveLoadRoundTrip 配置文件读写往返（含 0600 权限）。
func TestSaveLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "config.yaml")

	original := &File{
		BaseURL:      "https://cms.example.com",
		Token:        "ctf_abcdefghijk",
		SiteID:       "11111111-1111-1111-1111-111111111111",
		Output:       OutputJSON,
		Email:        "a@b.c",
		AccessToken:  "at",
		RefreshToken: "rt",
	}
	if err := Save(path, original); err != nil {
		t.Fatalf("Save: %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("配置文件权限应为 0600，实际 %o", perm)
	}

	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if *loaded != *original {
		t.Fatalf("往返不一致：\n got %+v\nwant %+v", loaded, original)
	}
}

// TestLoadMissingFileIsNotAnError 文件不存在不算错误（首次 init 场景）。
func TestLoadMissingFileIsNotAnError(t *testing.T) {
	file, err := Load(filepath.Join(t.TempDir(), "not-exist.yaml"))
	if err != nil {
		t.Fatalf("Load 不应报错：%v", err)
	}
	if file == nil || *file != (File{}) {
		t.Fatalf("期望空配置，实际 %+v", file)
	}
}

// TestFileGetSet 配置键的白名单与校验。
func TestFileGetSet(t *testing.T) {
	file := &File{}
	if err := file.Set("base_url", " https://x.example.com "); err != nil {
		t.Fatalf("Set base_url: %v", err)
	}
	if file.BaseURL != "https://x.example.com" {
		t.Fatalf("base_url 未 trim：%q", file.BaseURL)
	}
	if err := file.Set("output", "json"); err != nil {
		t.Fatalf("Set output: %v", err)
	}
	if err := file.Set("output", "xml"); err == nil {
		t.Fatal("非法 output 应报错")
	}
	if err := file.Set("nope", "1"); err == nil {
		t.Fatal("未知键应报错")
	}
	if _, err := file.Get("nope"); err == nil {
		t.Fatal("未知键读取应报错")
	}
	value, err := file.Get("output")
	if err != nil || value != "json" {
		t.Fatalf("Get output = %q, %v", value, err)
	}
}

// TestDefaultPathEnvOverride CONTFUL_CONFIG 覆盖默认路径。
func TestDefaultPathEnvOverride(t *testing.T) {
	t.Setenv(EnvConfigPath, "/tmp/contful-test.yaml")
	path, err := DefaultPath()
	if err != nil {
		t.Fatalf("DefaultPath: %v", err)
	}
	if path != "/tmp/contful-test.yaml" {
		t.Fatalf("路径不符：%q", path)
	}

	t.Setenv(EnvConfigPath, "")
	path, err = DefaultPath()
	if err != nil {
		t.Fatalf("DefaultPath: %v", err)
	}
	if !strings.HasSuffix(path, filepath.Join(DirName, FileName)) {
		t.Fatalf("默认路径应在 ~/.contful/config.yaml，实际 %q", path)
	}
}

// TestEnvFromOS 生产路径读的是 CONTFUL_* 环境变量（cmd 层测试注入了 Env{}，
// 这里补上 EnvFromOS 本身的守卫，避免变量名写错而全链路无感）。
func TestEnvFromOS(t *testing.T) {
	t.Setenv(EnvBaseURL, "https://env.example.com")
	t.Setenv(EnvToken, "ctf_env_token")
	t.Setenv(EnvSiteID, "site-env")
	t.Setenv(EnvOutput, OutputJSON)

	env := EnvFromOS()
	if env.BaseURL != "https://env.example.com" || env.Token != "ctf_env_token" ||
		env.SiteID != "site-env" || env.Output != OutputJSON {
		t.Fatalf("EnvFromOS 读取不符：%+v", env)
	}

	// 环境变量确实能覆盖配置文件里的值（PRD §8.1：--token > CONTFUL_TOKEN > 文件）
	file := &File{BaseURL: "https://file.example.com", Token: "ctf_file", SiteID: "site-file", Output: OutputTable}
	cred, err := Resolve(Flags{}, env, file)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if cred.Token != "ctf_env_token" || cred.SiteID != "site-env" || cred.Output != OutputJSON {
		t.Fatalf("env 应覆盖文件：%+v", cred)
	}
}
