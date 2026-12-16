# Changelog

所有重要变更记录。

格式基于 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.0.0/)，
版本号遵循 [语义化版本](https://semver.org/lang/zh-CN/)。

## [1.6.11] - 2026-12-16

### Fixed

- openapi 服务 repository 表名缺 `contful_` 前缀修复（11 处）— 修复整个 openapi 服务不可用（#114）
- 条目状态变更增加校验与发布权限收敛：`PUT` 改 status 需 `entry:publish` 并补齐发布副作用（#115）
- 条目 create/update/publish/unpublish/delete 接入审计日志（#115）
- openapi bySlug 谓词修复（旧落库格式 `value->>'text'` → `text_value` / `value->>'value'`）
- 删除 openapi ContentSchema 幻影字段 Status

## [1.6.10] - 2026-12-16

### Added

- 关联条目标签批量回查：`GET /admin/api/v1/content/entries/options?ids=a,b,c`（最多 100 个 ID，跨 schema 一次回查）
- 条目列表 relation 列摘要渲染（`作者A +2`，单条直接显示标题），不再显示原始 JSON
- CI：i18n key 一致性检查（`yarn i18n:check`，en-US 缺失 / 任何语言多余 key 会 fail）
- 关联条目标签共享缓存层 `useRelationLabels`（详情页与后续列表 populate 共用）

### Changed

- i18n `fallbackLocale` 由 `zh-CN` 改为 `['en-US', 'zh-CN']`（非中文语言缺 key 时回落英文而非中文）
- 补齐 en-US 缺失的 37 个 key（`webhook.*` 整段、relation 相关 `fields.*` 等）
- 补齐 fr-FR / ja-JP / ko-KR（各 82 个）与 es-ES / fa-IR / pt-BR / ru-RU（各 47 个）的缺失 key，全部为该语言真实译文
- zh-CN 补齐 3 个孤儿 key（`storage.cloudConfig.cosBucketHint`、`storage.credentialNotice`、`storage.saved`），9 个 locale 统一为 968 个 key
- 镜像 tag 规则统一为 `postgresql-latest`（默认分支）+ `vX.Y.Z`（发布 tag），`latest` 保留为别名

### Fixed

- 编辑已有关联条目时，关联标签显示为 UUID（RelationInput 挂载时回填 schema 名与标题）
- `docker compose up` 拉不到镜像：compose 镜像引用与 CI 产物对齐为 `ghcr.io/contful/*`
- CI 缺 `packages: write` 权限与 QEMU（arm64 多架构构建）
- 英文界面下 Webhook 管理页与关联字段配置整页显示中文

### Docs

- CHANGELOG 补齐 v1.5.9 → v1.6.9
- 发布归档（SQL 脚本与安装指南）由工作空间的 releases/ 目录维护，不随本仓库提交

## [1.6.9] - 2026-12-16

### Added

- 新增 `relation`（关联条目）字段类型，完整链路支持：
  - 字段类型注册 + DTO + i18n 文案（T01）
  - 值校验、`options` 回查 API、`populate` 与列表过滤（T02）
  - Schema Builder 关联字段配置面板（T03）
  - `RelationInput` 关联字段搜索选择组件（T04）
  - 条目详情页集成与级联删除保护（T05）

### Changed

- Go 版本要求 1.26.10 → 1.27.5（Docker 镜像与 CI 同步对齐）
- 社区版组件版本升级

## [1.6.8] - 2026-07-13

### Changed

- 社区版组件版本升级

## [1.6.7] - 2026-07-08

### Changed

- 社区版组件版本升级（vue / tiptap / vite / eslint）

## [1.6.6] - 2026-06-22

### Changed

- 社区版组件版本升级

## [1.6.5] - 2026-06-17

### Changed

- Major 依赖升级
- ESLint 迁移至 Flat Config

## [1.6.3] - 2026-06-16

### Changed

- 社区版组件版本升级（npm 依赖 + Go 依赖）
- 同步企业版优化：zerolog 日志统一、错误忽略处补日志、`.gitignore` 修复

### Fixed

- TypeScript 类型债务清理（TD 2-8）

## [1.6.1] - 2026-06-04

### Changed

- 依赖升级（仅 minor / patch）

## [1.6.0] - 2026-06-02

### Added

- Webhook 事件通知系统（#102）
- Webhook 管理页面、Dashboard 优化，移除繁体中文（#103）
- GraphQL API（OpenAPI 服务侧，#101）
- i18n 新增 4 种语言：pt-BR / ru-RU / es-ES / fa-IR
- 多语言 README（pt / ru / es / fa）

### Changed

- 移除繁体中文（zh-TW）语言包，语言列表收敛为 9 种

### Fixed

- Docker 构建：Alpine 版本与 golang 镜像同步、UPX 压缩改为可选、`go mod download` 增加重试（多架构构建）
- Dockerfile.openapi 与 console 对齐（合并层、非 root 用户、注释统一）

## [1.5.9] - 2026-05-30

### Changed

- 版本号 1.5.7 → 1.5.9（含 2 项修复）

## [1.3.0] - 2026-05-27

### Added

- 定时发布排期功能（Cron 调度 + 日历视图）
- 仪表盘授权信息卡片
- Docker 多架构镜像构建（amd64 + arm64）
- PROXY 国内镜像加速

### Changed

- conf/ 目录重组（keys/ 与 ssl/ 分离）
- entrypoint.sh 完整重写
- 文件上传改用 StorageProvider 统一抽象

### Fixed

- Header 站点下拉刷新后消失（竞态修复）
- Layout 版本号动态读取 package.json

## [1.2.0] - 2026-05-20

### Added

- Docker 一键启动（auto-init）
- crypto_mode 可插拔加密架构（RSA/SM2）
- SM2+SM3+SM4 国密支持

## [1.1.0] - 2026-05-15

### Added

- API Token 管理
- 审计日志（HMAC 防篡改）

## [1.0.0] - 2026-05-01

### Added

- 多站点管理
- 内容模型 + 内容条目
- 媒体库（本地/OSS/S3/COS/OBS）
- RBAC 权限体系
- JWT 认证 + MFA 双因子
- Admin API + Open API
- Vue 3 管理后台（TDesign）

## 未单独发版的版本号

- 1.5.8 / 1.6.2 / 1.6.4：缺号，未单独发版（无对应 git tag 与发布物）→ 不臆造条目
- 1.4.0：未单独发版（无对应 git tag 与发布物），Webhook 相关 DDL 见 `db/upgrade_v1.4.0_webhook.sql`
- 1.6.1 之前的部分版本号仅有 CHANGELOG 记录、无独立 git tag，发布说明以本文件为准
