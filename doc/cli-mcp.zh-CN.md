# Contful CLI 与 MCP Server（v1.9.0）

> 🏠 [返回首页](../README.md) &nbsp;|&nbsp; 🇨🇳 简体中文 &nbsp;|&nbsp; 🇺🇸 [English](cli-mcp.en.md)

v1.9.0 交付了两件工具侧能力：

- **`contful` CLI** —— 命令行管理与内容工作流（schema 导出/导入、条目读写、媒体上传、`pull`/`push` 的 Git 工作流）；
- **`contful mcp serve`** —— MCP（Model Context Protocol）Server，把内容读写/发布能力以工具形式交给 Claude Code、Cursor 等宿主。

两者共用同一个 HTTP 客户端（`pkg/api`）与同一套鉴权（**API Token**，`ctf_` 前缀），权限由 Token 的 **scope** 决定。

---

## 1. 安装与构建

### 从源码构建

```bash
# 仓库根目录
./shell/build.sh              # 产物：build/contful / build/contful-mcp

# 或只构建 CLI（在 cli/ 目录）
cd cli && go build -o ../build/contful .
cd cli && go build -o ../build/contful-mcp .   # 见下方说明
```

- `contful` 是主命令；
- 需要 `go.mod` 里的 `github.com/mark3labs/mcp-go v1.10.0`（MCP 传输层）。`cli` 是独立 module，
  与 `pkg/api` 用 `replace` 走仓库内相对路径，**不需要发布 SDK**。

### 验证安装

```bash
contful --help
contful mcp --help
```

---

## 2. 快速开始（三步）

### 第 1 步：准备一个 API Token

在 Console → **API Token** 页面创建，**勾选 scope**（见第 4 节）：

| 预设 | scopes | 适合 |
|------|--------|------|
| 只读 | `read` | 只查询内容、不做任何写操作 |
| 自动化 | `read` + `write_draft` | 建草稿、改内容、上传媒体 |
| 内容编辑 | `read` + `write_draft` + `publish` | 还需发布/下架 |

> ⚠️ `write_draft` / `publish` / `delete` / `schema_write` 都会**自动带上 `read`**（服务端规范化，顺序固定为
> `read,write_draft,publish,delete,schema_write`）。
> 存量 Token（v1.9.0 之前签发的）统一是 `["read"]`，因此**升级后它们仍然只能读**，写请求会拿到 403；
> 需要写权限请到 Console 编辑该 Token 的 scope。

### 第 2 步：配置

```bash
contful init
# 交互式：base_url / token / site_id
# 也可以用环境变量直接覆盖（优先级：flag > 环境变量 > ~/.contful/config.yaml）

export CONTFUL_BASE_URL=https://cms.example.com
export CONTFUL_TOKEN=ctf_xxxxxxxxxxxxxxxx
export CONTFUL_SITE_ID=0f0e...          # 可省略：Token 通道由服务端回填 Token 绑定站点
contful status                          # 打印 base_url / site_id / scopes / 模型数
```

凭据解析优先级（`contful` 全程只用它构造客户端）：

```
base_url : --base-url        > CONTFUL_BASE_URL > 配置文件 > 报错
token    : --token           > CONTFUL_TOKEN    > 配置文件 token > 配置文件 access_token（JWT）
site_id  : --site            > CONTFUL_SITE_ID  > 配置文件 > 空（= Token 绑定站点）
```

退出码：`0` 成功 / `1` 业务错误（4xx）/ `2` 用法或配置错误 / `3` 网络或 5xx。

### 第 3 步：跑一遍

```bash
contful schema list                                 # 列出内容模型
contful schema export -o ./schema                   # 导出为 YAML（幂等，git diff 干净）
contful entry list --schema article --status draft
contful entry create --schema article -f ./draft.yaml    # 新建恒为草稿
contful entry publish <id>                          # 需要 publish scope
contful pull article -o ./content                   # Markdown+frontmatter
contful push ./content/entry/article/<id>.md        # 无变更不发请求（幂等）
```

---

## 3. MCP Server

### 3.1 配置宿主（`.mcp.json` / `claude_desktop_config.json` / Cursor）

```json
{
  "mcpServers": {
    "contful": {
      "command": "contful",
      "args": ["mcp", "serve"],
      "env": {
        "CONTFUL_BASE_URL": "https://cms.example.com",
        "CONTFUL_TOKEN": "ctf_xxxxxxxxxxxxxxxx",
        "CONTFUL_SITE_ID": "0f0e...",
        "CONTFUL_MCP_ENABLE_PUBLISH": "0"
      }
    }
  }
}
```

| 环境变量 | 必需 | 说明 |
|----------|------|------|
| `CONTFUL_BASE_URL` | ✅ | 站点根地址，自动推导 `/admin/api/v1` 与 `/api/v1`（也接受 `.../admin`、`.../admin/api/v1`、`.../api/v1`） |
| `CONTFUL_TOKEN` | ✅ | **必须是 API Token**（`ctf_` 前缀）。JWT 会话（`contful login` 的产物）不能用于 MCP |
| `CONTFUL_SITE_ID` | ❌ | 省略即用 Token 绑定站点。**MCP 固定使用 Token 绑定站点**；填了不一致的值会在启动时报错 |
| `CONTFUL_MCP_ENABLE_PUBLISH` | ❌ | 默认 `0`。**只有 `"1"` 才打开 publish 组**（`true`/`yes` 一律当关闭） |

> `X-Site-ID` 由 MCP 服务端自动附加，**不是工具参数** —— LLM 无法（也不该）切换站点。
> `stdout` 是 MCP 协议通道，所有诊断信息走 `stderr`。

v1.9 只支持 **stdio**（本地进程）；远程 SSE / HTTP 传输与 Resources / Prompts 留待后续版本。

### 3.2 启动自检（工具集裁剪）

`contful mcp serve` 启动第一步调 `GET /admin/api/v1/tokens/self`：

| 结果 | 行为 |
|------|------|
| 401 | 进程退出，stderr：`startup self-check failed: token invalid/expired/revoked (HTTP 401 ...)` |
| 403 | 进程退出，stderr：`token lacks scope: read (HTTP 403 ...)` |
| 400 | 进程退出，stderr：`CONTFUL_TOKEN must be a token starting with "ctf_"`（用了 JWT） |
| 200 | 拿到 `scopes`，按下方规则求交算出**可见工具集**，`tools/list` 只返回可见工具 |

**工具集 = 静态注册表（15 个） ∩ 服务端 scopes ∩ `CONTFUL_MCP_ENABLE_PUBLISH`**

| 组 | 需要 | 工具 | 数量 |
|----|------|------|------|
| A · Read | `read` | `list_schemas` `get_schema` `list_entries` `get_entry` `list_assets` `get_entry_versions`\* `get_asset`\* | 7 |
| B · Write(draft) | `write_draft` | `create_entry` `update_entry` `upload_asset` `update_asset`\* `list_asset_folders`\* | 5 |
| C · Publish | `publish` **且** 开关 `=1` | `publish_entry` `unpublish_entry`\* `batch_publish`\* | 3 |

\* 标星的是 P1 工具。**默认启动**（`read`+`write_draft`、开关关闭）可见 **12** 个；
其中 v1.9 必做的 9 个去掉 `publish_entry` 就是 8 个（PRD 的「默认 8 个」口径）。
`read` 单独 → 7 个；`publish` 开关打开且 Token 有 `publish` → 最多 15 个。

被裁剪的工具**仍然注册在服务端**（只是不出现在 `tools/list` 里），所以 LLM 硬调它们时得到的是
**可操作文案**而不是 `tool not found`：

- 缺 scope：`Permission denied: this token lacks the 'publish' scope. Ask the user to re-issue the token with publish scope, or draft-only.`
- 开关关闭：`publish tools are not enabled in this MCP server (set CONTFUL_MCP_ENABLE_PUBLISH=1 ...)`

### 3.3 publish 双闸（**仅此两闸**）

1. Token 的 scopes 里有 `publish`；
2. 环境变量 `CONTFUL_MCP_ENABLE_PUBLISH=1`。

**没有** `confirm: true` 这类"工具参数闸" —— 对 LLM 而言那是假闸（它总会传 `true`），只会污染 schema。
要限权就让 Token 不带 `publish`，要禁用就关掉开关。

### 3.4 工具语义（写 prompt 前请读）

| 主题 | 语义 |
|------|------|
| `update_entry` | **按字段名合并**（read-modify-write）：只传要改的字段，未提及的字段保持不变；传 `null` **清空**该字段。底层 `PUT` 是全量替换，合并由工具完成。**没有 `status` 参数**（传了直接报错），发布只走 `publish_entry` |
| `create_entry` | **恒为草稿**（服务端没有 status 入参）。要上线请再调 `publish_entry` |
| media 值 | `{"asset_ids":["<asset-uuid>"]}`（**单选也是数组**）；写错 → 400 `field <字段名>: <原因>`，工具原样透出 |
| `populate` | 最多 **5** 个字段名、**1 跳**（带 `.` 的路径会被拒绝）。超限在**客户端**先报错（省一次往返） |
| `_resolved` | `get_entry(populate=[...])` → `_resolved.<字段名>[]`（含 `url/thumbnail_url/width/height/alt/title`）。**某个键可能根本不出现**：资源已删/跨站时该字段不出现（不是 `null`、不是空数组） |
| 分页 | 列表工具**不会自动翻页**：一次一页，要下一页自己传 `page`（服务端有 Token 限流） |
| `schema` 参数 | 接受 **UUID 或 slug**。slug→id 靠本地缓存（TTL 60s）解析；未命中报 `unknown schema: <v>` |
| `upload_asset` | `file_path` 是**运行 MCP 服务端这台机器**上的绝对路径（v1.9 只支持本地文件）。文件不存在/不可读 → 本地报错、不发请求。**本工具集不提供删除**：误传的资源会一直留在媒体库 |
| `publish_entry` | **副作用**：发 webhook（`content.published`）并让 openapi 内容缓存失效 |
| 错误 | 401 = Token 无效/过期/撤销；403 = 缺哪个 scope（文案指名）；404 = 不存在或不属于本 Token 站点；409 = 被引用（带 `blocked[]`）；429 = 建议退避；400 = 服务端 `msg` 原样透出 |

### 3.5 一次典型会话

```
list_schemas                       → 拿 schema 的 id / slug
get_schema(schema="article")       → 确认 fields[].name 与字段类型
list_assets(type="image")          → 挑一张图，拿到 asset id
create_entry(schema="article", values={title:..., cover:{"asset_ids":["<id>"]}})
get_entry(entry_id=..., populate=["cover"])   → 校验 _resolved.cover[0].url
publish_entry(entry_id=...)        → 上线（需要 publish 双闸都开）
```

---

## 4. scope 与权限速查

| scope | 允许 | 典型接口 |
|-------|------|----------|
| `read` | 读内容 / 模型 / 媒体 / 配置 / GraphQL | `GET /content/*`、`GET /assets`、`GET /configs`、`POST /graphql` |
| `write_draft` | 建/改条目（不跨发布边界）、上传/改资源、建文件夹 | `POST/PUT /content/entries`、`POST/PUT /assets` |
| `publish` | 发布 / 取消发布 / 批量发布；`PUT` 跨 `published` 边界 | `POST /content/entries/:id/publish` |
| `delete` | 删条目 / 资源 / 文件夹（仍受 409 引用保护） | `DELETE /content/entries/:id`、`DELETE /assets/:id` |
| `schema_write` | 改内容模型 | `POST/PUT /content/schemas` |

- Token 通道**物理上无法访问 Token 管理面**（`/tokens*` 在 JWT-only 组）→ 只有 `GET /tokens/self` 是例外，用来回显自己的 scope。
- **站点绑定**：Token 属于某个站点。请求带别的 `X-Site-ID` → `403 site mismatch: this token is bound to site <uuid>`。
- 审计：Token 的写操作会在 `contful_audit_logs` 留痕，`actor_type='token'`、`actor_id=<token id>`、`user_id=<token 创建者>`。

---

## 5. 集成验收脚本

```bash
CONTFUL_BASE_URL=https://cms.example.com \
CONTFUL_JWT=<admin jwt> \
CONTFUL_SITE_ID=<site uuid> \
CONTFUL_CLI_BIN=./build/contful \
  ./shell/itest_v1.9.sh                 # 跑全部阶段
  ./shell/itest_v1.9.sh --phase mcp     # 只跑 MCP 阶段（tools/list 裁剪、publish 双闸、update_entry 合并）
  ./shell/itest_v1.9.sh --list          # 列出阶段
```

- 脚本**不内嵌任何凭据**，全部从环境变量读；
- 自建数据（token / 条目）用 `itest-v190-` 前缀命名，退出时通过 admin API 清理（**不写 SQL**）；
- 覆盖 AC1–AC8、AC9–AC18、AC20–AC24、AC25–AC26 与 R1/R2/R4/R5/R6 里可脚本化的部分；
- `CONTFUL_ITEST_ALLOW_MUTATION=0` 可只跑只读断言。

---

## 6. 已知限制

> **v1.9.1 起已修复**（下列 4 条旧限制不再成立）：`password` 字段默认脱敏为 `***`、清空「最后一个字段」可表达
> （`values: {}`）、`version` 随内容更新递增、admin Token 通道按 token id 限流（默认 60 次/分钟）。
> 详见 `CHANGELOG.md` 的 `[1.9.1]` 段。

- **`CONTFUL_SITE_ID` 不能切站点**：MCP 固定用 Token 绑定站点（这是设计，不是缺陷）；
- **工具集是启动期快照**：运行中在 Console 改了 Token 的 scope，MCP 不会重算 `tools/list`（重启即可）；
- **`password` 字段默认脱敏为 `***`**（v1.9.1）：`get_entry` / `list_entries` / `create_entry` / `update_entry` /
  `publish_entry` / `unpublish_entry` 的返回里，schema 中 `field_type == "password"` 的字段值一律替换为 `***`
  （其余字段原样）；`CONTFUL_MCP_REDACT_PASSWORD=0` 可关闭（**默认开启**：只认 `"0"` 为关闭，
  其它值/未设置一律按开启处理 —— 与 `CONTFUL_MCP_ENABLE_PUBLISH` 的取向相反）。
  脱敏依赖**读得到内容模型**（`schema:read` → `read` scope）：取不到 schema 时**不脱敏**（原样返回，避免把口令
  静默抹成 `***` 让 LLM 误以为已清空），并在 stderr 打 WARNING；`create_entry` / `update_entry` 还会把说明写进 `_notes`。
  `get_entry_versions` 的 `values_snapshot` 未参与脱敏 —— admin 侧目前**没有任何代码写** `contful_entry_versions`
  行，该字段实际恒为空（若将来接上 `CreateVersion`，必须同步接 redactor）；
- **清空「最后一个字段」可表达**（v1.9.1）：`PUT /content/entries/:id` 传 `"values": {}` = 清空该条目的**全部**字段值；
  缺省 `values` 或传 `null` 仍是「不动字段值」。MCP 的 `update_entry` 把某个字段传 `null` 即可清掉它（合并结果为空时发 `values: {}`）；
- **`version` 随内容更新递增**（v1.9.1）：字段值 / `seo_title` / `seo_description` / `seo_keywords` / `sort_weight` / `locale`
  **真的变了**就 `version++`；仅 status 流转不涨；进入已发布态仍只 +1（同一请求里「发布 + 改内容」不重复加）。
  `version_history` **不变**，仍是**发布流水**（只有进入已发布态才追加）。仍不建议拿 `version` 做乐观锁 ——
  并发编辑请比对 `updated_time`（只改 status 的写入不动 `version`）；
- **admin 的 Token 通道按 token id 限流**（v1.9.1，F38）：默认 **60 次/分钟/token**（Redis ZSET 滑动窗口，键
  `ratelimit:admin:token:<tokenID>`）；阈值可用 `CONTFUL_ADMIN_TOKEN_RATE_LIMIT` 调整（正整数；空/非数字/`<=0` 回落 60）。
  超限 → `429 {"code":429,"msg":"token rate limit exceeded: this token is sending too many requests, retry later"}`；
  Redis 不可用时 **fail-open**（放行，只记日志）。限流发生在**鉴权成功之后**、写 `last_used` 之前；**JWT 通道不受影响**。
