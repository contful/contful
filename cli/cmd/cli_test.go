// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// testToken 测试用 token（>8 字符，方便断言 token 前缀脱敏）。
const testToken = "ctf_test_abcdefgh"

// TestStatusJSONOnlyData status 的 --json 只输出 data 字段（没有 {code,msg,data} 信封）。
func TestStatusJSONOnlyData(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")

	code, out, errOut := runCLI(t, srv, cfg, "status", "--json")
	if code != 0 {
		t.Fatalf("status 应成功，退出码 %d，stderr=%s", code, errOut)
	}

	var payload map[string]any
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("stdout 不是合法 JSON：%v\n%s", err, out)
	}
	for _, forbidden := range []string{"code", "msg", "data"} {
		if _, ok := payload[forbidden]; ok {
			t.Fatalf("--json 不应输出信封字段 %q：%s", forbidden, out)
		}
	}
	if payload["site_id"] != "site-1" {
		t.Fatalf("site_id 不符：%v", payload["site_id"])
	}
	if payload["token_prefix"] != "ctf_test…" {
		t.Fatalf("token 应脱敏成前缀：%v", payload["token_prefix"])
	}
	if payload["admin_api"] != srv.URL+"/admin/api/v1" {
		t.Fatalf("admin_api 不符：%v", payload["admin_api"])
	}
	if payload["openapi"] != srv.URL+"/api/v1" {
		t.Fatalf("openapi 不符：%v", payload["openapi"])
	}
	if payload["auth_mode"] != "token" {
		t.Fatalf("auth_mode 不符：%v", payload["auth_mode"])
	}
	scopes, ok := payload["scopes"].([]any)
	if !ok || len(scopes) != 2 || scopes[0] != "read" || scopes[1] != "write_draft" {
		t.Fatalf("scopes 不符：%v", payload["scopes"])
	}
	if schemas, ok := payload["schemas"].(float64); !ok || schemas != 1 {
		t.Fatalf("schemas 数不符：%v", payload["schemas"])
	}
}

// TestStatusBaseURLForms base_url 四种写法都要能推导出同一对基地址（对齐 pkg/api 的 deriveBaseURLs）。
func TestStatusBaseURLForms(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")

	forms := []string{
		srv.URL,
		srv.URL + "/admin",
		srv.URL + "/admin/api/v1",
		srv.URL + "/api/v1",
	}
	for _, form := range forms {
		code, out, errOut := runCLI(t, srv, cfg, "status", "--json", "--base-url", form)
		if code != 0 {
			t.Fatalf("base_url=%q 应成功，退出码 %d，stderr=%s", form, code, errOut)
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(out), &payload); err != nil {
			t.Fatalf("base_url=%q 输出不是 JSON：%v", form, err)
		}
		if payload["admin_api"] != srv.URL+"/admin/api/v1" {
			t.Fatalf("base_url=%q 推导出的 admin_api 不符：%v", form, payload["admin_api"])
		}
		if payload["openapi"] != srv.URL+"/api/v1" {
			t.Fatalf("base_url=%q 推导出的 openapi 不符：%v", form, payload["openapi"])
		}
	}
}

// TestStatusTableMode 默认 table 模式包含关键信息项。
func TestStatusTableMode(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")

	code, out, errOut := runCLI(t, srv, cfg, "status")
	if code != 0 {
		t.Fatalf("status 应成功：%d %s", code, errOut)
	}
	for _, want := range []string{"BASE_URL", "SITE_ID", "TOKEN", "SCOPES", "SCHEMAS", "read,write_draft"} {
		if !strings.Contains(out, want) {
			t.Fatalf("table 输出缺少 %q：\n%s", want, out)
		}
	}
}

// TestExitCodeMapping 退出码：4xx→1、5xx→3、用法错误→2。
func TestExitCodeMapping(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")

	// 403 → 1，且错误首行是 `HTTP 403 <服务端 msg>`（不能简写成 forbidden）
	f.setFail(403, "token lacks required scope: publish (required by entry:publish)")
	code, _, errOut := runCLI(t, srv, cfg, "entry", "publish", "entry-1")
	if code != 1 {
		t.Fatalf("403 应退出码 1，实际 %d", code)
	}
	firstLine := strings.SplitN(strings.TrimSpace(errOut), "\n", 2)[0]
	if firstLine != "HTTP 403 token lacks required scope: publish (required by entry:publish)" {
		t.Fatalf("错误首行不符：%q", firstLine)
	}

	// 500 → 3
	f.setFail(500, "internal error")
	code, _, errOut = runCLI(t, srv, cfg, "entry", "get", "entry-1")
	if code != 3 {
		t.Fatalf("500 应退出码 3，实际 %d（stderr=%s）", code, errOut)
	}
	if !strings.Contains(errOut, "HTTP 500 internal error") {
		t.Fatalf("500 错误文案不符：%s", errOut)
	}

	// 401 → 1
	f.setFail(401, "invalid token")
	code, _, _ = runCLI(t, srv, cfg, "entry", "get", "entry-1")
	if code != 1 {
		t.Fatalf("401 应退出码 1，实际 %d", code)
	}
	f.clearFail()

	// 用法错误 → 2：参数个数不对
	code, _, errOut = runCLI(t, srv, cfg, "entry", "get")
	if code != 2 {
		t.Fatalf("缺参数应退出码 2，实际 %d（stderr=%s）", code, errOut)
	}
	// 用法错误 → 2：未知子命令
	code, _, _ = runCLI(t, srv, cfg, "nosuchcmd")
	if code != 2 {
		t.Fatalf("未知命令应退出码 2，实际 %d", code)
	}
	// 用法错误 → 2：未知 flag
	code, _, _ = runCLI(t, srv, cfg, "status", "--nope")
	if code != 2 {
		t.Fatalf("未知 flag 应退出码 2，实际 %d", code)
	}
	// 用法错误 → 2：export/import 互斥参数
	code, _, _ = runCLI(t, srv, cfg, "pull", "article", "--all")
	if code != 2 {
		t.Fatalf("<schema> 与 --all 同时给应退出码 2，实际 %d", code)
	}
}

// TestSiteConflictLocalInterception --site 与 token 绑定站点冲突：本地先报错、不发请求、退出码 1。
func TestSiteConflictLocalInterception(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")

	code, out, errOut := runCLI(t, srv, cfg, "status", "--site", "site-2")
	if code != 1 {
		t.Fatalf("站点冲突应退出码 1，实际 %d（stderr=%s）", code, errOut)
	}
	if !strings.Contains(errOut, "site mismatch") || !strings.Contains(errOut, "site-1") {
		t.Fatalf("冲突文案不符：%s", errOut)
	}
	if strings.TrimSpace(out) != "" {
		t.Fatalf("冲突时不应输出结果：%q", out)
	}
	// 只发出了 /tokens/self（学 token 站点），schemas 请求在本地被拦下
	if reqs := f.requestsOf("GET", "/admin/api/v1/content/schemas"); len(reqs) != 0 {
		t.Fatalf("冲突后不应再发 schemas 请求，实际 %d 次", len(reqs))
	}
	if total := f.totalRequests(); total != 1 {
		t.Fatalf("冲突时只应有 1 次请求（/tokens/self），实际 %d 次", total)
	}
}

// TestSiteConflictServerEnforced 服务端启用站点绑定校验时：--site 与 token 站点冲突
// 必须退出 1、把服务端的 site mismatch 文案透出，且**不把数据写进 stdout**。
//
// 断言刻意写成「总请求数 ≤ 1」：CLI 若在本地就拦下（0 次）通过，靠服务端 403 拦下（1 次）
// 也通过 —— 这条测的是对外契约（退出码 + 文案 + 不泄露数据），不锁定拦截位置。
func TestSiteConflictServerEnforced(t *testing.T) {
	f := newFakeAdmin(t)
	f.enforceSite = true
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")

	// 冲突：--site site-2 但 token 绑定 site-1
	before := f.totalRequests()
	code, out, errOut := runCLI(t, srv, cfg, "entry", "get", "entry-1", "--site", "site-2")
	if code != 1 {
		t.Fatalf("站点冲突应退出码 1，实际 %d（stderr=%s）", code, errOut)
	}
	if !strings.Contains(errOut, "site mismatch") {
		t.Fatalf("应透出 site mismatch 文案：%s", errOut)
	}
	if strings.TrimSpace(out) != "" {
		t.Fatalf("冲突时不应输出条目数据：%q", out)
	}
	if got := f.totalRequests() - before; got > 1 {
		t.Fatalf("冲突时不应有重试/多次请求，实际 %d 次", got)
	}

	// 一致：--site site-1 → 正常返回
	code, out, errOut = runCLI(t, srv, cfg, "entry", "get", "entry-1", "--site", "site-1", "--json")
	if code != 0 {
		t.Fatalf("--site 与 token 站点一致时应成功：%d（stderr=%s）", code, errOut)
	}
	if !strings.Contains(out, `"id": "entry-1"`) {
		t.Fatalf("应返回条目数据：%s", out)
	}

	// status 也走同一条站点规则（它先探 /tokens/self，冲突时由服务端 403 拦下）
	code, _, errOut = runCLI(t, srv, cfg, "status", "--site", "site-2")
	if code != 1 || !strings.Contains(errOut, "site mismatch") {
		t.Fatalf("status 冲突应退出码 1 且含 site mismatch：code=%d stderr=%s", code, errOut)
	}
}

// TestMCPCommandIsSkeleton E4 只落 MCP 命令骨架：--help 可用，serve 明确报 not implemented (E5)。
func TestMCPCommandIsSkeleton(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")

	code, out, errOut := runCLI(t, srv, cfg, "mcp", "--help")
	if code != 0 {
		t.Fatalf("mcp --help 应退出码 0，实际 %d（stderr=%s）", code, errOut)
	}
	if !strings.Contains(out, "serve") {
		t.Fatalf("mcp --help 应列出 serve 子命令：%s", out)
	}

	code, _, errOut = runCLI(t, srv, cfg, "mcp", "serve")
	if code == 0 {
		t.Fatal("mcp serve 在 E4 应返回非 0 退出码")
	}
	if !strings.Contains(errOut, "not implemented (E5)") {
		t.Fatalf("mcp serve 应提示 not implemented (E5)：%s", errOut)
	}
}

// TestConfigCommands config get/set/list 与错误键。
func TestConfigCommands(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "config.yaml")

	code, _, errOut := runCLI(t, nil, cfg, "config", "set", "base_url", "https://cms.example.com")
	if code != 0 {
		t.Fatalf("config set base_url 应成功：%d %s", code, errOut)
	}
	code, out, _ := runCLI(t, nil, cfg, "config", "get", "base_url")
	if code != 0 || strings.TrimSpace(out) != "https://cms.example.com" {
		t.Fatalf("config get base_url 不符：%d %q", code, out)
	}

	code, out, _ = runCLI(t, nil, cfg, "config", "set", "token", "ctf_super_secret_token")
	if code != 0 {
		t.Fatalf("config set token 应成功：%d", code)
	}
	if strings.Contains(out, "ctf_super_secret_token") {
		t.Fatalf("config set 的输出不应回显明文 token：%q", out)
	}

	code, out, _ = runCLI(t, nil, cfg, "config", "list")
	if code != 0 {
		t.Fatalf("config list 应成功：%d", code)
	}
	if strings.Contains(out, "ctf_super_secret_token") {
		t.Fatalf("config list 应脱敏：%s", out)
	}
	if !strings.Contains(out, "ctf_supe") {
		t.Fatalf("config list 应显示 token 前缀：%s", out)
	}
	if !strings.Contains(out, "base_url") {
		t.Fatalf("config list 应列出所有键：%s", out)
	}

	// 非法键 / 非法值 → 用法错误（退出码 2）
	if code, _, _ := runCLI(t, nil, cfg, "config", "get", "nope"); code != 2 {
		t.Fatalf("未知键应退出码 2，实际 %d", code)
	}
	if code, _, _ := runCLI(t, nil, cfg, "config", "set", "output", "yaml"); code != 2 {
		t.Fatalf("非法 output 应退出码 2，实际 %d", code)
	}

	// 配置文件 0600
	info, err := os.Stat(cfg)
	if err != nil {
		t.Fatalf("stat config: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("配置文件权限应为 0600，实际 %o", perm)
	}
}

// TestLoginRSAPlusMFAAndLogout login（RSA 加密密码 + MFA）与 logout。
func TestLoginRSAPlusMFAAndLogout(t *testing.T) {
	f := newFakeAdmin(t)
	f.mfaToken = "mfa-1"
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")

	code, out, errOut := runCLI(t, srv, cfg, "login", "--email", "a@b.c", "--password", f.password, "--mfa-code", f.mfaCode)
	if code != 0 {
		t.Fatalf("login 应成功：%d stderr=%s", code, errOut)
	}
	if !strings.Contains(out, "登录成功") {
		t.Fatalf("login 输出不符：%s", out)
	}
	// CLI 发的是 RSA 密文 + anti-replay token，服务端解出来是 password@@rsa_token
	if got := stringField(f.lastLoginBody, "rsa_token"); got != "rt-1" {
		t.Fatalf("rsa_token 不符：%q", got)
	}
	if got := stringField(f.lastLoginBody, "token_id"); got != "tid-1" {
		t.Fatalf("token_id 不符：%q", got)
	}
	if got := stringField(f.lastLoginBody, "password"); got != "" {
		t.Fatalf("不应发明文 password：%q", got)
	}

	// 配置里落的是 access_token / refresh_token
	raw, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if !strings.Contains(string(raw), "access_token: jwt-access-token") {
		t.Fatalf("access_token 未写入配置：\n%s", raw)
	}
	if !strings.Contains(string(raw), "refresh_token: jwt-refresh-token") {
		t.Fatalf("refresh_token 未写入配置：\n%s", raw)
	}

	// logout 清会话凭据
	code, _, errOut = runCLI(t, srv, cfg, "logout")
	if code != 0 {
		t.Fatalf("logout 应成功：%d %s", code, errOut)
	}
	raw, _ = os.ReadFile(cfg)
	if strings.Contains(string(raw), "access_token") || strings.Contains(string(raw), "refresh_token") {
		t.Fatalf("logout 后配置里仍有会话凭据：\n%s", raw)
	}
}

// TestLoginSMRejected 国密模式给明确提示（不引入 SM2 实现）。
func TestLoginSMRejected(t *testing.T) {
	f := newFakeAdmin(t)
	f.cryptoMode = "sm"
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")

	code, _, errOut := runCLI(t, srv, cfg, "login", "--email", "a@b.c", "--password", "x")
	if code != 2 {
		t.Fatalf("sm 模式应退出码 2（用法错误），实际 %d", code)
	}
	if !strings.Contains(errOut, "crypto_mode") || !strings.Contains(errOut, "API Token") {
		t.Fatalf("sm 模式的提示应说明改用 API Token：%s", errOut)
	}
}

// TestLoginWrongPassword 密码错误 → 401 → 退出码 1。
func TestLoginWrongPassword(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")

	code, _, errOut := runCLI(t, srv, cfg, "login", "--email", "a@b.c", "--password", "wrong-password")
	if code != 1 {
		t.Fatalf("密码错误应退出码 1，实际 %d", code)
	}
	if !strings.Contains(errOut, "HTTP 401") {
		t.Fatalf("错误文案不符：%s", errOut)
	}
}

// TestInitWritesConfigAndVerifies init 交互写配置 + 结束调 status。
func TestInitWritesConfigAndVerifies(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")

	code, out, errOut := runCLI(t, srv, cfg, "init", "--base-url", srv.URL, "--token", testToken, "--site", "site-1")
	if code != 0 {
		t.Fatalf("init 应成功：%d stderr=%s", code, errOut)
	}
	if !strings.Contains(out, "验证连通性") || !strings.Contains(out, "SCOPES") {
		t.Fatalf("init 结束应调用 status 验证：%s", out)
	}
	raw, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	for _, want := range []string{"base_url:", "token:", "site_id: site-1", "output: table"} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("配置里缺少 %q：\n%s", want, raw)
		}
	}
}

// TestInitDoesNotOverwriteByDefault 覆盖确认的默认值是「否」：空输入（直接回车 / 管道 EOF）
// 必须取消而不是把已有配置冲掉；--force 才覆盖。
func TestInitDoesNotOverwriteByDefault(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")

	if code, _, errOut := runCLI(t, srv, cfg, "init", "--base-url", srv.URL, "--token", testToken, "--site", "site-1"); code != 0 {
		t.Fatalf("首次 init 应成功：%d %s", code, errOut)
	}
	before, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}

	// 第二次 init，空 stdin（EOF）→ 覆盖确认取默认值 "n" → 取消，配置不变
	code, out, errOut := runCLI(t, srv, cfg, "init", "--base-url", "https://other.example.com", "--token", "ctf_other_zzzz")
	if code != 2 {
		t.Fatalf("默认应答应取消覆盖（退出码 2），实际 %d（out=%s err=%s）", code, out, errOut)
	}
	if !strings.Contains(out, "(y/N)") {
		t.Fatalf("提示应显示 (y/N)：%s", out)
	}
	after, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if string(before) != string(after) {
		t.Fatalf("取消后配置不应被修改：\n--- before ---\n%s\n--- after ---\n%s", before, after)
	}

	// --force 才覆盖
	code, _, errOut = runCLI(t, srv, cfg, "init", "--force", "--base-url", srv.URL, "--token", "ctf_other_zzzz")
	if code != 0 {
		t.Fatalf("--force 应成功：%d %s", code, errOut)
	}
	forced, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if !strings.Contains(string(forced), "ctf_other_zzzz") {
		t.Fatalf("--force 应覆盖配置：\n%s", forced)
	}
}
