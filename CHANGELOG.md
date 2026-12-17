# Changelog

所有重要变更记录。

格式基于 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.0.0/)，
版本号遵循 [语义化版本](https://semver.org/lang/zh-CN/)。

## [1.8.0] - 2026-12-17

> 本版本聚焦「**media（媒体）字段类型 P0 单选闭环**」：写侧强校验 → 落值 → 读侧展开（admin / OpenAPI REST / GraphQL）
> → 引用计数 → 删除保护，外加 `password` 字段类型收口。**零 DDL / 零表结构变更 / 零 ENUM 变更**（企业版可直接同步代码）。
> 多选 UI、GraphQL `[Asset]`、反向引用查询与 JSONB GIN 索引排 P1。

### Added

- **media 字段类型闭环（P0 单选）**
  - 值形态唯一事实源：`{"asset_ids":["<asset-uuid>"]}`（P0 单选也是 1 元素数组，P1 多选零迁移）；
    `text_value` 落归一化后的首个 asset id（供检索 / 反查；**media 不参与关键词搜索**）
  - 写侧校验（`POST/PUT /content/entries`）：值必须是对象 → `asset_ids` 必须是字符串数组 → 每个元素是合法 UUID
    → 去重后 ≤ 1 个（P0 单选硬限）→ asset 存在且属于当前站点 → 落在 `config.media.asset_types` 白名单内
    → 归一化后落库。**违反一律 400**，文案形如 `field <字段名>: <原因>`
    （例：`field cover: asset <uuid> not found in this site`、
    `field cover: asset <uuid> type 'video' is not allowed, allowed: [image]`）；
    超限有两种文案：`media single select only accepts 1 asset, got N`（未开多选）/
    `multi-select media is not supported yet (v1.8.0)`（存量 `config.media.multiple=true`，显式拒绝优于静默截断）
  - admin 读侧展开：`GET /content/entries?populate=<media 字段>`（列表与详情同一条路径）新增
    `_resolved.<field>[]`，元素 = `AssetSummaryItem`
    （`id/type/name/original_name/url/thumbnail_url/mime_type/width/height/alt/title`）。
    media 与 relation 共用 `_resolved` 命名空间、**值恒为数组**（P0 单选为 1 元素数组）；
    **asset 已删 / 跨站 / 软删时该 field 键不出现**（不写空键，与 relation 一致，前端按 `populate` 是否已请求降级）；
    不传 `populate` 时响应与 SQL 条数与 v1.7.1 完全一致
  - OpenAPI REST 读侧展开：`?populate=` 现在也认 media 字段，`fields.cover` 由裸 id 数组改写为
    `[ResolvedAsset]`（`id/type/name/filename/url/thumbnail_url?/mime_type/size/width?/height?/alt?/title?`，
    `filename` 取 `original_name`）；**asset 已被删 → `[]`**（不是 `null`、不是裸 id 数组）；
    缓存键复用既有 `:p=<hash>` 维度（无新参数、失效逻辑不变）
  - GraphQL 读侧展开：media 字段返回 `Asset` 对象
    （`id/url/filename/name/mimeType/size/width/height/duration/thumbnail/alt/title`）；
    解析不到（asset 已删 / 跨站 / 软删）→ 该字段 `null`
  - `used_count` 引用计数接线（U1）：`创建条目 / 更新条目 / 删除条目 / 批量删除条目` 四处在**同一个数据库事务**
    内增减计数（与条目写入同 tx，不会漂移）。口径 = 引用该资源的 **(entry, field) 对数**
    （同一字段内重复 id 只计 1）；更新走 new − old 差值（字段值没变 → 不产生 UPDATE）；
    删条目用 1 条 SQL 取该批条目的全部引用再扣减
  - 资源删除保护（Q4）：被引用且未 `force` 时
    - `DELETE /assets/:id` → **409** `data.blocked[{asset_id,name,used_count}]`
    - `DELETE /assets/batch-delete` → **整批拒绝**（不部分成功），`blocked[]` 列出全部被引用资源
    - `DELETE /assets/folders/:id` → **409** `data.folder_id` + `data.blocked_count`（不列 `blocked[]`；
      拦截范围含**子孙文件夹**，递归 CTE 统计）
    - 409 文案三选一：`资源正被 N 处内容引用，无法删除` / `N 个资源正被内容引用，无法删除` /
      `文件夹内有 N 个资源正被内容引用，无法删除`；`blocked[]` 顺序稳定（`used_count` 降序 → `asset_id` 升序）
    - 三个入口都支持 `?force=true`（只认 `true` / `1`）作为逃生阀 —— force 只跳过「被引用」这道保护，
      **不跳过站点归属校验**
  - `GET /assets?ids=a,b,c` 批量回查（对称 `options?ids=`）：去重保序、上限 100、
    非法 UUID → 400 `invalid ids: <项>`、去重后超限 → 400 `too many ids (max 100, got N)`（不静默截断）、
    空串 / 全空白 → 视为未传 ids（走常规过滤，不报错）。
    ⚠️ **未显式传 `page_size` 时后端把页大小提升到 `len(ids)`（≤100）** ——
    否则默认 20 会让 31 个 id 只回 20 条（静默丢数据）；显式传了 `page_size` 就完全按调用方的来。
    `total` = 命中数，`items` 排序仍是 `created_time DESC`（要按 `asset_ids` 顺序回填需前端自行重排）
  - 控制台：
    - 字段类型新增 `media`；Schema Builder 新增 media 配置面板（多选开关 / 允许的资源类型 / 最大数量），
      后两项与多选开关在界面上标注「仅多选时生效，当前版本固定为 1」
    - 新增 `MediaPicker`（媒体库选择弹窗）/ `MediaInput`（表单字段，含更换、移除、资源已删降级）/
      `MediaSummary`（只读摘要）三个组件 + `useAssetLabels` composable
    - 条目列表 media 列直接吃 `_resolved`（**额外请求数 = 0**）；回退判据是「本次请求是否已 populate」
      而不是 `_resolved.length` —— asset 已删时显示占位，**不会**触发 `/assets?ids=` 回查
    - 条目编辑弹窗改为带 `populate` 请求（弹窗内 media / relation 标签一次拿齐，0 额外请求）
    - i18n：新增 `mediaInput.*`、`mediaPicker.*` 与 `fields.mediaMultiple` / `fields.mediaAssetTypes` /
      `fields.mediaMaxCount` 等 key（9 个 locale 同步）

### Changed

- **GraphQL `Asset` 类型改为全字段可空（契约放宽，非破坏性）**：`id` / `url` / `filename` 此前是 NonNull，
  只要有 media 数据就会因 `Cannot return null for non-nullable field Asset.url` 打挂**整条查询**。
  现全部改为可空，并补齐 `name` / `duration` / `thumbnail` / `alt` / `title`；
  resolver 侧对等保证「asset 存在 → 完整对象；asset 已删 / 跨站 / 软删 → 整个字段 `null`」，
  **绝不返回半残对象**。现有查询无需改写
- **`password` 字段类型收口**：`POST/PUT /content/schemas/:id/fields` 不再接受 `field_type=password`
  （DTO `oneof` 移除 + 服务层 `model.AllowedFieldTypes` 白名单二次校验 → 400）。
  存量 password 字段**只读可用**（白名单只在 create/update 生效，读路径不拦）；DB 枚举 `field_type` **未改动**；
  控制台字段类型表同样不含 password
- `model.FieldTypes`（含 password 的死切片，全仓零引用）删除，替换为白名单 `model.AllowedFieldTypes`
  + 判定函数 `model.IsAllowedFieldType`；DTO `oneof` 与白名单的一致性由单测**反射断言**守住漂移
- **`?populate=` 分派表化**：不再只认 `relation`（`populateKindOf` 返回 `relation` / `media` / 空）。
  未登记的字段类型仍然**绝不进展开路径**（避免 text 字段里的 UUID 被当引用查库）。
  字段数上限 5、深度 1、`too many refs to resolve` 文案均未改；单请求上限仍是 200，
  但改为 relation refs + media asset ids **合并计数**（不按类别各给一份配额）
- **`DELETE /assets/*` 语义变更**：从「无条件删除」变为「被引用就 409」；
  同时现在强制要求站点上下文（缺 `X-Site-ID` → 401）与站点归属（跨站按 404）

### Fixed

- **清空字段值落库 500（联调阻断缺陷）**：`contful_entry_values.value` 是 `JSONB NOT NULL`，
  而 `parseAndValidateValues` 对清空（`value == nil` 或 media 归一化结果为 nil）仍生成 `EntryValue`
  且 `Value = nil` → 写库触发 `SQLSTATE 23502` → 500；AC2「清空也能保存」因此不通过。
  现清空（`cover: null` / `{"asset_ids":[]}` / `{}`、`title: null` 等）**不再产生 `entry_values` 行**
  （对齐架构文档 §2.1「未填 / 清空 → 值不存在（不写 entry_values 行）」）；relation/media 校验仍先跑，
  非法值照旧 400。顺带修掉同类入口：文本字段传字符串 `"null"` 被 `json.Unmarshal` 解成 typed nil map
  也会 23502（现在按普通文本落 `{"value":"null"}`，不丢文案）。零 DDL
- **relation 字段非法值从 500 改为 400**：`validateRelationValue` 的 6 处校验此前返回裸 `fmt.Errorf`，
  落进 handler 的 `default: InternalError` → 客户端看到 500。现统一为 `*FieldValueError`
  （`field <字段名>: <原因>`）→ 400；handler 新增 `ErrInvalidFieldValue` 的 400 分支
  （media 的校验走同一条通道）
- **资源删除的跨站删除面（既有安全洞）**：`DELETE /assets/:id`、`DELETE /assets/batch-delete`、
  `DELETE /assets/folders/:id` 此前不做站点归属校验（拿到别站的资源 UUID 就能删）。
  现三个入口都要求站点归属，跨站 / 已软删 / 不存在一律 **404 且同一响应**（不泄露存在性）；
  批量删除里只要有一个 id 不在本站就**整批拒绝**
- **删除文件夹绕过引用保护**：`AssetRepository.DeleteFolder` 在事务里直接把文件夹下的资源删掉，
  绕过了单资源的 `used_count` 保护。现先用 `CountReferencedInFolder`（递归 CTE，含子孙文件夹）拦一道
- **GraphQL media 分支读了两个从未被写入过的键**（`media_id` / `url`）→ media 字段恒返回 `null`；
  已按新值形态整块替换并删掉这两个错键
- **控制台媒体库列表恒为空（既有 bug）**：`getAssets()` 委托的 `assetApi.list()` 把 axios 的
  `response.data`（即整个信封 `{code,msg,data}`）标注成了 `AssetListResponse`，调用方读 `res.items`
  永远 `undefined` → 媒体库页渲染空列表。现改为委托 `listAssets()` 并统一读 `res.data.items` /
  `res.data.total`（信封形态与其它 api 模块一致，类型与运行时一致）
- openapi 表名守卫测试把 `assets` 补进 `unprefixedTableNames`（新 asset 仓库若误写裸表名会被抓）

### Known Issues

- `GET /assets/:id` 与 `PUT /assets/:id` 仍无站点归属校验（本期只修了 Delete 系列）
- 控制台删除资源时尚未消费 409 的 `data.blocked`（后端已拦截，前端只得到失败提示）；
  逐条列出「被哪几个资源挡住」属后续增强
- `DELETE /assets/folders/:id` 的引用拦截范围（递归 CTE，含子孙文件夹）比实际删除范围
  （仓库层只递归一层子文件夹）更广：**多拦不漏删**，孙级资源残留属既有缺陷，另开 issue

### Migration

- 无需数据库迁移（零 DDL）：`contful_assets` / `contful_entry_values` 结构未变，`field_type` 枚举未变
- **`DELETE /assets/*` 的调用方**：被引用的资源现在返回 409 而不是删除成功 ——
  要么先解除内容引用，要么显式加 `?force=true`（越过保护删除，引用方读侧降级为占位）
- **`DELETE /assets/*` 必须带 `X-Site-ID`**（缺 → 401）
- 存量 media 字段里若有非 `{"asset_ids":[…]}` 形态的历史数据：**读侧全部容错**（跳过 / 降级占位，
  不 panic 不 500），但① 再次保存该条目时需改成合法形态（属预期的写入校验收紧）；
  ② **`used_count` 只按主路径形态计账**，带壳历史形态不会被计入（删除条目时也就不会被扣减）
- 存量 `password` 字段：只读可用；再次编辑该字段定义会返回 400，请改用 `text` 或删除该字段
- GraphQL 客户端：`Asset.id` / `Asset.url` / `Asset.filename` 由 NonNull 改为可空，
  若解析器假设它们必有值请补兜底
- 控制台权限：填写 media 字段的用户需同时具备 `asset:read`，否则媒体选择器提示无权限（`mediaPicker.noPermission`）

## [1.7.1] - 2026-12-17

> 修补 v1.7.0 联调时暴露的 2 个 **pre-existing** GraphQL 缺陷（v1.6.11 起就存在）：
> 一个让「不传 `orderBy` 的列表查询」必然 SQL 报错，一个让含 `-` 的 slug 打挂**整站** GraphQL schema。
> 两处都只动 openapi 的 GraphQL 层，REST / admin 行为不变。

### Fixed

- **GraphQL `orderBy` 默认值被当成 SQL 列名**：列表查询不传 `orderBy` 时，参数默认值
  `createdAt_DESC` 被原样拼进 `ORDER BY` → `ERROR: column "createdat_desc" does not exist (SQLSTATE 42703)`，
  即**任何不传 `orderBy` 的列表查询都是错的**。现引入列名白名单归一化（`normalizeOrderBy`）：
  GraphQL 风格 `createdAt_DESC` → `created_time DESC`；**老客户端传 `created_time DESC` 原样可用**；
  支持逗号分隔多列；未识别字段被丢弃并回落默认排序（同时收掉了 `orderBy` 原样拼接的注入面）。
  参数的 `DefaultValue` 保持不变（仍是 `createdAt_DESC`，introspection 契约零变更）
- **GraphQL 类型名 / query 字段名含 `-` 导致整站 schema 构建失败**：content schema 的 slug 允许
  kebab-case（`^[a-z][a-z0-9-]*$`），但 GraphQL 标识符必须匹配 `^[_a-zA-Z][_a-zA-Z0-9]*$` →
  带 `-` 的 slug（如 `itest-article`）让 `graphql.NewSchema` 报
  `Names must match ... but "itest-articleBySlug" does not.`，**该站点所有 GraphQL 查询全部不可用**。
  现将 slug 转为合法标识符并保证全局唯一：`itest-article` → 字段 `itestArticle` /
  `itestArticleBySlug` / `itestArticleById`、类型 `ItestArticle`；**合法 slug 的字段名完全不变**
  （`itestarticle` 仍是 `itestarticle`，零回归）。撞名（如 `a-b` 与 `a_b` 都派生类型 `AB`）由分配器
  追加数字后缀去重（`AB2`），并预置内置字段/类型（`_schemas` / `Query` / `PageInfo` / `Asset` /
  `RelationRef` / `ContentSchemaInfo` / `Site`）与派生名（`*BySlug` / `*ById` / `*Connection`）不冲突。
  顺带：自定义字段名含 `-` 或为空时不再让整张 schema 构建失败（前者以合法名注册并用 Resolver 读回原始 key）

## [1.7.0] - 2026-12-17

> 本版本聚焦「**relation populate 读侧展开**」：列表/详情一次请求带出被引用条目的摘要，
> 消灭前端的 N+1 回查。**不传 `populate` 时三处响应与 v1.6.11 逐字节一致**（零争议兼容）；
> 深度 2 嵌套展开排 v1.7.1。

### Added

- admin `GET /content/entries?populate=<field[,field]>`：列表页一次请求展开 relation 字段，
  响应新增 `items[]._resolved.<field>[]`（最多 5 个字段、1 跳）
- admin `GET /content/entries/:id?populate=`：单条查询改为同一套参数校验（此前直接 `strings.Split`，无任何上限校验）
- OpenAPI REST `GET /api/v1/content/:slug?populate=` 与 `GET /api/v1/content/:slug/:id?populate=`：
  点名字段的裸 refs 就地替换为摘要数组 `[{id, schema_slug, title, slug}]`；缓存 key 末尾追加
  canonical 段 `:p=<sha1[:8]>`（`populate=a,b` 与 `populate=b,a` 同 key；不传 populate 时老 key 完全不变）
- GraphQL：新增 `RelationRef { id schemaSlug title slug }` 对象类型，relation 字段返回 `[RelationRef]`
  （`schemaSlug` 的值是**内容模型 slug**，字段名带 `Slug` 以区别于 relation 载荷里的 `schema` = schema UUID）
- admin `GET /content/entries/:id/references`：反向引用只读查询（谁引用了本条目，含 `title` / `updated_at`，站点内隔离、`LIMIT 200`）
- 控制台：列表 relation 列直接吃后端 `_resolved`（0 个额外请求）；条目编辑弹窗新增「被以下条目引用」只读区块
- 控制台：`useRelationLabels.prewarmRelationLabels()` —— 用后端摘要预热共享标签缓存
- i18n：新增 `content.referencedBy` / `content.noReferences`（9 个 locale 同步）

### Changed

- **BREAKING（GraphQL）**：relation 字段类型由 `String`（此前**恒为 `null`**，见下）改为 `[RelationRef]`，
  取值由 `null` 改为数组（解析不到时为 `[]`）。GraphQL **没有** `?populate` 开关，因此不存在"不传就不变"的兼容路径，
  现有查询需按下方迁移说明改写
- **`_resolved` 载荷摘要化**：`GET /content/entries/:id?populate=author` 的 `_resolved.author[]` 元素由
  「完整 `EntryResponse`（含 values / version_history）」收紧为 `EntryOptionItem` 摘要
  `{id, schema_id, schema_name, title, updated_at}`；跨站与软删条目不再出现在结果里
- populate 参数统一规则（admin 与 OpenAPI 双端一致）：1 跳上限、去重后 ≤ 5 个字段、字段名白名单
  `^[A-Za-z0-9_-]{1,200}$`、结果 canonical 排序；超限一律 **400 且指出哪一项超限**
- GraphQL `RelationRef.schemaSlug` 的值是 **schema slug**，而 relation 值载荷里的 `schema` 是 **schema UUID**
  （避免同名不同义：字段名显式带 `Slug`，REST 侧对应 `schema_slug`）
- 删除保护 409 响应的 `referencing_entries` 元素新增 `schema_id` / `schema_slug` / `title` / `updated_at`（只增字段，向后兼容）

### Fixed

- **`GET /content/entries/options` 路由未注册（N9，阻断级）**：`main.go` 从未注册该静态路由，
  请求落到 `/content/entries/:id` → `uuid.Parse("options")` 失败 → 恒 400 `invalid entry id`。
  结论：v1.6.10 的 relation 标签回填在**生产路径上从未生效**（前端静默吞错，退化成 id 前 8 位）。已注册路由
- **跨站引用解析泄漏（N2）**：populate / 引用解析的批量查询缺 `site_id` 与 `deleted_time` 隔离，
  任何站点的条目 UUID 都能被解析出标题。改为复用同时带 `e.site_id = ?` 与 `e.deleted_time IS NULL` 的原语，
  并删除无隔离的 `GetByIDsWithValues`
- **发布/更新/取消发布/删除后 OpenAPI 内容缓存不失效（R5）**：admin 侧内容变更后自动失效该站点
  的 `contful:content:{site}:*`（含新增的 `:p=<hash>` 段）；只改 draft 不触发
- `ListBySite`（不带 `schema_id` 的列表）缺 `Values` 预载导致 populate 恒空（R9）：仅在带 `populate` 时按需预载，
  不传时 SQL 条数与 v1.6.11 完全一致
- admin 列表关键词搜索 SQL 引用错表名 `ev.entry_id = entries.id`（真实表名 `contful_entries`）→ 已修正（N8②）
- 删除 service 层死代码 `applyRelationFilter`（仓库层同名私有函数才是唯一在用的实现）（N8①）
- 新增 `contful_entry_values (value jsonb_path_ops)` GIN 索引，加速反向引用查询的 `@>` 谓词（N6）；
  存量库请单独执行 `db/upgrade_v1.7.0_gin_index.sql`（`CREATE INDEX CONCURRENTLY`，可与发布解耦）

### Migration

- **GraphQL 查询**：把 relation 字段从标量改为子选择集

  ```graphql
  # v1.6.11（此前恒为 null，读不到任何数据）
  query { article(first: 20) { edges { author } } }

  # v1.7.0
  query { article(first: 20) { edges { author { id schemaSlug title slug } } } }
  ```

  `schemaSlug` 返回的是内容模型 slug；解析不到（未发布 / 软删 / 跨站 / 已删除）的引用不会出现在数组里。
- **admin `_resolved` 消费方**：按 `EntryOptionItem`（`id/schema_id/schema_name/title/updated_at`）读取，
  不要再按完整 `EntryResponse` 取 `values`（控制台此前未消费该字段，无影响）。
- **`?populate=` 超限**：深度 > 1、字段数 > 5、单请求 ref 总数 > 200 一律返回 400 并指出超限项，
  不做静默截断。深度 2 嵌套展开计划在 v1.7.1 提供。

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
