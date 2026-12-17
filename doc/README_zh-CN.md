# Contful

> 🏠 [返回首页](../README.md) &nbsp;|&nbsp; 🇨🇳 [简体中文](README_zh-CN.md) &nbsp;|&nbsp; 🇭🇰 [繁體中文](README_zh-TW.md) &nbsp;|&nbsp; 🇺🇸 [English](README_en.md) &nbsp;|&nbsp; 🇰🇷 [한국어](README_ko.md) &nbsp;|&nbsp; 🇯🇵 [日本語](README_ja.md) &nbsp;|&nbsp; 🇪🇸 [Español](README_es.md) &nbsp;|&nbsp; 🇧🇷 [Português](README_pt.md) &nbsp;|&nbsp; 🇷🇺 [Русский](README_ru.md) &nbsp;|&nbsp; 🇮🇷 [فارسی](README_fa.md)

开源 Headless CMS，支持多站点管理。

## 功能特性

- **内容建模**：内容模型（集合 / 单条）+ 13 种字段类型（文本、富文本、数字、布尔、日期、日期时间、邮箱、URL、JSON、枚举、**关联**、媒体、密码），字段支持默认值、校验、条件显示与拖拽排序
- **关联关系**：`relation` 字段可跨模型单选/多选；REST 与 GraphQL 均支持读侧一次展开被引用条目摘要（`?populate=`，1 跳、最多 5 字段），并提供反向引用查询与级联删除保护
- **发布流转**：草稿 / 已发布 / 已归档三态状态机，跨「已发布」边界的写操作统一受 `entry:publish` 权限约束；支持定时发布 / 定时下架与批量发布、批量下架、批量删除
- **媒体库**：文件夹树 + 图片尺寸识别 + 5 种存储驱动（本地 / S3 / 阿里云 OSS / 腾讯云 COS / 华为云 OBS）
- **权限体系**：RBAC 角色 + 10 组 27 项细粒度权限，权限元数据可由界面维护，前端路由级守卫
- **安全**：JWT 双 Token、登录密码非对称加密 + 一次性防重放、MFA（TOTP + 恢复码）、`crypto_mode` 支持国际算法（RSA/SHA-256/AES-256-GCM）与国密（SM2/SM3/SM4-GCM）、登录限流、数据完整性签名
- **开放能力**：Open API 提供 REST 内容读取（**当前只读**）与 **GraphQL**（按内容模型动态生成 schema）；API Token（按站点签发、可设过期、可撤销/重新生成）；Webhook 事件通知（`content.*` 5 类事件、HMAC 签名、失败重试）
- **多站点**：单实例管理多个站点，内容 / 媒体 / Token / 审计按站点隔离（`X-Site-ID`），站点级 locale 与时区
- **国际化**：控制台 9 种语言（中/英/日/韩/西/葡/俄/波斯/法），条目支持 locale 标记
- **运维**：系统配置中心（键值 + 类型 + 公开/系统标记）、缓存按站点 / 模型失效、仪表盘统计、Admin `/health` + `/ready`

## 技术栈

| 层级 | 技术 |
|------|------|
| 后端 | Go 1.27 / Gin / GORM |
| 前端 | Vue 3.5 / TDesign / Vite 8 |
| 数据库 | PostgreSQL 18 |
| 缓存 | Valkey 9 |

## 项目结构

```
contful/
├── admin/            # Admin API 服务（:9080）
├── openapi/          # Open API 服务（:8080）
├── console/          # Vue 3 控制台（:3000）
├── db/               # 数据库初始化脚本（init_pg.sql：DDL + 种子数据）
├── docker/           # Docker 配置（Dockerfile + docker-compose.yaml）
├── shell/            # 构建脚本
├── build/            # 编译产物（.gitignore）
├── logs/             # 日志文件（.gitignore）
└── uploads/          # 用户上传（.gitignore）
```

## 快速开始

### 默认账号

首次部署后使用以下账号登录管理后台：

| 字段 | 值 |
|------|-----|
| 邮箱 | `admin@contful.com` |
| 密码 | `contful@com` |

> ⚠️ **安全提示**：首次登录后请立即修改密码。

### 前置条件

- PostgreSQL 18
- Valkey 9+
- Go 1.27+
- Node.js 24+

### 方式一：Docker 部署

```bash
# 1. 构建镜像（在 contful/ 目录执行）
docker build -f docker/Dockerfile.console -t ghcr.io/contful/console:postgresql-amd64-latest .
docker build -f docker/Dockerfile.openapi -t ghcr.io/contful/openapi:postgresql-amd64-latest .

# 2. 编辑配置文件
#    - conf/console.yaml   # Console 服务配置
#    - conf/openapi.yaml   # Open API 服务配置
#    配置文件中已预置默认值，只需修改数据库密码等敏感信息

# 3. 启动服务
docker-compose -f docker/docker-compose.yaml up -d

# 访问
#   管理后台:  http://localhost         (Console + Admin API)
#   Open API: http://localhost:8080/   (直连)
```

> **提示**：构建命令在 `contful/` 目录执行，构建上下文为当前目录。

### 方式二：本地开发

```bash
# 1. 复制环境变量配置
cp .env.example .env

# 2. 启动数据库和缓存（使用远程或 Docker 本地）
docker run -d --name contful-postgres -p 5432:5432 -e POSTGRES_PASSWORD=xxx postgres:18-alpine
docker run -d --name contful-redis -p 6379:6379 redis:7-alpine

# 2. 初始化数据库
psql -h <host> -U <user> -d contful -f db/init_pg.sql


# 3. 构建
./shell/build.sh

# 4. 启动服务
./shell/dev.sh start

# 访问
#   管理后台:  http://localhost:3000   (Console + Admin API :9080)
#   Open API: http://localhost:8080/
```

### 方式三：分别启动

```bash
# 构建
./shell/build.sh console    # 构建 Console（Admin API + 前端）
./shell/build.sh openapi    # 构建 Open API

# 单独启动某个服务
./shell/dev.sh logs admin   # 查看 Admin API 日志
./shell/dev.sh status       # 查看服务状态
./shell/dev.sh stop         # 停止所有服务
```

## 脚本说明

| 脚本 | 用途 |
|------|------|
| `./shell/build-image.sh` | 构建 Docker 镜像（用于部署） |
| `./shell/build.sh` | 本地编译（生成 build/ 目录产物） |
| `./shell/dev.sh` | 本地开发启动（编译 + 运行） |

### 构建参数

```bash
# PostgreSQL 版本（默认）
docker build -f docker/Dockerfile.console -t ghcr.io/contful/console:postgresql-amd64-latest .
docker build -f docker/Dockerfile.openapi -t ghcr.io/contful/openapi:postgresql-amd64-latest .


# ARM64 平台
docker build -f docker/Dockerfile.console -t ghcr.io/contful/console:postgresql-arm64-latest --platform linux/arm64 .
docker build -f docker/Dockerfile.openapi -t ghcr.io/contful/openapi:postgresql-arm64-latest --platform linux/arm64 .
```

> **注意**：构建命令在 `contful/` 目录执行。使用 `--platform` 参数交叉编译时，`TARGETOS` 和 `TARGETARCH` 会自动适配。

## 服务说明

| 服务 | 端口 | 说明 |
|------|------|------|
| Console | 3000 | Vue 管理后台（开发模式） / 80（Docker） |
| Admin API | 9080 | 管理后台 API |
| Open API | 8080 | 内容 API（REST + GraphQL，**当前只读**），可水平扩展 |

## 站点默认配置

新站点创建时会自动写入以下默认配置（存储在 `contful_system_config` 表）：

| 配置项 | 默认值 | 说明 |
|--------|--------|------|
| `storage.driver` | `local` | 存储驱动：`local` / `oss` / `cos` / `obs` / `s3` |
| `storage.local.root` | `uploads` | 本地存储根目录 |
| `storage.local.base_url` | `/uploads` | 本地存储访问路径 |
| `integrity.enabled` | `false` | 是否启用数据签名（HMAC-SHA256） |
| `integrity.algorithm` | `HMAC-SHA256` | 签名算法 |
| `integrity.signing_key` | _(空) | 签名密钥，AES-256-GCM 加密存储；`integrity.enabled=true` 时自动生成 |

> **提示**：敏感配置（`integrity.signing_key` 等）通过 `CONTFUL_CONFIG_MASTER_KEY` 环境变量加密存储。
> 生产环境请设置 32 字节随机字符串作为主密钥：
> ```bash
> openssl rand -hex 32
> ```

## CLI 与 MCP

v1.9.0 起随仓库分发命令行工具 `contful` 与 MCP Server（`contful mcp serve`）。

- [CLI 与 MCP 使用指南](cli-mcp.zh-CN.md)（安装、`contful init/status`、`.mcp.json` 示例、15 个工具与 scope 要求）
- 集成验收脚本：`./shell/itest_v1.9.sh`

## 文档

- [快速开始](https://contful.com/guide/quickstart)
- [部署指南](https://contful.com/guide/deploy/)
- [系统架构](https://contful.com/guide/architecture/overview)
- [Admin API 文档](https://contful.com/api/admin-api/overview)
- [Open API 文档](https://contful.com/api/open-api/overview)
- [贡献指南](https://contful.com/about/developers)
- [更新日志](https://contful.com/guide/changelog)
