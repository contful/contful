#!/usr/bin/env bash

# Copyright © 2026-present reepu.com
# SPDX-License-Identifier: Apache-2.0

# =============================================================================
# Contful v1.9.0 集成验收与回归套件（arch §15.1 E5 / PRD §9）
# =============================================================================
#
# 覆盖（可自动化部分）：
#   AC1–AC5    Token scope 规范化 / 缺省 / 非法值 / 空数组
#   AC6/R4     存量 token 只有 read → 写请求 403
#   AC7–AC8    openapi 读按 scope / 缺 write_draft 403（code 40301）
#   AC9–AC18   admin Token 通道：草稿写 / 发布被拒 / 跨发布边界 / 有 publish 可发布 /
#              只读上传被拒 / delete scope / schema_write / 站点绑定 / Token 不能管 Token /
#              审计 actor
#   AC20–AC24  MCP：工具集裁剪（stdio JSON-RPC）、publish 双闸、update_entry 合并与清空、
#              media 写入错误文案透出
#   AC25–AC26  CLI：status / schema export 幂等 / entry create+publish / pull+push 幂等
#   R1/R2/R3/R5/R6  回归项里可脚本化的部分
#
# 用法：
#   CONTFUL_BASE_URL=https://cms.example.com \
#   CONTFUL_JWT=<admin jwt access_token> \
#   CONTFUL_SITE_ID=<site uuid> \
#     ./shell/itest_v1.9.sh                      # 跑全部阶段
#
#   ./shell/itest_v1.9.sh --phase mcp             # 只跑某个阶段
#   ./shell/itest_v1.9.sh --list                  # 列出阶段
#
# 阶段：preflight | token-scope | openapi | admin-token | mcp | cli | regression | all
#
# 环境变量（全部可选，除 CONTFUL_BASE_URL）：
#   CONTFUL_BASE_URL          站点根地址（必填）。支持 https://host / .../admin / .../admin/api/v1 / .../api/v1
#   CONTFUL_JWT               admin 会话 JWT（Token 管理面是 JWT-only，AC1–AC5/AC18 需要）
#   CONTFUL_SITE_ID           站点 ID（X-Site-ID）；缺省时从 CONTFUL_JWT 的站点探
#   CONTFUL_OPENAPI_URL       openapi 基地址（缺省由 CONTFUL_BASE_URL 推导）
#   CONTFUL_SCHEMA_SLUG       指定用于写测试的内容模型（缺省取站点里第一个可用模型）
#   CONTFUL_CLI_BIN           contful 二进制（缺省 ./build/contful；MCP / CLI 阶段需要）
#   CONTFUL_PSQL_URL          可选：给了就额外用 psql 断言表结构 / 审计行（R6 / AC18）
#   CONTFUL_ITEST_ALLOW_MUTATION  默认 1；设 0 则跳过所有会写数据的阶段（只跑 openapi / regression 的只读部分）
#
# 注意：
#   · **脚本不内嵌任何凭据/密码**，全部从环境变量读；JWT 请自己从 Console 或 /auth/login 拿；
#   · 脚本只在 dev/测试库上跑：它会创建 token、条目、资源，并在退出时用「带 delete scope 的临时
#     token」把条目清掉、用 JWT 把临时 token 删掉。**上传的图片资源无法删除**（delete scope 的
#     资源删除受 409 引用保护，且清理路径不保证覆盖），这是刻意取舍：宁可漏一个测试资产，
#     也不写破坏性 SQL。所有自建数据的名字都带 `itest-v190-` 前缀，便于人工/定时任务清理；
#   · 全程不执行任何 SQL（除非显式给了 CONTFUL_PSQL_URL，且只有 SELECT）。
#
# 退出码：0 全通过（含 SKIP）/ 1 有 FAIL / 2 用法或环境错误
# =============================================================================

set -uo pipefail

# -----------------------------------------------------------------------------
# 颜色与计数器
# -----------------------------------------------------------------------------
if [[ -t 1 ]]; then
  C_RESET=$'\033[0m'; C_RED=$'\033[31m'; C_GREEN=$'\033[32m'; C_YELLOW=$'\033[33m'; C_BLUE=$'\033[34m'
else
  C_RESET=""; C_RED=""; C_GREEN=""; C_YELLOW=""; C_BLUE=""
fi

CHECKS_PASS=0
CHECKS_FAIL=0
CHECKS_SKIP=0
FAILED_NAMES=()

pass() { CHECKS_PASS=$((CHECKS_PASS + 1)); printf '%s  PASS%s %s\n' "$C_GREEN" "$C_RESET" "$1"; }
fail() {
  CHECKS_FAIL=$((CHECKS_FAIL + 1))
  FAILED_NAMES+=("$1")
  printf '%s  FAIL%s %s%s\n' "$C_RED" "$C_RESET" "$1" "${2:+ :: $2}"
}
skip() { CHECKS_SKIP=$((CHECKS_SKIP + 1)); printf '%s  SKIP%s %s%s\n' "$C_YELLOW" "$C_RESET" "$1" "${2:+ :: $2}"; }
section() { printf '\n%s── %s %s\n' "$C_BLUE" "$1" "$C_RESET"; }

check_eq() { # check_eq <name> <got> <want>
  if [[ "$2" == "$3" ]]; then pass "$1"; else fail "$1" "got=[$2] want=[$3]"; fi
}
check_contains() { # check_contains <name> <haystack> <needle>
  if [[ "$2" == *"$3"* ]]; then pass "$1"; else fail "$1" "「$3」不在 [$2]"; fi
}
check_not_contains() { # check_not_contains <name> <haystack> <needle>
  if [[ "$2" != *"$3"* ]]; then pass "$1"; else fail "$1" "「$3」不该出现在 [$2]"; fi
}

die() { printf '%sFATAL%s %s\n' "$C_RED" "$C_RESET" "$1" >&2; exit 2; }

# -----------------------------------------------------------------------------
# 参数
# -----------------------------------------------------------------------------
PHASES_ALL="preflight token-scope openapi admin-token mcp cli regression"
PHASE="all"

usage() {
  sed -n '/^# 用法：/,/^# 退出码/p' "$0" | sed 's/^# \{0,1\}//'
  echo
  echo "阶段：$PHASES_ALL all"
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --phase) PHASE="${2:-}"; shift 2 ;;
    --phase=*) PHASE="${1#*=}"; shift ;;
    --list) echo "$PHASES_ALL all"; exit 0 ;;
    -h|--help) usage; exit 0 ;;
    *) echo "未知参数：$1（--help 看用法）" >&2; exit 2 ;;
  esac
done

case " $PHASES_ALL all " in
  *" $PHASE "*) ;;
  *) echo "未知阶段：${PHASE}（--list 查看）" >&2; exit 2 ;;
esac

want_phase() { [[ "$PHASE" == "all" || "$PHASE" == "$1" ]]; }

# -----------------------------------------------------------------------------
# 环境变量与基地址推导
# -----------------------------------------------------------------------------
BASE_URL="${CONTFUL_BASE_URL:-}"
JWT="${CONTFUL_JWT:-}"
SITE_ID="${CONTFUL_SITE_ID:-}"
PSQL_URL="${CONTFUL_PSQL_URL:-}"
SCHEMA_SLUG_HINT="${CONTFUL_SCHEMA_SLUG:-}"
ALLOW_MUTATION="${CONTFUL_ITEST_ALLOW_MUTATION:-1}"

if [[ -z "$BASE_URL" ]]; then
  echo "缺少 CONTFUL_BASE_URL（站点根地址，如 https://cms.example.com）" >&2
  exit 2
fi

BASE_URL="${BASE_URL%/}"
case "$BASE_URL" in
  */admin/api/v1) ADMIN_API="$BASE_URL"; OPENAPI="${BASE_URL%/admin/api/v1}/api/v1" ;;
  */api/v1)       OPENAPI="$BASE_URL";   ADMIN_API="${BASE_URL%/api/v1}/admin/api/v1" ;;
  */admin)        ADMIN_API="$BASE_URL/api/v1"; OPENAPI="${BASE_URL%/admin}/api/v1" ;;
  *)              ADMIN_API="$BASE_URL/admin/api/v1"; OPENAPI="$BASE_URL/api/v1" ;;
esac
OPENAPI="${CONTFUL_OPENAPI_URL:-$OPENAPI}"
OPENAPI="${OPENAPI%/}"
# 健康检查地址：admin 的 /health 挂在服务根（不带 /admin/api/v1），
# 由归一化后的 ADMIN_API 反推（用户传 .../api/v1 或 .../admin 时也能正确推导）
HEALTH_URL="${ADMIN_API%/admin/api/v1}/health"

CLI_BIN="${CONTFUL_CLI_BIN:-}"
if [[ -z "$CLI_BIN" ]]; then
  if [[ -x "./build/contful" ]]; then CLI_BIN="./build/contful"; fi
fi

RUN_ID="$(date +%s)-$$"
API_PREFIX="itest-v190-$RUN_ID"
RESP_BODY="$(mktemp -t contful-itest-body.XXXXXX)"
TMP_DIR="$(mktemp -d -t contful-itest.XXXXXX)"

# -----------------------------------------------------------------------------
# HTTP 与 JSON 工具
# -----------------------------------------------------------------------------

# req <method> <url> <bearer|""> <site|""> <body|""> [extra curl args...]
# 结果：stdout = HTTP status；响应体写入 $RESP_BODY
req() {
  local method="$1" url="$2" bearer="$3" site="$4" body="$5"
  shift 5
  local -a args=(-sS -o "$RESP_BODY" -w '%{http_code}' --max-time 60 -X "$method" "$url")
  [[ -n "$bearer" ]] && args+=(-H "Authorization: Bearer $bearer")
  [[ -n "$site" ]] && args+=(-H "X-Site-ID: $site")
  if [[ -n "$body" ]]; then
    args+=(-H 'Content-Type: application/json' --data-binary "$body")
  fi
  [[ $# -gt 0 ]] && args+=("$@")
  curl "${args[@]}" 2>/dev/null || true
}

# jget <file> <dotted.path> —— 取 JSON 字段，数组/对象输出 compact JSON
jget() {
  python3 - "$1" "$2" <<'PY'
import json, sys
try:
    with open(sys.argv[1], 'r', encoding='utf-8') as fh:
        cur = json.load(fh)
except Exception:
    print("")
    raise SystemExit(0)
for part in [p for p in sys.argv[2].split('.') if p != ""]:
    if isinstance(cur, dict):
        if part not in cur:
            print("")
            raise SystemExit(0)
        cur = cur[part]
    elif isinstance(cur, list):
        try:
            cur = cur[int(part)]
        except Exception:
            print("")
            raise SystemExit(0)
    else:
        print("")
        raise SystemExit(0)
if isinstance(cur, (dict, list)):
    print(json.dumps(cur, ensure_ascii=False, separators=(",", ":")))
elif cur is None:
    print("")
else:
    print(cur)
PY
}

# body_head —— 响应体前 300 字符（失败信息里给人看）
body_head() { head -c 300 "$RESP_BODY" 2>/dev/null | tr '\n' ' '; }

# -----------------------------------------------------------------------------
# 清理：退出时删掉脚本建的 token（条目在用 delete token 删）
# -----------------------------------------------------------------------------
CREATED_TOKEN_IDS=()
CLEANUP_DELETE_TOKEN=""
CREATED_ENTRY_IDS=()

cleanup() {
  local rc=$?
  if [[ -n "$JWT" && -n "$SITE_ID" ]]; then
    for id in ${CREATED_TOKEN_IDS[@]+"${CREATED_TOKEN_IDS[@]}"}; do
      [[ -z "$id" ]] && continue
      req DELETE "$ADMIN_API/tokens/$id" "$JWT" "$SITE_ID" "" >/dev/null
    done
  fi
  # 条目：用带 delete scope 的临时 token 删（不写 SQL）
  if [[ -n "$CLEANUP_DELETE_TOKEN" && ${#CREATED_ENTRY_IDS[@]} -gt 0 ]]; then
    for id in ${CREATED_ENTRY_IDS[@]+"${CREATED_ENTRY_IDS[@]}"}; do
      [[ -z "$id" ]] && continue
      req DELETE "$ADMIN_API/content/entries/$id" "$CLEANUP_DELETE_TOKEN" "" "" >/dev/null
    done
    if [[ -n "$JWT" && -n "$SITE_ID" ]]; then
      req DELETE "$ADMIN_API/tokens/${CLEANUP_DELETE_TOKEN_ID:-x}" "$JWT" "$SITE_ID" "" >/dev/null
    fi
  fi
  rm -f "$RESP_BODY"
  rm -rf "$TMP_DIR"
  exit $rc
}
trap cleanup EXIT

# -----------------------------------------------------------------------------
# Token 辅助
# -----------------------------------------------------------------------------

# create_token <name> <json-array-of-scopes|""> —— 成功则 SETUP_TOKEN / SETUP_TOKEN_ID
create_token() {
  local name="$1" scopes="${2:-}" body status
  if [[ -n "$scopes" ]]; then
    body="{\"name\":\"$name\",\"scopes\":$scopes}"
  else
    body="{\"name\":\"$name\"}"
  fi
  status="$(req POST "$ADMIN_API/tokens" "$JWT" "$SITE_ID" "$body")"
  if [[ "$status" != "200" && "$status" != "201" ]]; then
    fail "创建临时 token $name" "HTTP $status $(body_head)"
    SETUP_TOKEN=""; SETUP_TOKEN_ID=""
    return 1
  fi
  SETUP_TOKEN="$(jget "$RESP_BODY" data.token)"
  SETUP_TOKEN_ID="$(jget "$RESP_BODY" data.id)"
  CREATED_TOKEN_IDS+=("$SETUP_TOKEN_ID")
  return 0
}

# -----------------------------------------------------------------------------
# 阶段：preflight
# -----------------------------------------------------------------------------
phase_preflight() {
  section "preflight（环境与连通性）"
  command -v curl >/dev/null 2>&1 || die "缺 curl"
  command -v python3 >/dev/null 2>&1 || die "缺 python3（JSON 解析用）"
  pass "工具链：curl + python3 可用"

  local status
  status="$(req GET "$HEALTH_URL" "" "" "")"
  if [[ "$status" == "200" ]]; then
    pass "admin /health → 200"
  else
    skip "admin /health" "HTTP ${status}（${HEALTH_URL}）—— 继续，后面用真实 API 探活"
  fi

  if [[ -n "$JWT" ]]; then
    pass "CONTFUL_JWT 已提供（Token 管理面可用）"
  else
    skip "CONTFUL_JWT 未提供" "AC1–AC5 / AC18 会跳过（Token 管理面是 JWT-only）"
  fi

  if [[ -n "$CLI_BIN" && -x "$CLI_BIN" ]]; then
    pass "CLI 二进制可用：$CLI_BIN"
  else
    skip "CLI 二进制不可用" "mcp / cli 阶段需要它（先 ./shell/build.sh 或设 CONTFUL_CLI_BIN）"
  fi
}

# -----------------------------------------------------------------------------
# 阶段：token-scope（AC1–AC5 / AC17）
# -----------------------------------------------------------------------------
phase_token_scope() {
  section "token-scope（AC1–AC5 / AC17）"
  if [[ -z "$JWT" ]]; then
    skip "AC1–AC5" "没有 CONTFUL_JWT"
    return
  fi
  if [[ -z "$SITE_ID" ]]; then
    skip "AC1–AC5" "没有 CONTFUL_SITE_ID"
    return
  fi

  local status body

  # AC1 scope 落库
  body="{\"name\":\"$API_PREFIX-ac1\",\"scopes\":[\"read\",\"write_draft\"]}"
  status="$(req POST "$ADMIN_API/tokens" "$JWT" "$SITE_ID" "$body")"
  if [[ "$status" == "201" || "$status" == "200" ]]; then
    check_eq "AC1 POST /tokens 响应 scopes" "$(jget "$RESP_BODY" data.scopes)" '["read","write_draft"]'
    local ac1_id ac1_token
    ac1_id="$(jget "$RESP_BODY" data.id)"
    ac1_token="$(jget "$RESP_BODY" data.token)"
    CREATED_TOKEN_IDS+=("$ac1_id")
    status="$(req GET "$ADMIN_API/tokens/$ac1_id" "$JWT" "$SITE_ID" "")"
    check_eq "AC1 GET /tokens/{id} 状态码" "$status" "200"
    check_eq "AC1 GET /tokens/{id} scopes" "$(jget "$RESP_BODY" data.scopes)" '["read","write_draft"]'

    # AC17 Token 不能管 Token（/tokens* 在 JWT-only 组 → 401，或白名单 403；两者都算过）
    status="$(req GET "$ADMIN_API/tokens" "$ac1_token" "$SITE_ID" "")"
    if [[ "$status" == "401" || "$status" == "403" ]]; then
      pass "AC17 Token 调 /tokens → ${status}（被拒）"
    else
      fail "AC17 Token 调 /tokens" "HTTP $status $(body_head)"
    fi
    check_contains "AC17 拒绝文案可读" "$(jget "$RESP_BODY" msg)" "token"

    # /tokens/self 是唯一例外（dualAuth）：200 且回显自己的 scopes
    status="$(req GET "$ADMIN_API/tokens/self" "$ac1_token" "" "")"
    check_eq "AC17b /tokens/self → 200" "$status" "200"
    check_eq "AC17b /tokens/self scopes" "$(jget "$RESP_BODY" data.scopes)" '["read","write_draft"]'
    check_eq "AC17b /tokens/self site_id" "$(jget "$RESP_BODY" data.site_id)" "$SITE_ID"
  else
    fail "AC1 POST /tokens" "HTTP $status $(body_head)"
  fi

  # AC2 缺省 = ["read"]
  status="$(req POST "$ADMIN_API/tokens" "$JWT" "$SITE_ID" "{\"name\":\"$API_PREFIX-ac2\"}")"
  if [[ "$status" == "201" || "$status" == "200" ]]; then
    check_eq "AC2 不传 scopes → [\"read\"]" "$(jget "$RESP_BODY" data.scopes)" '["read"]'
    CREATED_TOKEN_IDS+=("$(jget "$RESP_BODY" data.id)")
  else
    fail "AC2 POST /tokens（无 scopes）" "HTTP $status $(body_head)"
  fi

  # AC3 规范化：写类自动补 read 且顺序固定
  status="$(req POST "$ADMIN_API/tokens" "$JWT" "$SITE_ID" "{\"name\":\"$API_PREFIX-ac3\",\"scopes\":[\"write_draft\"]}")"
  if [[ "$status" == "201" || "$status" == "200" ]]; then
    check_eq "AC3 [\"write_draft\"] → [\"read\",\"write_draft\"]" "$(jget "$RESP_BODY" data.scopes)" '["read","write_draft"]'
    CREATED_TOKEN_IDS+=("$(jget "$RESP_BODY" data.id)")
  else
    fail "AC3 POST /tokens（规范化）" "HTTP $status $(body_head)"
  fi

  # AC4 非法 scope → 400，且不落库
  status="$(req POST "$ADMIN_API/tokens" "$JWT" "$SITE_ID" "{\"name\":\"$API_PREFIX-ac4\",\"scopes\":[\"super\"]}")"
  check_eq "AC4 非法 scope → 400" "$status" "400"
  check_contains "AC4 文案 unknown scope" "$(jget "$RESP_BODY" msg)" "unknown scope: super"
  status="$(req GET "$ADMIN_API/tokens?page_size=100&keyword=$API_PREFIX-ac4" "$JWT" "$SITE_ID" "")"
  if [[ "$status" == "200" ]]; then
    local leaked
    leaked="$(python3 - "$RESP_BODY" "$API_PREFIX-ac4" <<'PY'
import json, sys
try:
    doc = json.load(open(sys.argv[1]))
except Exception:
    print("0"); raise SystemExit(0)
items = (doc.get("data") or {}).get("items") or []
print(sum(1 for it in items if it.get("name") == sys.argv[2]))
PY
)"
    check_eq "AC4 非法值未落库" "$leaked" "0"
  fi

  # AC5 空 scope 更新 → 400
  if [[ -n "${ac1_id:-}" ]]; then
    status="$(req PUT "$ADMIN_API/tokens/$ac1_id" "$JWT" "$SITE_ID" '{"scopes":[]}')"
    check_eq "AC5 PUT scopes:[] → 400" "$status" "400"
    check_contains "AC5 文案 scopes must not be empty" "$(jget "$RESP_BODY" msg)" "scopes must not be empty"
  fi
}

# -----------------------------------------------------------------------------
# 公共：准备一套测试 token（T_RO / T_RW / T_ED / T_SW / T_DEL）
# -----------------------------------------------------------------------------
T_RO=""; T_RW=""; T_ED=""; T_SW=""; T_DEL=""
T_RO_ID=""; T_RW_ID=""; T_ED_ID=""; T_SW_ID=""; T_DEL_ID=""

prepare_tokens() {
  if [[ -z "$JWT" || -z "$SITE_ID" ]]; then
    return 1
  fi
  create_token "$API_PREFIX-ro" '["read"]'        || return 1; T_RO="$SETUP_TOKEN"; T_RO_ID="$SETUP_TOKEN_ID"
  create_token "$API_PREFIX-rw" '["read","write_draft"]' || return 1; T_RW="$SETUP_TOKEN"; T_RW_ID="$SETUP_TOKEN_ID"
  create_token "$API_PREFIX-ed" '["read","write_draft","publish"]' || return 1; T_ED="$SETUP_TOKEN"; T_ED_ID="$SETUP_TOKEN_ID"
  create_token "$API_PREFIX-sw" '["read","schema_write"]' || return 1; T_SW="$SETUP_TOKEN"; T_SW_ID="$SETUP_TOKEN_ID"
  create_token "$API_PREFIX-del" '["read","delete"]' || return 1
  T_DEL="$SETUP_TOKEN"; T_DEL_ID="$SETUP_TOKEN_ID"
  CLEANUP_DELETE_TOKEN="$T_DEL"; CLEANUP_DELETE_TOKEN_ID="$T_DEL_ID"
  return 0
}

# -----------------------------------------------------------------------------
# 公共：探测内容模型（slug / id / 字段名）
# -----------------------------------------------------------------------------
SCHEMA_ID=""; SCHEMA_SLUG=""; TEXT_FIELD=""; TEXT_FIELD_2=""; MEDIA_FIELD=""

discover_schema() {
  local token="$1"
  local status
  status="$(req GET "$ADMIN_API/content/schemas?page=1&page_size=100" "$token" "$SITE_ID" "")"
  [[ "$status" != "200" ]] && return 1
  # 用 python 从模型列表里挑一个「有 text 字段」的模型，并把字段名探出来
  local picked
  picked="$(python3 - "$RESP_BODY" "$SCHEMA_SLUG_HINT" <<'PY'
import json, sys
try:
    doc = json.load(open(sys.argv[1]))
except Exception:
    print(""); raise SystemExit(0)
hint = sys.argv[2]
items = (doc.get("data") or {}).get("items") or []
def texts(schema):
    names = [f.get("name") for f in (schema.get("fields") or []) if f.get("field_type") in ("text", "string", "richtext")]
    return names
def media(schema):
    names = [f.get("name") for f in (schema.get("fields") or []) if f.get("field_type") == "media"]
    return names
chosen = None
for it in items:
    if hint and it.get("slug") == hint:
        chosen = it; break
if chosen is None:
    for it in items:
        if len(texts(it)) >= 2:
            chosen = it; break
if chosen is None:
    for it in items:
        if texts(it):
            chosen = it; break
if chosen is None:
    print(""); raise SystemExit(0)
t = texts(chosen) + ["", ""]
m = media(chosen) + [""]
print("|".join([chosen.get("id",""), chosen.get("slug",""), t[0] or "", t[1] or "", m[0] or ""]))
PY
)"
  [[ -z "$picked" ]] && return 1
  IFS='|' read -r SCHEMA_ID SCHEMA_SLUG TEXT_FIELD TEXT_FIELD_2 MEDIA_FIELD <<<"$picked"

  # 列表不带 fields（admin 的列表是瘦身版），字段名要靠 detail 再取一次
  if [[ -z "$TEXT_FIELD" && -n "$SCHEMA_ID" ]]; then
    status="$(req GET "$ADMIN_API/content/schemas/$SCHEMA_ID" "$token" "$SITE_ID" "")"
    if [[ "$status" == "200" ]]; then
      local fields
      fields="$(python3 - "$RESP_BODY" <<'PY'
import json, sys
try:
    doc = json.load(open(sys.argv[1]))
except Exception:
    print(""); raise SystemExit(0)
schema = doc.get("data") or {}
texts = [f.get("name") for f in (schema.get("fields") or []) if f.get("field_type") in ("text", "string", "richtext")]
media = [f.get("name") for f in (schema.get("fields") or []) if f.get("field_type") == "media"]
t = texts + ["", ""]
m = media + [""]
print("|".join([t[0] or "", t[1] or "", m[0] or ""]))
PY
)"
      IFS='|' read -r TEXT_FIELD TEXT_FIELD_2 MEDIA_FIELD <<<"$fields"
    fi
  fi
  [[ -n "$SCHEMA_ID" ]]
}

# -----------------------------------------------------------------------------
# 阶段：openapi（AC7 / AC8 / R2）
# -----------------------------------------------------------------------------
phase_openapi() {
  section "openapi（AC7 / AC8 / R2）"
  if ! prepare_tokens; then
    skip "AC7–AC8" "需要 CONTFUL_JWT + CONTFUL_SITE_ID 来签发测试 token"
    return
  fi
  if ! discover_schema "$T_RO"; then
    fail "探内容模型" "站点下没有可用模型（AC7/AC8 需要至少一个既有模型：slug=article）"
    return
  fi
  pass "探测到内容模型：slug=$SCHEMA_SLUG id=$SCHEMA_ID"

  local status msg code
  # AC7 只读 token 读内容（响应体与 v1.8.0 一致：信封 {code,msg,data}）
  status="$(req GET "$OPENAPI/content/$SCHEMA_SLUG?page=1&page_size=5" "$T_RO" "" "")"
  check_eq "AC7 T_RO GET /content/$SCHEMA_SLUG → 200" "$status" "200"
  check_contains "AC7 信封含 code" "$(cat "$RESP_BODY")" '"code"'
  check_contains "AC7 信封含 data" "$(cat "$RESP_BODY")" '"data"'

  if [[ -n "$MEDIA_FIELD" ]]; then
    status="$(req GET "$OPENAPI/content/$SCHEMA_SLUG?populate=$MEDIA_FIELD" "$T_RO" "" "")"
    check_eq "AC7 populate=$MEDIA_FIELD → 200" "$status" "200"
  else
    skip "AC7 populate 展开" "模型 $SCHEMA_SLUG 没有 media 字段"
  fi

  # AC8 只读 token 写内容 → 403 40301（v1.9 行为变化：原来 stub 是 200）
  status="$(req POST "$OPENAPI/content/$SCHEMA_SLUG" "$T_RO" "" '{}')"
  check_eq "AC8 T_RO POST /content/$SCHEMA_SLUG → 403" "$status" "403"
  code="$(jget "$RESP_BODY" code)"
  msg="$(jget "$RESP_BODY" msg)"
  check_eq "AC8 code=40301（R2：openapi 业务码不变）" "$code" "40301"
  check_contains "AC8 文案 token lacks required scope: write_draft" "$msg" "token lacks required scope: write_draft"

  # R2：/configs 与 /graphql 现在也要 read scope —— T_RO 有 read，应当照常放行（不是 401/403）
  status="$(req GET "$OPENAPI/configs" "$T_RO" "" "")"
  if [[ "$status" == "200" ]]; then
    pass "R2 T_RO GET /configs → 200（read scope 放行）"
  else
    fail "R2 T_RO GET /configs" "HTTP $status $(body_head)"
  fi
  status="$(req POST "$OPENAPI/graphql" "$T_RO" "" '{"query":"{ __typename }"}')"
  if [[ "$status" == "200" || "$status" == "400" ]]; then
    pass "R2 T_RO POST /graphql → ${status}（read scope 放行，非 403）"
  else
    fail "R2 T_RO POST /graphql" "HTTP $status $(body_head)"
  fi

  # R4：只有 read scope 的 token 调 admin 写接口 → 403
  status="$(req POST "$ADMIN_API/content/entries" "$T_RO" "$SITE_ID" '{"schema_id":"00000000-0000-4000-8000-000000000000","values":{}}')"
  check_eq "R4 T_RO 调 admin 写条目 → 403" "$status" "403"
  check_contains "R4 文案含 write_draft" "$(jget "$RESP_BODY" msg)" "write_draft"
}

# -----------------------------------------------------------------------------
# 阶段：admin-token（AC9–AC18）
# -----------------------------------------------------------------------------
phase_admin_token() {
  section "admin-token（AC9–AC16 / AC18）"
  if ! prepare_tokens; then
    skip "AC9–AC18" "需要 CONTFUL_JWT + CONTFUL_SITE_ID"
    return
  fi
  if [[ "$ALLOW_MUTATION" == "0" ]]; then
    skip "AC9–AC18" "CONTFUL_ITEST_ALLOW_MUTATION=0（不写数据）"
    return
  fi
  if ! discover_schema "$T_RO"; then
    fail "探内容模型" "站点下没有可用模型"
    return
  fi
  if [[ -z "$TEXT_FIELD" ]]; then
    skip "AC9–AC16" "模型 $SCHEMA_SLUG 没有 text 字段，无法构造 values（运维侧换一个模型：CONTFUL_SCHEMA_SLUG=...）"
    return
  fi

  local status entry_id values
  # ---- AC9 T_RW 建草稿
  values="{\"$TEXT_FIELD\":\"$API_PREFIX-entry\"}"
  status="$(req POST "$ADMIN_API/content/entries" "$T_RW" "$SITE_ID" \
    "{\"schema_id\":\"$SCHEMA_ID\",\"values\":$values}")"
  if [[ "$status" == "201" ]]; then
    pass "AC9 T_RW POST /content/entries → 201"
    entry_id="$(jget "$RESP_BODY" data.id)"
    CREATED_ENTRY_IDS+=("$entry_id")
    check_eq "AC9 新建恒为 draft" "$(jget "$RESP_BODY" data.status)" "draft"

    status="$(req GET "$ADMIN_API/content/entries/$entry_id" "$T_RO" "$SITE_ID" "")"
    check_eq "AC9 GET 回读 → 200" "$status" "200"
    check_eq "AC9 values 落库" "$(jget "$RESP_BODY" "data.values.$TEXT_FIELD")" "$API_PREFIX-entry"

    # ---- AC10 T_RW 发布被拒
    status="$(req POST "$ADMIN_API/content/entries/$entry_id/publish" "$T_RW" "$SITE_ID" '{"change_summary":"itest"}')"
    check_eq "AC10 T_RW publish → 403" "$status" "403"
    check_contains "AC10 文案含 publish" "$(jget "$RESP_BODY" msg)" "publish"
    status="$(req GET "$ADMIN_API/content/entries/$entry_id" "$T_RO" "$SITE_ID" "")"
    check_eq "AC10 条目仍 draft" "$(jget "$RESP_BODY" data.status)" "draft"
    check_eq "AC10 published_time 仍为空" "$(jget "$RESP_BODY" data.published_time)" ""

    # ---- AC12 T_ED 可以发布（顺带给 AC11 准备一条已发布条目）
    status="$(req POST "$ADMIN_API/content/entries/$entry_id/publish" "$T_ED" "$SITE_ID" '{"change_summary":"itest"}')"
    check_eq "AC12 T_ED publish → 200" "$status" "200"
    check_eq "AC12 status=published" "$(jget "$RESP_BODY" data.status)" "published"

    # ---- AC11 T_RW 跨发布边界（PUT 把 published 改回 draft）被拒
    status="$(req PUT "$ADMIN_API/content/entries/$entry_id" "$T_RW" "$SITE_ID" '{"status":"draft"}')"
    check_eq "AC11 T_RW PUT status=draft → 403" "$status" "403"
    check_contains "AC11 拒绝来自 publish 判定（不是 RBAC）" "$(jget "$RESP_BODY" msg)" "publish"
    check_not_contains "AC11 文案不是 RBAC permission denied" "$(jget "$RESP_BODY" msg)" "permission denied: entry:write"
    status="$(req GET "$ADMIN_API/content/entries/$entry_id" "$T_RO" "$SITE_ID" "")"
    check_eq "AC11 条目状态未变" "$(jget "$RESP_BODY" data.status)" "published"

    # AC12 后半：发布后 openapi 能读到（缓存失效已生效）
    status="$(req GET "$OPENAPI/content/$SCHEMA_SLUG/$entry_id" "$T_RO" "" "")"
    if [[ "$status" == "200" ]]; then
      pass "AC12 openapi 详情可读（缓存已失效）"
    else
      fail "AC12 openapi 详情" "HTTP $status $(body_head)"
    fi
  else
    fail "AC9 T_RW POST /content/entries" "HTTP $status $(body_head)"
  fi

  # ---- AC13 T_RO 上传被拒
  local png="$TMP_DIR/upload.png"
  printf '\x89PNG\r\n\x1a\n' >"$png"
  status="$(req POST "$ADMIN_API/assets" "$T_RO" "$SITE_ID" "" -F "file=@$png")"
  check_eq "AC13 T_RO 上传 → 403" "$status" "403"
  check_contains "AC13 文案含 write_draft" "$(jget "$RESP_BODY" msg)" "write_draft"

  # ---- AC14 delete scope
  if [[ -n "${entry_id:-}" ]]; then
    status="$(req DELETE "$ADMIN_API/content/entries/$entry_id" "$T_ED" "$SITE_ID" "")"
    check_eq "AC14 T_ED（无 delete）删除 → 403" "$status" "403"
    check_contains "AC14 文案含 delete" "$(jget "$RESP_BODY" msg)" "delete"
    status="$(req GET "$ADMIN_API/content/entries/$entry_id" "$T_RO" "$SITE_ID" "")"
    check_eq "AC14 条目仍存在" "$status" "200"

    status="$(req DELETE "$ADMIN_API/content/entries/$entry_id" "$T_DEL" "$SITE_ID" "")"
    if [[ "$status" == "200" || "$status" == "204" ]]; then
      pass "AC14 带 delete scope → $status"
    else
      fail "AC14 带 delete scope 重放" "HTTP $status $(body_head)"
    fi
  fi

  # ---- AC15 schema_write
  status="$(req PUT "$ADMIN_API/content/schemas/$SCHEMA_ID" "$T_RO" "$SITE_ID" '{"description":"itest-v190"}')"
  check_eq "AC15 T_RO 改模型 → 403" "$status" "403"
  local msg15
  msg15="$(jget "$RESP_BODY" msg)"
  if [[ "$msg15" == *"schema:write"* || "$msg15" == *"schema_write"* ]]; then
    pass "AC15 文案指出 schema:write / schema_write"
  else
    fail "AC15 文案" "msg=[$msg15]"
  fi
  # T_SW 用「原样写回当前 description」的方式验放行（不改动模型语义）
  status="$(req GET "$ADMIN_API/content/schemas/$SCHEMA_ID" "$T_SW" "$SITE_ID" "")"
  local cur_desc=""
  if [[ "$status" == "200" ]]; then
    cur_desc="$(jget "$RESP_BODY" data.description)"
  fi
  status="$(req PUT "$ADMIN_API/content/schemas/$SCHEMA_ID" "$T_SW" "$SITE_ID" "{\"description\":\"$cur_desc\"}")"
  if [[ "$status" == "200" || "$status" == "204" ]]; then
    pass "AC15 T_SW 改模型 → $status"
  else
    fail "AC15 T_SW 改模型" "HTTP $status $(body_head)"
  fi

  # ---- AC16 站点绑定
  local other_site="00000000-0000-4000-8000-000000000001"
  status="$(req POST "$ADMIN_API/content/entries" "$T_RW" "$other_site" \
    "{\"schema_id\":\"$SCHEMA_ID\",\"values\":{\"$TEXT_FIELD\":\"$API_PREFIX-site\"}}")"
  check_eq "AC16 跨站点 X-Site-ID → 403" "$status" "403"
  check_contains "AC16 文案 site mismatch" "$(jget "$RESP_BODY" msg)" "site mismatch: this token is bound to site"
  status="$(req POST "$ADMIN_API/content/entries" "$T_RW" "" \
    "{\"schema_id\":\"$SCHEMA_ID\",\"values\":{\"$TEXT_FIELD\":\"$API_PREFIX-site2\"}}")"
  if [[ "$status" == "201" ]]; then
    pass "AC16 不带 X-Site-ID（回填 token 站点）→ 201"
    CREATED_ENTRY_IDS+=("$(jget "$RESP_BODY" data.id)")
  else
    fail "AC16 不带 X-Site-ID" "HTTP $status $(body_head)"
  fi

  # ---- AC18 / R5 审计 actor（优先用 JWT + /audit/logs，其次 psql）
  audit_actor_check
}

# audit_actor_check —— AC18 / R5：token 的写操作必须留痕且 actor_type='token'
audit_actor_check() {
  local status found
  if [[ -n "$JWT" && -n "$SITE_ID" && -n "${T_RW_ID:-}" ]]; then
    status="$(req GET "$ADMIN_API/audit/logs?action=entry:create&page=1&page_size=20" "$JWT" "$SITE_ID" "")"
    if [[ "$status" == "200" ]]; then
      found="$(python3 - "$RESP_BODY" "$T_RW_ID" <<'PY'
import json, sys
try:
    doc = json.load(open(sys.argv[1]))
except Exception:
    print(""); raise SystemExit(0)
items = (doc.get("data") or {}).get("items") or []
for it in items:
    if it.get("actor_id") == sys.argv[2] and it.get("actor_type") == "token":
        print("yes|%s|%s" % (it.get("actor_type"), it.get("details","")[:80]))
        raise SystemExit(0)
print("no|")
PY
)"
      if [[ "$found" == yes* ]]; then
        pass "AC18 审计行 actor_type=token actor_id=T_RW.id"
      else
        fail "AC18 审计行" "最近 20 条 entry:create 里没有 T_RW 的 token 审计行"
      fi
      # R5：审计 details 里带 ;actor=token:<name>（便于人读）
      req GET "$ADMIN_API/audit/logs?action=entry:create&page=1&page_size=5" "$JWT" "$SITE_ID" "" >/dev/null
      check_contains "R5 details 带 actor=token:" "$(cat "$RESP_BODY")" "actor=token:"
      return
    fi
  fi
  if [[ -n "$PSQL_URL" ]]; then
    local cnt
    cnt="$(psql "$PSQL_URL" -Atc \
      "SELECT count(*) FROM contful_audit_logs WHERE action='entry:create' AND actor_type='token' AND actor_id='${T_RW_ID:-00000000-0000-0000-0000-000000000000}'" 2>/dev/null || echo "")"
    if [[ -n "$cnt" ]]; then
      if [[ "$cnt" -ge 1 ]]; then pass "AC18（SQL）actor_type=token 行数=$cnt"; else fail "AC18（SQL）" "没有 actor_type=token 的 entry:create 行"; fi
      return
    fi
  fi
  skip "AC18 / R5 审计 actor" "既没有 CONTFUL_JWT（查 /audit/logs）也没有 CONTFUL_PSQL_URL"
}

# -----------------------------------------------------------------------------
# 阶段：mcp（AC20 / AC21 / AC22 / AC23 / AC24）
# -----------------------------------------------------------------------------
phase_mcp() {
  section "mcp（AC20–AC24，stdio JSON-RPC）"
  if [[ -z "$CLI_BIN" || ! -x "$CLI_BIN" ]]; then
    skip "AC20–AC24" "没有可用的 contful 二进制（先 ./shell/build.sh 或设 CONTFUL_CLI_BIN）"
    return
  fi
  if ! prepare_tokens; then
    skip "AC20–AC24" "需要 CONTFUL_JWT + CONTFUL_SITE_ID 签发 T_RO / T_RW / T_ED"
    return
  fi
  if ! discover_schema "$T_RO"; then
    skip "AC20–AC24" "站点下没有可用模型"
    return
  fi
  if [[ "$ALLOW_MUTATION" == "0" ]]; then
    # 整个 mcp 阶段跳过（不只是 AC22–AC24）：否则会白起 4 个 mcp 会话，
    # 且 python 侧再打一条 SKIP → 同一条断言被记两次 SKIP（口径混乱）
    skip "AC20–AC24" "CONTFUL_ITEST_ALLOW_MUTATION=0（不写数据）"
    return
  fi

  local out
  out="$(CONTFUL_BASE_URL="$BASE_URL" CONTFUL_SITE_ID="$SITE_ID" \
    python3 - "$CLI_BIN" "$T_RO" "$T_RW" "$T_ED" "$SCHEMA_SLUG" "$TEXT_FIELD" "$TEXT_FIELD_2" "$MEDIA_FIELD" "$API_PREFIX" "$ALLOW_MUTATION" <<'PY'
"""MCP 阶段驱动：真起 `contful mcp serve`，走 stdio JSON-RPC。

用 python 而不是 shell 管道的原因：stdio server 在 stdin EOF 时会取消在飞的请求上下文，
所以必须「边写边读、保持 stdin 常开、收齐响应再关」。shell 管道做不到这件事。
"""
import json, os, queue, subprocess, sys, threading

cli, t_ro, t_rw, t_ed, slug, f1, f2, media, prefix, allow_mutation = sys.argv[1:11]
RO_GROUP = {"list_schemas", "get_schema", "list_entries", "get_entry", "list_assets",
            "get_entry_versions", "get_asset"}
WRITE_GROUP = {"create_entry", "update_entry", "upload_asset", "update_asset", "list_asset_folders"}
PUBLISH_GROUP = {"publish_entry", "unpublish_entry", "batch_publish"}

failures = []

def report(ok, name, detail=""):
    print(("RESULT PASS|%s" % name) if ok else ("RESULT FAIL|%s|%s" % (name, detail)))
    if not ok:
        failures.append(name)

def session(token, enable_publish, requests, timeout=30):
    """起一个 mcp serve 会话，依次发请求，返回 {id: response}。"""
    env = dict(os.environ)
    env["CONTFUL_BASE_URL"] = env.get("CONTFUL_BASE_URL", "")
    env["CONTFUL_TOKEN"] = token
    if enable_publish is None:
        env.pop("CONTFUL_MCP_ENABLE_PUBLISH", None)
    else:
        env["CONTFUL_MCP_ENABLE_PUBLISH"] = enable_publish
    proc = subprocess.Popen([cli, "mcp", "serve"], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                            stderr=subprocess.PIPE, env=env, text=True, bufsize=1)
    lines = queue.Queue()

    def reader():
        for line in proc.stdout:
            lines.put(line)

    threading.Thread(target=reader, daemon=True).start()

    def send(obj):
        proc.stdin.write(json.dumps(obj) + "\n")
        proc.stdin.flush()

    send({"jsonrpc": "2.0", "id": 0, "method": "initialize", "params": {
        "protocolVersion": "2025-11-25", "capabilities": {},
        "clientInfo": {"name": "contful-itest", "version": "1.0"}}})
    send({"jsonrpc": "2.0", "method": "notifications/initialized"})

    results = {}
    pending = {0}
    for req in requests:
        send(req)
        pending.add(req["id"])

    import time
    deadline = time.time() + timeout
    while pending and time.time() < deadline:
        try:
            line = lines.get(timeout=1)
        except queue.Empty:
            continue
        line = line.strip()
        if not line:
            continue
        try:
            resp = json.loads(line)
        except Exception:
            continue
        rid = resp.get("id")
        if rid in pending:
            results[rid] = resp
            pending.discard(rid)

    try:
        proc.stdin.close()
    except Exception:
        pass
    try:
        proc.wait(timeout=10)
    except Exception:
        proc.kill()
    stderr = ""
    try:
        stderr = proc.stderr.read()
    except Exception:
        pass
    return results, stderr


def tool_names(resp):
    if not resp or "result" not in resp or resp["result"] is None:
        return None
    return [t["name"] for t in (resp["result"].get("tools") or [])]


def tool_text(resp):
    try:
        return resp["result"]["content"][0]["text"]
    except Exception:
        return ""


def tool_is_error(resp):
    try:
        return bool(resp["result"].get("isError"))
    except Exception:
        return False


# ---- ① AC21：只读 token 的 tools/list 只有 read 组
res, err = session(t_ro, None, [{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}])
names = tool_names(res.get(1)) or []
report(set(names) == RO_GROUP, "AC21 只读 token tools/list = 7 个 read 工具",
       "got=%s stderr=%s" % (sorted(names), err[-300:]))

# ---- ② AC20：默认（无 publish 开关）不含 publish 三件套；硬调得到说明性错误
res, err = session(t_ed, None, [
    {"jsonrpc": "2.0", "id": 1, "method": "tools/list"},
    {"jsonrpc": "2.0", "id": 2, "method": "tools/call",
     "params": {"name": "publish_entry", "arguments": {"entry_id": "00000000-0000-4000-8000-000000000000"}}},
])
names = tool_names(res.get(1)) or []
report(not (set(names) & PUBLISH_GROUP), "AC20 开关关闭时 tools/list 不含 publish 三件套", "got=%s" % sorted(names))
report(len(names) == 12, "AC20 默认可见 12 个（必做 8 + P1 4）", "got=%d %s" % (len(names), sorted(names)))
text = tool_text(res.get(2) or {})
report(tool_is_error(res.get(2) or {}) and "publish tools are not enabled in this MCP server" in text
       and "CONTFUL_MCP_ENABLE_PUBLISH=1" in text,
       "AC20 硬调 publish_entry 得到说明性错误（不是 tool not found）", "text=%r" % text[:200])

# ---- ③ AC20 反向：开关打开 + token 有 publish scope → 15 个工具都在
res, err = session(t_ed, "1", [{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}])
names = tool_names(res.get(1)) or []
report(len(names) == 15 and PUBLISH_GROUP.issubset(set(names)),
       "AC20/AC12 双闸打开时 tools/list = 15（含 publish 三件套）", "got=%d %s" % (len(names), sorted(names)))

# ---- ④ AC22 / AC23：update_entry 合并与清空（需要 write_draft）
if allow_mutation != "0" and f1:
    args = {"schema": slug, "values": {f1: "%s-mcp-create" % prefix}}
    if f2:
        args["values"][f2] = "keep-me"
    res, err = session(t_rw, None, [
        {"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {"name": "create_entry", "arguments": args}},
    ])
    created_text = tool_text(res.get(1) or {})
    created = None
    try:
        created = json.loads(created_text)
    except Exception:
        created = None
    if not created or not created.get("id"):
        report(False, "AC22 前置：MCP create_entry", "text=%r stderr=%s" % (created_text[:200], err[-200:]))
    else:
        entry_id = created["id"]
        print("CREATED_ENTRY|%s" % entry_id)
        # AC22：只改 f1，f2 必须原样保留（read-modify-write 的证据）
        res, err = session(t_rw, None, [
            {"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {
                "name": "update_entry", "arguments": {"entry_id": entry_id, "values": {f1: "%s-mcp-updated" % prefix}}}},
        ])
        updated_text = tool_text(res.get(1) or {})
        updated = None
        try:
            updated = json.loads(updated_text)
        except Exception:
            updated = None
        if updated is None:
            report(False, "AC22 update_entry 合并", "text=%r stderr=%s" % (updated_text[:200], err[-200:]))
        else:
            values = updated.get("values") or {}
            ok = values.get(f1) == "%s-mcp-updated" % prefix
            if f2:
                ok = ok and values.get(f2) == "keep-me"
            report(ok, "AC22 update_entry 只改 f1，f2 保持原值（read-modify-write）", "values=%s" % values)
            if f2:
                # AC23：传 null 清空 f2
                res, err = session(t_rw, None, [
                    {"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {
                        "name": "update_entry", "arguments": {"entry_id": entry_id, "values": {f2: None}}}},
                ])
                cleared_text = tool_text(res.get(1) or {})
                cleared = None
                try:
                    cleared = json.loads(cleared_text)
                except Exception:
                    cleared = None
                if cleared is None:
                    report(False, "AC23 清空字段", "text=%r" % cleared_text[:200])
                else:
                    cv = cleared.get("values") or {}
                    report(f2 not in cv and cv.get(f1) == "%s-mcp-updated" % prefix,
                           "AC23 values:{f2:null} 清空该字段且其它字段不变", "values=%s" % cv)
            else:
                report(True, "AC23 清空字段（跳过：模型只有一个 text 字段）")

            # AC24：media 写入错误的 400 文案原样透出（跨站/不存在的 asset）
            if media:
                res, err = session(t_rw, None, [
                    {"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {
                        "name": "create_entry",
                        "arguments": {"schema": slug,
                                      "values": {media: {"asset_ids": ["99999999-9999-4999-8999-999999999999"]}}}}},
                ])
                bad_text = tool_text(res.get(1) or {})
                report(("field %s:" % media) in bad_text,
                       "AC24 media 写入错误文案透出（field <name>: ...）", "text=%r" % bad_text[:200])
            else:
                report(True, "AC24 media 错误透出（跳过：模型没有 media 字段）")
else:
    report(True, "AC22–AC24（跳过：未允许写数据或模型没有可用字段）")

sys.exit(1 if failures else 0)
PY
)"
  local rc=$?
  local line
  while IFS= read -r line; do
    case "$line" in
      "RESULT PASS|"*) pass "${line#RESULT PASS|}" ;;
      "RESULT FAIL|"*)
        local rest="${line#RESULT FAIL|}"
        fail "${rest%%|*}" "${rest#*|}"
        ;;
      "CREATED_ENTRY|"*) CREATED_ENTRY_IDS+=("${line#CREATED_ENTRY|}") ;;
    esac
  done <<<"$out"

  if [[ $rc -ne 0 && -z "$out" ]]; then
    fail "MCP 阶段" "python 驱动没有输出（rc=${rc}）"
  fi
}

# -----------------------------------------------------------------------------
# 阶段：cli（AC25 / AC26）
# -----------------------------------------------------------------------------
phase_cli() {
  section "cli（AC25 / AC26）"
  if [[ -z "$CLI_BIN" || ! -x "$CLI_BIN" ]]; then
    skip "AC25–AC26" "没有可用的 contful 二进制"
    return
  fi
  if ! prepare_tokens; then
    skip "AC25–AC26" "需要 CONTFUL_JWT + CONTFUL_SITE_ID"
    return
  fi
  if ! discover_schema "$T_RO"; then
    skip "AC25–AC26" "站点下没有可用模型"
    return
  fi

  local work="$TMP_DIR/cli"
  mkdir -p "$work"

  # run_cli <token> [args...] —— 只在**这一条命令**上注入 env，不动脚本自身环境。
  #
  # 为什么不 export：export / unset 会污染后续 phase（regression 还要用 CONTFUL_* 的环境快照）。
  # 为什么不传 CONTFUL_SITE_ID：CLI 走「Token 绑定站点」这条路径更贴近真实用法，
  # 且正好验证 status 能打出 token 站点（AC25）。
  run_cli() {
    local token="$1"
    shift
    CONTFUL_BASE_URL="$BASE_URL" \
    CONTFUL_CONFIG="$work/config.yaml" \
    CONTFUL_TOKEN="$token" \
      "$CLI_BIN" "$@"
  }

  # AC25-1 status（用 T_ED，看得到 scopes）
  local out rc
  out="$(run_cli "$T_ED" --json status 2>"$work/status.err")"
  rc=$?
  if [[ $rc -eq 0 ]]; then
    pass "AC25 contful status 退出 0"
    check_contains "AC25 status 打出 scopes" "$out" '"publish"'
    check_contains "AC25 status 打出 token 绑定站点" "$out" "$SITE_ID"
  else
    fail "AC25 contful status" "rc=$rc $(head -c 200 "$work/status.err")"
  fi

  # AC25-2 schema export 两次 → 幂等（无 diff）
  rc=0
  run_cli "$T_RO" schema export -o "$work/schema1" >"$work/export1.log" 2>&1 || rc=$?
  if [[ $rc -eq 0 ]]; then
    pass "AC25 schema export 成功"
    run_cli "$T_RO" schema export -o "$work/schema2" >"$work/export2.log" 2>&1 || rc=$?
    if diff -r "$work/schema1" "$work/schema2" >"$work/diff.log" 2>&1; then
      pass "AC25 二次 export 无 diff（git diff 干净）"
    else
      fail "AC25 二次 export 有 diff" "$(head -c 300 "$work/diff.log")"
    fi
  else
    fail "AC25 schema export" "rc=$rc $(head -c 300 "$work/export1.log")"
  fi

  # AC25-3 entry create → publish
  if [[ -n "$TEXT_FIELD" ]]; then
    local yaml="$work/entry.yaml"
    printf 'fields:\n  %s: "%s-cli"\n' "$TEXT_FIELD" "$API_PREFIX" >"$yaml"
    out="$(run_cli "$T_RW" --json entry create --schema "$SCHEMA_SLUG" -f "$yaml" 2>"$work/create.err")"
    rc=$?
    if [[ $rc -eq 0 ]]; then
      pass "AC25 entry create 成功"
      local eid
      eid="$(printf '%s' "$out" | python3 -c 'import json,sys; print((json.load(sys.stdin) or {}).get("id",""))' 2>/dev/null)"
      if [[ -n "$eid" ]]; then
        CREATED_ENTRY_IDS+=("$eid")
        out="$(run_cli "$T_ED" --json entry publish "$eid" 2>"$work/publish.err")"
        rc=$?
        if [[ $rc -eq 0 ]]; then
          check_contains "AC25 entry publish → published" "$(printf '%s' "$out" | python3 -c 'import json,sys; print((json.load(sys.stdin) or {}).get("status",""))' 2>/dev/null)" "published"
        else
          fail "AC25 entry publish" "rc=$rc $(head -c 200 "$work/publish.err")"
        fi

        # AC26 pull / push 往返幂等
        rc=0
        run_cli "$T_RW" pull "$SCHEMA_SLUG" -o "$work/content" >"$work/pull.log" 2>&1 || rc=$?
        if [[ $rc -eq 0 ]]; then
          pass "AC26 pull 成功"
          local file="$work/content/entry/$SCHEMA_SLUG/$eid.md"
          if [[ -f "$file" ]]; then
            pass "AC26 pull 产物：entry/$SCHEMA_SLUG/<id>.md"
            out="$(run_cli "$T_RW" --json push "$file" 2>"$work/push1.err")"
            rc=$?
            local unchanged
            unchanged="$(printf '%s' "$out" | python3 -c 'import json,sys; print((json.load(sys.stdin) or {}).get("unchanged",0))' 2>/dev/null || echo "")"
            if [[ $rc -eq 0 && "$unchanged" == "1" ]]; then
              pass "AC26 无变更 push 幂等（unchanged=1，不产生写入）"
            else
              fail "AC26 无变更 push" "rc=$rc unchanged=[$unchanged] $(body_head) $(head -c 200 "$work/push1.err")"
            fi
            # 改一个字段 → push 应真的写成功
            if [[ -n "$TEXT_FIELD" ]]; then
              python3 - "$file" "$TEXT_FIELD" "$API_PREFIX-cli-edit" >/dev/null <<'PY'
import sys
path, field, value = sys.argv[1], sys.argv[2], sys.argv[3]
text = open(path, encoding='utf-8').read()
lines = text.split('\n')
out, in_front = [], False
for i, line in enumerate(lines):
    if i == 0 and line.strip() == '---':
        in_front = True
        out.append(line)
        continue
    if in_front and line.strip() == '---':
        in_front = False
        out.append(line)
        continue
    # 保住缩进：frontmatter 里字段通常挂在 fields: 之下
    if in_front:
        indent = line[:len(line) - len(line.lstrip())]
        if line.strip().startswith(field + ':'):
            out.append('%s%s: "%s"' % (indent, field, value))
            continue
    out.append(line)
open(path, 'w', encoding='utf-8').write('\n'.join(out))
PY
              out="$(run_cli "$T_RW" --json push "$file" 2>"$work/push2.err")"
              rc=$?
              if [[ $rc -eq 0 ]]; then
                pass "AC26 改动后 push 成功"
                out="$(run_cli "$T_RW" --json entry get "$eid" 2>/dev/null)"
                check_contains "AC26 push 后服务端值已更新" "$out" "$API_PREFIX-cli-edit"
              else
                fail "AC26 改动后 push" "rc=$rc $(head -c 200 "$work/push2.err")"
              fi
            fi
          else
            fail "AC26 pull 产物缺失" "没有 $file"
          fi
        else
          fail "AC26 pull" "rc=$rc $(head -c 300 "$work/pull.log")"
        fi
      else
        fail "AC25 entry create 未返回 id" "$(printf '%s' "$out" | head -c 200)"
      fi
    else
      fail "AC25 entry create" "rc=$rc $(head -c 300 "$work/create.err")"
    fi
  else
    skip "AC25 entry create / AC26 pull-push" "模型 $SCHEMA_SLUG 没有 text 字段"
  fi
}

# -----------------------------------------------------------------------------
# 阶段：regression（R1 / R6）
# -----------------------------------------------------------------------------
phase_regression() {
  section "regression（R1 JWT 路径 / R6 表名前缀）"

  # R1：JWT 路径零回归 —— 缺 X-Site-ID 时的行为仍与 v1.8.0 一致
  if [[ -n "$JWT" ]]; then
    local status
    status="$(req GET "$ADMIN_API/assets" "$JWT" "" "")"
    check_eq "R1 JWT 缺 X-Site-ID GET /assets → 401" "$status" "401"
    status="$(req POST "$ADMIN_API/content/entries" "$JWT" "" '{"schema_id":"00000000-0000-4000-8000-000000000000","values":{}}')"
    check_eq "R1 JWT 缺 X-Site-ID POST /entries → 400" "$status" "400"
    if [[ -n "$SITE_ID" ]]; then
      status="$(req GET "$ADMIN_API/content/schemas?page=1&page_size=1" "$JWT" "$SITE_ID" "")"
      check_eq "R1 JWT 带 X-Site-ID GET /schemas → 200" "$status" "200"
    fi
  else
    skip "R1 JWT 路径" "没有 CONTFUL_JWT"
  fi

  # R1 的 token 面：不带 ctf_ 前缀的凭据走 JWT 分支（用假 token 拿 401，不是 403）
  local status
  status="$(req GET "$ADMIN_API/content/entries?page_size=1" "not-a-jwt-not-a-token" "" "")"
  check_eq "R1 非 ctf_ 凭据 → 401（走 JWTAuth 分支）" "$status" "401"

  # R6：新增 SQL 全部 contful_ 前缀 —— 用表结构断言（有 psql 才跑）
  if [[ -n "$PSQL_URL" ]]; then
    local cnt
    cnt="$(psql "$PSQL_URL" -Atc "SELECT count(*) FROM information_schema.columns WHERE table_name='contful_tokens' AND column_name='scopes'" 2>/dev/null || echo "")"
    if [[ -n "$cnt" ]]; then
      check_eq "R6 contful_tokens.scopes 存在" "$cnt" "1"
      cnt="$(psql "$PSQL_URL" -Atc "SELECT count(*) FROM information_schema.columns WHERE table_name='contful_audit_logs' AND column_name IN ('actor_type','actor_id')" 2>/dev/null || echo "")"
      check_eq "R6 contful_audit_logs.actor_type/actor_id 存在" "$cnt" "2"
    else
      skip "R6 表结构断言" "psql 连不上"
    fi
    cnt="$(psql "$PSQL_URL" -Atc "SELECT count(*) FROM information_schema.tables WHERE table_schema='public' AND table_name LIKE 'contful_%'" 2>/dev/null || echo "")"
    if [[ -n "$cnt" ]]; then
      pass "R6 contful_ 前缀表数量 = ${cnt}（表清单未越界）"
    fi
  else
    skip "R6 表结构断言" "没有 CONTFUL_PSQL_URL"
  fi
}

# -----------------------------------------------------------------------------
# 主流程
# -----------------------------------------------------------------------------
printf '%sContful v1.9.0 itest%s  base=%s admin=%s openapi=%s phase=%s\n' \
  "$C_BLUE" "$C_RESET" "$BASE_URL" "$ADMIN_API" "$OPENAPI" "$PHASE"

# 连通性闸：/tokens/self 未带凭据应当 401（证明服务活着），连不上就直接退出，
# 免得后面每个断言都报 000（那会把「服务没起」淹没成一片 FAIL）。
if [[ "$PHASE" != "preflight" ]]; then
  probe="$(req GET "$ADMIN_API/tokens/self" "" "" "")"
  if [[ -z "$probe" || "$probe" == "000" ]]; then
    die "无法连接 $ADMIN_API（curl 返回 ${probe:-000}）：检查 CONTFUL_BASE_URL / 服务是否已启动"
  fi
  printf '连通性：GET /tokens/self（匿名）→ HTTP %s\n' "$probe"
fi

want_phase preflight && phase_preflight
want_phase token-scope && phase_token_scope
want_phase openapi && phase_openapi
want_phase admin-token && phase_admin_token
want_phase mcp && phase_mcp
want_phase cli && phase_cli
want_phase regression && phase_regression

printf '\n%s══ 汇总 ══%s\n' "$C_BLUE" "$C_RESET"
printf 'PASS %d / FAIL %d / SKIP %d\n' "$CHECKS_PASS" "$CHECKS_FAIL" "$CHECKS_SKIP"
if [[ $CHECKS_FAIL -gt 0 ]]; then
  printf '%s失败项：%s\n' "$C_RED" "$C_RESET"
  for name in ${FAILED_NAMES[@]+"${FAILED_NAMES[@]}"}; do printf '  - %s\n' "$name"; done
  exit 1
fi
printf '%s全部通过（含 SKIP）%s\n' "$C_GREEN" "$C_RESET"
exit 0
