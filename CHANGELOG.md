# Changelog

所有重要变更记录。

格式基于 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.0.0/)，
版本号遵循 [语义化版本](https://semver.org/lang/zh-CN/)。

## [1.9.3] - 2026-12-18

> 本版本是 **v1.9.2 Known Issues 里那条「`draft_autosave_interval` 清空不可表达」的收口**
> （上一版标注「遗留，用户待定」；用户选定**方案 B**）。**无新功能、零 DDL、零表结构 / 枚举变更**。
>
> 核心：admin 的更新类 DTO 引入 `Optional[T]` 三态，让「清空」在**类型层面**可表达；
> CLI 侧 v1.9.1 为绕过这条限制打的补丁（`Kept` / 清空 config 发 `{}`）全部撤销。

### ⚠️ 行为变化（升级前必读）

1. **`null` = 清空**（`PUT /content/schemas/:id` 与 `PUT /content/schemas/:id/fields/:fieldId`）。
   下列字段的请求体现在是**三态**，语义统一：
   `缺省（键不出现）` = 不改｜`null` = **清空**｜有值 = 改值。

   | 接口 | 字段 | 清空后落库 |
   | --- | --- | --- |
   | `PUT /content/schemas/:id` | `draft_autosave_interval` | `NULL` |
   | `PUT /content/schemas/:id/fields/:fieldId` | `default_value` / `conditional_display` | `NULL` |
   | 同上 | `config` / `validation` / `display` | `{}`（这三列是 `JSONB NOT NULL`，落不了 NULL） |

   → 以前这些字段发 `null` 是**空转**（`*T` 的 null 与缺省解出来都是 `nil`，service 的
   `if req.X != nil` 直接跳过），现在会真的清掉。任何「照抄响应体整包回发」的自研脚本
   要留意：响应里为 `null` 的字段回发即被当作「清空」（结果一致，只是从空转变为真写）。
2. **`draft_autosave_interval: 0` 是合法值，不是清空**：`0` → 落 `0`；清空只有 `null` 一条路。
   `sort_order: 0` 同理（它本来就不是可选字段）。
3. **`conditional_display` 以前完全写不进去**（v1.9.1 及以前的无声明缺口）：
   `POST .../fields` 与 `PUT .../fields/:fieldId` 的 service 都没读这个字段 —— 请求带上了也
   静默丢弃（CLI 因此在「模型带条件显示」时反复 PUT 不收敛）。**本版接通**：create 与 update 都生效，
   清空发 `null`。
4. **CLI `schema import` 不再出现「服务端不支持清空」的 `keep` 动作**：清空现在**发得出去**
   （统一发 `null`），所以差异会真的写下去并在下一次 import 收敛。
   → 上一版会被跳过、留下「元数据无差异（draft_autosave_interval 服务端不支持清空）」提示的模型，
   **升级后第一次 import 会真的把那一项清掉**（文件里没写该字段 = 你要清空它）。
   不想清空就先在 YAML 里把它写回原值。
5. **CLI 文件形态里 `{}` 的语义分两类**（v1.9.3 QA L2）：
   - `config` / `validation` / `display`：**`{}` 等价于「没写」**（都发 `null` 清空）。
     原因是文件形态（`map` + `omitempty`）放不住空对象 —— 服务端存 `{}` 时导出**不会**
     写出 `config: {}`，既然文件里两者同一个字节，就只能当同一件事，否则导出→导入永不收敛。
   - `default_value` / `conditional_display`：**`{}` 是一个合法值**（「默认值 / 条件是个空
     对象」），不会被当成清空；只有「没写」或显式 `null` 才清空。
     这两个字段是 `any`，`default_value: {}` 能原样往返（yaml.v3 不省略 `any` 里的空 map），
     所以「默认值为空对象」**可表达**；万一以前被当清空吞掉，现在起要写成 `{}` 才保留。

### Added

- `admin/internal/model/optional.go`：`Optional[T]`（方案 B 三态可选字段）
  —— `set` + `value *T` 两个**未导出**字段（`Optional[int]` 的 `0` 与 `null` 必须能分开，
  只有 `*T` 做得到），对外只有 `IsSet()` / `IsNull()` / `HasValue()` / `Get()` / `Ptr()`；
  构造器 `Some(v)` / `Null[T]()`；`UnmarshalJSON` 保留三态（缺省键 encoding/json **不调用**
  本方法 → `IsSet()==false`），`MarshalJSON` 把「缺省」与 `null` 都编码成 `null`。
- `admin/internal/service`：`clearableJSONB`（清空 → `{}`，保住 `JSONB NOT NULL`）与
  `nullableJSONB`（清空 → `nil` → NULL）；两者都是纯函数，落库形态由它们**唯一**决定。

### Changed

- `admin/internal/model/schema_dto.go`：`ContentSchemaUpdate.DraftAutosaveInterval`
  `*int` → `Optional[int]`；`FieldUpdate` 的 `Config` / `Validation` / `Display` /
  `DefaultValue` / `ConditionalDisplay` `*JSONB` → `Optional[JSONB]`。
  **其余 `*T` 一律不动**，逐字段的判定理由写在该文件两个结构体的注释里
  （能清空的用 `null`、字符串的「清空」用 `""` 就够、NOT NULL 的 bool/int 没有 null 语义）。
  `ContentSchemaCreate` / `FieldCreate` **不动**（创建时没有「不改」这一态）。
- `admin/internal/service/schema.go`：`Update` / `UpdateField` 改判 `IsSet()`；
  新增 `conditional_display` 的 create / update 接线（见行为变化 3）。
- `cli/internal/yamlfs/schema.go`：**撤销 v1.9.1 的 workaround** —— 删掉
  `Diff.Kept`、`jsonbClearable`、「清空只记 kept 不进 patch」的全部分支；所有清空统一进
  `Patch` 并发 `null`。新增 `jsonbColumnPatchValue` / `equalJSONBColumn`（仅 config /
  validation / display 三列：`{}` ≡ 没写）与 `nullablePatchValue`（default_value /
  conditional_display：只有没写 / `null` 才是清空，`{}` 是合法值）—— 两类语义的分界与
  理由见行为变化 5。
- `cli/cmd/schema.go`：删除 `keep` 动作的产出与「服务端不支持清空」的提示文案。
- `console/src/api/schema.ts`：`ContentSchemaUpdate.draft_autosave_interval` 与
  `FieldUpdate` 的 5 个 JSONB 字段类型补 `| null`（只影响类型标注，Console 表单未改）。
- `cli/cmd/fake_admin_test.go`：假服务端的 PUT 语义对齐新 admin（`null` 清空 / `{}` / NULL），
  并补上 `conditional_display` 的 create / update 支持；JSONB 列收到**非对象**值改为 400
  （真服务端在 `Optional.UnmarshalJSON` 就失败），不再静默降级成 `{}`。

### Tests

- `admin/internal/model/optional_test.go`：三态编解码（`{}` / `null` / 值 / **`0` 不是清空**）、
  `Optional[JSONB]` 的「空对象 ≠ null」、构造器与 `Marshal`、`Ptr()` 不别名、
  类型不匹配的错误文案**不含内部类型名**（用户可读）。
- `admin/internal/handler/schema_optional_binding_test.go`：gin `ShouldBindJSON`（含 validator）
  能绑 `Optional[T]`（它内部是未导出字段）且三态原样保留。
- `admin/internal/service/schema_optional_test.go`：清空落库形态（`driver.Value()` 级别：
  `{}` vs SQL NULL）。
- `admin/internal/service/schema_optional_wiring_test.go`：`if req.X.IsSet()` 的**接线守卫**
  （源码断言：入口必须是 `IsSet()` 而非 `HasValue()`/`Get()`、5 个字段各自走对翻译函数、
  `CreateField` 的 `ConditionalDisplay` 不许再丢）。
- `admin/internal/repository/save_null_columns_test.go`：`Save()` 的 **SET 与落库形态**
  （手搓 `gorm.Statement` + `callbacks.ConvertToAssignments`，不连 DB）：nil → SQL NULL、
  `{}` → `{}` 文本、`draft_autosave_interval=0` 照样进 SET（不能被当成零值跳过）。
- `cli/internal/yamlfs/schema_test.go`：清空进 patch 且发 `null`、`0` 作为值发出、
  JSONB 三列「空对象 ≡ 缺省」、`default_value: {}` 是**合法值**（可往返、不被当清空）。
- `cli/cmd/sync_test.go`：`TestSchemaImportClearDiffConverges` 按新语义改写（第一次 import
  真的清掉 `draft_autosave_interval` / `config`，第二次零 PUT）。

### Known Issues（本版新增/遗留）

- **`Optional[T].MarshalJSON` 把「缺省」也编码成 `null`**（v1.9.3 QA L4，设计取舍）：
  这两个 DTO 只做**入参**，编码侧区分「缺省 / null」没有意义，所以编码统一成 `null`
  （见 `model/optional.go` 注释）。**若将来要把 `Optional` 用于回写 / 序列化给别人用**，
  必须先把「缺省」这一态编码成「省略该键」（`omitempty` 做不到 —— Go 的 `omitempty`
  不认自定义类型的零值语义）或换成显式方案，否则「不改」会在往返后变成「清空」。
  当前只有 5 + 1 个入参字段用它，且没有回写路径，本版不动。
- **`default_value` 只能是 JSON 对象**（既有，本版不动）：`FieldCreate` / `FieldUpdate` 的
  `DefaultValue` 是 `*JSONB` / `Optional[JSONB]`，而 `default_value` 列是任意 `jsonb`
  （`api.Field.DefaultValue` 是 `interface{}`）。给 text 字段设字符串默认值
  （`"default_value": "无标题"`）会解码失败 400（现在报的是用户可读的
  `invalid value: expected an object, got a string`，不再是内部类型名）。要修得把实体
  字段类型一起改成通用 JSON，属单独一票。**本版只保证「清空」这一条路通了**。
- 其余 v1.9.2 Known Issues（entry / asset 签名算法未跟 `crypto_mode`、
  `DefaultSigner.Algorithm()` 标签、`PUT /assets/:id` 未校验 `folder_id` 站点归属）不变。

### Migration

1. **无新 DDL**（v1.9.0 的 `db/upgrade_v1.9.0_token_scopes.sql` 前提仍不变）。
2. **直接替换二进制**（admin / cli / console），无中间步骤。
3. **CLI 用户自查**：升级后第一次 `schema import` 会把 YAML 里**没写**的
   `draft_autosave_interval` / `config` / `validation` / `display` / `default_value` /
   `conditional_display` 真的清掉（见行为变化 1、4）。想保留旧值就先在 YAML 里补上。
4. **自研脚本自查**：是否依赖「发 `null` 什么都不改」（见行为变化 1）；
   是否有「照抄响应整包回发」的调用（`null` 现在会真写）。

## [1.9.2] - 2026-12-17

> 本版本是 **v1.9.1 的四项遗留缺陷收口**（A1–A4）：审计行签名 / 文件夹递归删除 / 资源读写站点归属 / Console 409 明细。
> **无新功能、零 DDL、零表结构变更、零 openapi / cli 改动** —— 全部落在 `admin` 与 `console`。

### ⚠️ 行为变化（升级前必读）

1. **`contful_audit_logs.data_signature` 开始有值**（v1.9.0 起就列为 Known Issue）。
   新写入的审计行会带上 `HMAC-SHA256` 十六进制签名（64 字符；`crypto_mode=sm` 时是 `HMAC-SM3`，
   见行为变化 6）；**历史行的 `data_signature` 仍为空**，
   且**不会回填** —— 审计表有防篡改 `BEFORE UPDATE` 触发器（`prevent_audit_logs_update`），任何 `UPDATE` 都会抛异常。
   → `/integrity/verify?entity=audit_log` 对**老行**仍返回 `{"valid": null, "reason": "not_signed"}`（预期行为，不是错误）；
   对**新行**返回 `{"valid": true}`。
2. **签名密钥必须按 hex 提供**（config 中心的 `audit.signing_key` 本来就是 hex，形态未变）。写侧以前把 hex **字符串本身**
   当 HMAC key 用，现在与读侧 `service.NewIntegrityService` 对齐 —— 按 `hex.DecodeString` 取 **32 字节原像**。
   不是「合法 32 字节 hex」时退回原文（兼容把原始密钥直接塞进 context 的调用方）。
3. **`GET /assets/:id` 与 `PUT /assets/:id` 需要 `X-Site-ID`，且只认本站资源**：
   缺站点 → `401 unauthorized`；跨站 / 不存在 / 已软删 → `404`（**同一响应**，不泄露存在性）。
   `PUT /assets/:id` 的错误映射也修正为 `404 / 409 / 500`（此前一律 500）。
   → 自研脚本里「不带 `X-Site-ID` 直接 GET/PUT 资源」的调用会开始 401/404。
4. **`DELETE /assets/folders/:id` 真的递归删除任意深度**：此前只删一层子文件夹 + 直属资源，
   孙级及更深的子文件夹与其中的资源会**残留**（孤儿数据）。现在整棵树在同一事务里软删。
   → 以前「删了根目录却还能看到孙级资源」的历史残留数据**不会自动清理**，需要手工处理。
5. **`GET /assets/:id` 的 404 文案由「资源不存在」改为 `asset not found`**（v1.9.2 QA L4）：
   该接口的错误现在统一走 `handleAssetError`，与 `DELETE /assets/:id` / `PUT /assets/:id`
   等 Delete 系列**同一响应**（跨站 / 不存在 / 已软删同一个 404 + 同一个 msg，不泄露存在性）。
   → 依赖旧中文文案做字符串匹配的自研脚本/前端需要改；**Console 中文界面下这两条提示会显示英文**
   （`asset not found`）—— Console 直接展示后端 msg，未做前端二次翻译。
6. **`crypto_mode=sm`（国密）下审计验签改用 HMAC-SM3**（v1.9.2 QA H1）：写侧一直按注入的
   `crypto.Hasher` 算 HMAC-SM3，但读侧 `/integrity/verify` 把算法硬编码成 `HMAC-SHA256`。
   A1 修好（签名真的落库）之后，国密模式下**合法行**会被判 `signature_invalid`（v1.9.1 因为
   `data_signature` 恒为空是 `not_signed`，反而没有假阳性）。现在验签算法跟 `crypto_mode` 走，
   返回体里的 `alg` 在国密模式下是 `HMAC-SM3`。**rsa 模式逐字节不变**。

### Fixed

- **A1 · `contful_audit_logs.data_signature` 恒为空**：根因是 GORM callback 的表名判定写的是**逻辑名**
  `"audit_logs"`，而 `scope.Statement.Table` 的实际值是 model 的 `TableName()` = **`"contful_audit_logs"`**
  （`Statement.Parse` 里 `stmt.Table = stmt.Schema.Table`）→ 回调永远提前 return。
  同源的 `signBusiness`（`"system_users"` / `"schemas"`）一并修：表名判定抽成
  `shouldSignAudit(table)` / `businessEntityOf(table)`，表名取自 `model.*.TableName()` 不硬编码；
  `entityType` 仍是**逻辑名**（`system_users` / `schemas`）—— 与 `UserService.VerifyUser` /
  `SchemaService.VerifySchema` 用的 entity 名一致（`/integrity/verify` 只认 `entry` / `asset` /
  `audit_log`，不认 `system_users` / `schemas`，那两个走各自的 `/users/:id/verify`、`/content/schemas/:id/verify`）。
  同时对齐了写侧与验签侧的三处口径分歧（此前被「恒为空」掩盖）：
  payload（写侧 `action=…&level=…` vs 读侧 JSON map）→ 统一为 `audit.CanonicalAuditPayload`（唯一事实源，
  输出与 v1.9.1 的 `service.buildAuditCanonicalPayload` **逐字节一致**）；
  HMAC key（hex 字符串 vs 32 字节原像）→ 见行为变化 2；
  签名覆盖的 `id` / `created_time`（回调时还是零值）→ 回调内补值并 `SetColumn` 写回，与落库值一致。
  **`created_time` 在规范 payload 里统一 `.UTC()`**（QA M2）：`json.Marshal(time.Time)` 输出带时区偏移的
  RFC3339Nano，同一个瞬间在不同 TZ 的节点上是两个不同的串 —— 写侧与 `/integrity/verify` 落在不同 TZ
  的 pod 上时会假失败。写侧补值也改为 `time.Now().UTC().Truncate(time.Microsecond)`（时区不再敏感，
  精度仍须对齐 timestamptz 的微秒）。
- **A2 · `DeleteFolder` 只递归一层子文件夹**：改用**递归 CTE**（`folder_tree`，与 `CountReferencedInFolder`
  同一形状、同一站点继承），两条 `UPDATE`（先树内资源、再文件夹树）在**同一事务**里软删。
  v1.9.1 的「拦得比删得深」（U5 / N-1）错位随之消失。
  资源侧 `UPDATE` 另带 `site_id = ?`（QA L6，与 `CountReferencedInFolder` 的 `a.site_id = ?` 同口径）——
  `folder_id` 指向本树但自身属于别站的脏数据不会被误删；`DeleteFolder` 因此多一个 `siteID` 入参
  （对称 `CountReferencedInFolder(ctx, siteID, folderID)`）。
- **H1 · `crypto_mode=sm` 下审计验签假阳性**：`IntegrityService` 新增 `hasher crypto.Hasher`
  （`NewIntegrityService` 按 `alg` 注入：`HMAC-SM3` → `*crypto.SM3Hasher`；其余 → nil 回退 SHA-256），
  `VerifyAuditLog` / `SignAuditLog` 走 `hmac()`（nil ⇒ 标准库 SHA-256，rsa 模式**逐字节不变**）；
  新增 `service.IntegrityAlgForCryptoMode` + `service.AlgHMACSM3` / `AlgHMACSHA256` 常量；
  `handler/integrity.go` 的 alg 改由 `integrityAlg()` 按 `crypto_mode` 决定（不再硬编码）；
  `main.go` 把 `audit.WithHasher` 的注入与 `DataSigner` **解耦**（只要 `GetCryptoProvider()` 可用就注入），
  与读侧 `integrityAlg()` 的判定条件严格对齐 —— 否则「Provider 不可用」那一档又会写读不一致。
- **A3 · `GET /assets/:id` 与 `PUT /assets/:id` 无站点归属校验**（F9 同源）：
  `service.Get/Update` 增加 `siteID` 入参并统一经 `getAssetInSite` → `assetRepo.GetByIDsAndSite`
  （强制站点隔离 + 软删过滤）；handler 先 `getSiteID(c)`（缺 → 401），错误一律走 `handleAssetError`。
- **A4 · Console 删除资源撞 409 看不到 `data.blocked`**：`media/List.vue` 的删除 catch 现在先
  `extractBlocked(error)`（`src/utils/asset-blocked.ts`，纯函数）—— 资源形态列出
  「哪条资源 / 被引用几处」，文件夹形态给数量提示；解析不出来才回落通用 `showError`。
  9 个 locale 补 4 个文案键（`media.blockedTitle` / `blockedTip` / `blockedRefCount` / `blockedFolderTip`）。

### Added

- `admin/internal/audit`：`shouldSignAudit` / `businessEntityOf` / `CanonicalAuditPayload` / `SignAuditRow` /
  `applyAuditIdentity`（纯函数，可脱离 DB 单测）；`EntitySystemUsers` / `EntitySchemas` 常量。
- `admin/internal/service`：`AssetService.getAssetInSite`（单资源读写共用的唯一取数入口）；
  `IntegrityService.hasher` / `hmac()`、`AlgHMACSHA256` / `AlgHMACSM3` 常量、
  `IntegrityAlgForCryptoMode(cryptoMode)`；`handler/integrity.go` 的 `integrityAlg()`。
- `console/src/utils/asset-blocked.ts`（`extractBlocked` / `BlockedInfo` / `BlockedRef`）+
  门禁 `console/scripts/check-blocked-logic.mjs`（`npm run blocked:check`，24 条断言，纯 node + 既有 tsc）。

### Known Issues（本版新增/遗留）

- **`entry` / `asset` 的 `data_signature` 仍固定 HMAC-SHA256**（既有，**写读自洽、不是假阳性**）：
  H1 只把 `audit_log` 的验签算法打通到 `crypto_mode`。`SignEntry` / `SignAsset` 走 `s.sign()`、
  `VerifyEntry` / `VerifyAsset` 走 `s.verify()`，两者都按存储 JSON 里的 `alg` 分派且默认分支是
  SHA-256 —— 所以在国密模式下它们照旧是 SHA-256（不是国密），但**能验过**。
  要对齐需要同时改 `s.sign()` / `s.verify()` 的分派与 `handler/entry.go`、`service/asset.go` 的 alg 入参，
  属单独一票（会波及既有条目的验签结论）。
- **`DefaultSigner.Algorithm()` 在国密模式下报 `HMAC-SHA256`**（既有，纯标签问题）：`auditHasher`
  传的是 `*crypto.provider`（内嵌 `Hasher`），而 `Algorithm()` 的 `switch h.(type) case *crypto.SM3Hasher`
  对这种包一层的值不命中。**实际算的仍是 SM3**，只是标签/启动日志说 SHA-256。仅影响可读性。
- **`PUT /assets/:id` 未校验 `folder_id` 的站点归属**（既有）：`asset.FolderID = req.FolderID` 直接落地，
  可以把本站资源挂到别的站点的文件夹上（`POST /assets` 上传时同理）。资源本身的读写已受 A3 保护，
  但 folder 一侧仍是缺口，建议后续单独一票。
- **`draft_autosave_interval` 清空不可表达**（遗留，用户待定，本版不动）。
- 其余 v1.9.1 遗留项（MCP 工具集启动期快照、MCP 无删除能力、`upload_asset` 仅本地绝对路径）不变。

### Migration

1. **无新 DDL**（v1.9.0 的 `psql -f db/upgrade_v1.9.0_token_scopes.sql` 前提仍不变）。
2. **直接替换二进制**（admin / console），无中间步骤。
3. **审计签名不会回填历史行**（见行为变化 1）；要「老行也有签名」只能导出后重算，属独立方案。
4. **自研脚本自查**：是否不带 `X-Site-ID` 调 `GET/PUT /assets/:id`（行为变化 3）；
   是否依赖「删文件夹后孙级资源还在」（行为变化 4）；是否按旧文案「资源不存在」匹配
   `GET /assets/:id` 的 404（行为变化 5）。
5. **国密部署**：`crypto_mode=sm` 下新写入的审计行是 HMAC-SM3 签名，`/integrity/verify` 的
   `alg` 字段随之返回 `HMAC-SM3`（行为变化 6）。切换过 `crypto_mode` 的实例注意：**切换前**
   写的审计行是按旧算法签的，切换后验签会 `signature_invalid` —— 换模式后建议不做历史行验签，
   或按需重算（不回填，理由同行为变化 1）。

## [1.9.1] - 2026-12-18

> 本版本是 **v1.9.0 的缺陷收口**：把 `[1.9.0]` 的 Known Issues 里的 4 条（`expires_in_days` 空操作 /
> admin Token 通道无限流 / `version` 不因内容更新递增 / 清空「最后一个字段」不可表达）与 1 条安全缺口
> （MCP `password` 字段不脱敏）全部修掉。**无新功能、零 DDL、零表结构 / 枚举变更**。
>
> ⚠️ **升级前提不变**：仍须先执行 `db/upgrade_v1.9.0_token_scopes.sql`（v1.9.0 的 DDL）；v1.9.1 本身**没有新 DDL**。

### ⚠️ 行为变化（升级前必读）

1. **`expires_in_days` 由「空操作」变为生效**：`POST /admin/api/v1/tokens` 传 `expires_in_days: 30` →
   `expires_time = now + 30 天`（此前该字段被 gin 静默忽略，实际签发出的是**永久** Token）。
   `0` = 永久；`< 0` → `400 invalid expires_in_days: must be >= 0 (0 = never expires)`；与 `expires_time` 同时给 →
   **以 `expires_time` 为准**（绝对值更精确）。`PUT /tokens/:id` 同理：不传 = 不动、`0` = 切成永久、`> 0` = 从当前时刻重算。
   → Console 里以前「选 30 天却拿到永久」的存量 Token **不会自动修正**（它们本来就是永久），需要重新编辑一次有效期。
2. **`PUT /content/entries/:id` 传 `"values": {}` 从 no-op 变为「清空该条目的全部字段值」**
   （缺省 `values` 或传 `null` 仍是「不动字段值」）。任何「无条件回发 `values: {}`」的自研脚本会开始清空字段值。
3. **`version` 随内容更新递增**：字段值 / `seo_title` / `seo_description` / `seo_keywords` / `sort_weight` / `locale`
   真的变了 → `version++`（此前只在发布 / 取消发布时递增）。仅 status 流转不涨；进入已发布态仍只 +1
   （同一请求里「发布 + 改内容」不重复加）。`version_history` **不变**（仍是发布流水）。
   → 依赖「改内容后 version 不动」的断言 / 脚本需要更新（本项目内 CLI `push` 的假服务端与
   `TestPullPushRoundTrip` 断言已同步）。
4. **admin Token 通道默认限流 60 次/分钟/token**（按 token id 的 Redis ZSET 滑动窗口）：
   超限 → `429 {"code":429,"msg":"token rate limit exceeded: this token is sending too many requests, retry later"}`；
   Redis 不可用时 **fail-open**（放行，只记日志）。旋钮：`CONTFUL_ADMIN_TOKEN_RATE_LIMIT`（正整数；空 / 非数字 / `<= 0` 回落 60）。
   **JWT 通道不受影响**（限流只在 Token 鉴权成功分支内判定）。

### Added

- `admin`：`model.CodeTooManyRequests = 429`；API Token 的 `expires_in_days` 入参（`APITokenCreate` / `APITokenUpdate`）
  与 `model.ResolveExpiresTime(now, current, expiresInDays, expiresTime)`（创建 / 更新共用的唯一归一点）。
- `admin/internal/middleware`：`RateLimiter.AllowToken(ctx, tokenID)`（Token 通道限流，key = `ratelimit:admin:token:<tokenID>`）、
  `RateLimiter.TokenRateLimit(max, window) gin.HandlerFunc`（需要给某条路由单独加更严阈值时的公开入口）、
  共用滑动窗口核心 `allowByKey`；`tokenRateLimiter` 接口（单测注入 fake，不依赖 Redis）。
- 配置旋钮 `CONTFUL_ADMIN_TOKEN_RATE_LIMIT`（每 token 每分钟请求数，默认 60）。
- `cli`（MCP）：`CONTFUL_MCP_REDACT_PASSWORD`（**默认开**，只认 `"0"` 关闭）+ 基于 schema 的 password 字段脱敏
  （值替换为 `***`，字段名按 schema id 缓存，TTL 与 SchemaCache 一致 60s）。

### Changed

- `admin/internal/service/entry.go`：`Update` 的非 DB 副作用抽成纯函数 `prepareEntryUpdate` / `applyEntryContentFields`
  （可脱离 DB 单测）；写值分支判定由 `len(req.Values) > 0` 改为 `req.Values != nil`（`Create` 保持原判定）。
- `pkg/api`：`EntryUpdate.Values` **去掉 `omitempty`**（`nil` → `"values": null`，空 map → `"values": {}`）——
  否则 `{}` 会被整个键吞掉，「清空全部字段」在客户端就发不出去。
- MCP 工具描述同步：`get_entry` / `list_entries`（password 显示为 `***`）、`get_entry_versions` / `update_entry`
  （version 语义）；`update_entry` 不再对「清空最后一个字段」报限制说明。`cli/cmd/push` 的帮助与并发检测注释同步。
- Console：Token 编辑弹窗按 `expires_time` 就近反推有效期下拉（不再恒显示「1 年」），且**只在用户改动下拉时**才发
  `expires_in_days`（避免「改个名字」把绝对到期时间抹成「从今天起 N 天」）。
- `doc/cli-mcp.zh-CN.md` / `doc/cli-mcp.en.md` §6「已知限制」逐条翻面为修复后的口径。

### Fixed

- **① `expires_in_days` 空操作**（Console 选 30 天实际签发永久）：admin 认这个字段并按天换算 `expires_time`；
  负天数 → 400（不是 500）。折算放在 `service/token.go` 的 Create / Update，`model` 层 helper，handler 零计算。
- **② admin Token 通道无限流（F38）**：`middleware.RateLimiter.AllowToken` 在 Token 鉴权**成功之后**、
  写 `last_used` **之前**按 token id 判定（401 优先于 429，被限流的请求不产生副作用）；`TokenOrJWT(...)` 增加 `limiter` 入参；
  `fail-open` 由接口契约显式表达（`err != nil` → 放行）。
- **③ MCP `password` 字段不脱敏**：`get_entry` / `list_entries` / `create_entry` / `update_entry` / `publish_entry` /
  `unpublish_entry` 的返回里 `field_type == "password"` 的值一律 `***`（服务端存的仍是明文）；
  **拿不到 schema 时不静默抹值**（原样返回 + stderr WARNING；写工具另加 `_notes`）。
- **④ `version` 不因内容更新递增**：见「行为变化 3」。
- **⑤ 清空「最后一个字段」不可表达**：见「行为变化 2」；MCP `update_entry` 把字段传 `null` 即可清空
  （合并结果为空时发 `values: {}`），不再返回「做不到」的 `_notes`。
- 仍未修复（不在本版范围，保留在 `[1.9.0]` 的 Known Issues 里）：`contful_audit_logs.data_signature` 恒为空、
  `draft_autosave_interval` 清空不可表达、MCP 工具集是启动期快照、MCP 无删除能力、`upload_asset` 仅本地绝对路径。

### Migration

1. **前提不变**：v1.9.0 的 `psql -f db/upgrade_v1.9.0_token_scopes.sql` 仍须先跑；v1.9.1 **无新 DDL**。
2. **直接替换二进制**（admin / openapi / console / `contful` CLI），无中间步骤。
3. **限流阈值**：默认 60 次/分钟/token 覆盖 MCP / CLI 的常规用法（`update_entry` 一次 = GET+PUT+GET）。
   某个自动化账号需要更高配额时设 `CONTFUL_ADMIN_TOKEN_RATE_LIMIT=<整数>` 并重启 admin。
4. **自研脚本自查**：是否「无条件回发 `values: {}`」（行为变化 2）、是否依赖「改内容后 `version` 不变」（行为变化 3）、
   是否依赖「传了 `expires_in_days` 仍是永久」（行为变化 1）。
5. **要临时关闭 MCP 脱敏**（不推荐）：`CONTFUL_MCP_REDACT_PASSWORD=0`。

## [1.9.0] - 2026-12-18

> 本版本聚焦「**API Token 最小权限（scope）+ CLI / MCP 闭环**」：Token 从"一根万能钥匙"变成带 scope 的凭据，
> admin 侧新增 Token 鉴权通道（不再只能走 openapi 读），并随之交付 `pkg/api` 客户端、`contful` CLI 与
> `contful mcp serve`（MCP Server，15 个工具）。**只有一次 DDL**（`contful_tokens.scopes` +
> `contful_audit_logs.actor_type/actor_id`，幂等脚本，**无 UPDATE**）。
>
> ⚠️ **升级顺序（必须照做）**：① 先执行 `db/upgrade_v1.9.0_token_scopes.sql`；② 再部署新的 admin / openapi 二进制。
> 顺序反了会因列不存在而 500。

### ⚠️ 行为变化（升级前必读）

1. **`POST /api/v1/content/:slug` 对 `["read"]` Token 从 200（stub 占位响应）变为 403**
   —— v1.8.0 该接口挂在 `RequireWrite`（只要 Token 有效就放行，返回 `"write API coming in M2"` 的 stub）；
   v1.9 起按 scope 判定，缺 `write_draft` → `403 {"code":40301,"msg":"token lacks required scope: write_draft"}`。
   **方向更严**：任何依赖「拿到 200」的健康检查都应改判 403。
2. **`/configs`、`/configs/:key`、`GET|POST /graphql` 现在需要 `read` scope**（v1.8.0 无任何门禁）。
   Token 只要带上任意写类 scope 就会自动含 `read`，所以存量 Token（默认 `["read"]`）不受影响；
   真正的变化是「无效/已撤销 Token」与「无 scope 的新 Token 形态」不再能白嫖这些端点。
3. openapi 的 403 文案统一为 `token lacks required scope: <scope>`（`code` 仍是 `40301`，未变）。
4. admin 侧新增 Token 通道后，**Token 调 admin 接口需要对应 scope**：读 → `read`；建/改条目、上传/改资源 →
   `write_draft`；发布/取消发布、`PUT` 跨 `published` 边界 → `publish`；删除 → `delete`；改模型 → `schema_write`。
   Token 仍然**无法访问 Token 管理面**（`/tokens*` 在 JWT-only 路由组，物理不可达），唯一例外是新增的 `GET /tokens/self`。

### Added

- **API Token scope（最小权限）**
  - scope 枚举与语义（唯一事实源 `admin/internal/model/scope.go` + openapi 侧副本，有跨 module 奇偶校验测试）：
    `read` / `write_draft` / `publish` / `delete` / `schema_write`。
    **写类 scope 蕴含 `read`**；规范化后顺序固定 `read,write_draft,publish,delete,schema_write`。
  - `contful_tokens.scopes` 列（`DEFAULT '["read"]'`，**靠默认值回填、不写 UPDATE** —— 避免触发器把全表
    `updated_time` 刷成迁移时间）。存量 Token 迁移后**只有 read**：能力集合与迁移前一致（零权限膨胀）。
  - `POST /admin/api/v1/tokens`：不传 `scopes` → `["read"]`；传非法值 → `400 unknown scope: <v>`（不落库）；
    传 `["write_draft"]` → 存 `["read","write_draft"]`。`PUT /tokens/:id` 不传 `scopes` → 保持原值；传 `[]` → `400 scopes must not be empty`。
  - **新增 `GET /admin/api/v1/tokens/self`**：回显调用者自己这张 Token 的 `id/name/site_id/scopes/status/expires_time/created_by/last_used_time`。
    JWT 调用返回 `400 this endpoint only applies to API token requests`。消费方：`pkg/api.Tokens.Self`、MCP 启动自检、`contful status`。
- **admin Token 鉴权通道（双通道）**
  - 路由组拆分：JWT-only 组（系统/用户/角色/站点/Token/审计/完整性）与 **dualAuth 组**（内容域 41 条 + `/tokens/self`），
    由 `middleware.TokenOrJWT` 按 `Authorization` 是否 `ctf_` 前缀分派 —— 非 `ctf_` 的请求走原 `JWTAuth` 闭包（**JWT 路径 bit-for-bit 不变**）。
  - `RequirePermission` 前置 Token 分支：`token lacks required scope: <scope> (required by <perm>)`（403）。
  - **站点绑定**：`X-Site-ID` 缺省 → 回填 Token 绑定站点；不一致 → `403 site mismatch: this token is bound to site <uuid>`。
  - handler 级 `canPublish` 的 Token 分支（`PUT` 跨 `published` 边界需 `publish` scope），Token 场景**不查询 RBAC**。
  - `TouchLastUsed`（节流 1 分钟、异步写 `last_used_time/last_used_ip`）。
- **审计 actor（Token 写操作可追溯）**
  - `contful_audit_logs` 新增 `actor_type`（`user` / `token`，默认 `user`）与 `actor_id`（新行才写）+ `idx_audit_actor`。
    **无 UPDATE 回填**（表上有防篡改触发器，任何 UPDATE 都会 `RAISE EXCEPTION`）：历史行 `actor_id IS NULL` 语义 = 「历史行，见 `user_id`」，
    读取侧 `EffectiveActorID()` 回落 `user_id`。
  - Token 的写操作**必写审计**（`created_by` 为 NULL 的 Token 也写；`user_id` 保留为责任人），`details` 追加 `;actor=token:<name>`。
- **`pkg/api`** —— 独立 Go module 的共享 HTTP 客户端（零第三方依赖）：`New(Options)`、`TokenInfo`、`Schemas/Entries/Assets/Tokens` 四组资源方法、
  `ApiError{Status,Code,Msg}`（`IsAuth/IsScopeDenied/IsConflict/IsNotFound/RequiredScope/Blocked`）、base URL 推导（四种写法）、并发安全。
- **`contful` CLI**（独立 Go module，`cli/`）
  - `init` / `config get|set|list` / `status` / `login`（RSA 加密密码 + MFA；`crypto_mode=sm` 时显式提示改用 API Token）/ `logout`
  - `schema list|get|export|import`、`entry list|get|create|update|publish|unpublish|versions`、`asset list|get|upload`
  - `pull` / `push`（Markdown+frontmatter ↔ `values`，media/relation 形态互转、`password` 占位不覆盖、
    `version` + `updated_time` 双向并发编辑检测、`--force` 覆盖）
  - `entry update` 默认 `--merge`（read-modify-write，避免 admin 的 `PUT` 全量替换清掉未提及字段）
  - 输出模式 `table` / `json`（`json` **只输出 `data`**，不带信封）；退出码 `0/1/2/3`；错误文案 `HTTP <status> <msg>` 原样透出
- **`contful mcp serve`（MCP Server，stdio）**
  - 传输：`github.com/mark3labs/mcp-go v1.10.0`（新增依赖，见 `cli/go.mod`）；仅 stdio（本地进程）。
  - **启动自检**：`GET /tokens/self` → 401/403/400 直接退出并在 stderr 给出可操作提示；200 则按
    **静态注册表 ∩ 服务端 scopes ∩ `CONTFUL_MCP_ENABLE_PUBLISH`** 求交裁剪 `tools/list`。
  - **15 个工具**（必做 9 + P1 6）：读 `list_schemas` `get_schema` `list_entries` `get_entry` `list_assets`
    `get_entry_versions`\* `get_asset`\*；写 `create_entry` `update_entry` `upload_asset` `update_asset`\* `list_asset_folders`\*；
    发布 `publish_entry` `unpublish_entry`\* `batch_publish`\*（\* = P1）。
    默认启动（无 publish 开关、token=`read`+`write_draft`）可见 12 个（必做 8 + P1 4）。
  - **publish 双闸，仅两闸**：Token 的 `publish` scope + `CONTFUL_MCP_ENABLE_PUBLISH=1`（默认 0，只认 `"1"`）。
    开关关闭时被裁剪的工具**仍可调用**，返回说明性错误（`publish tools are not enabled in this MCP server (set CONTFUL_MCP_ENABLE_PUBLISH=1)`），
    不是 `tool not found` 式的哑失败。
  - `update_entry` = **read-modify-write**（先 GET 取 values、按字段合并、`null` = 从合并结果删键、再 PUT）；
    **没有 `status` 入参**（传了就报错），发布只走 `publish_entry`。
  - 写操作的返回**再 GET 一次**（admin 的 POST/PUT 响应 `values` 恒为空，直接返回会让 LLM 以为没写进去）。
  - `populate` 客户端先校验（≤5 个字段名、1 跳）；`schema` 参数接受 UUID 或 slug（slug→id 缓存 TTL 60s，未命中报 `unknown schema: <v>`）；
    列表不自动翻页；`_resolved` 的键可能根本不出现（资源已删/跨站）。
  - 错误语义按 §6.6 翻译：缺 scope → `Permission denied: this token lacks the '<scope>' scope. Ask the user to re-issue the token with <scope> scope, or draft-only.`；
    400/409/429 原样透出服务端 `msg`；不把 4xx 包装成成功。
  - `X-Site-ID` 由服务端固定为 Token 绑定站点（不是工具参数）；`CONTFUL_SITE_ID` 与之冲突时启动失败。
- **Console**：Token 创建/编辑弹窗新增 scope 区块（5 个 checkbox + 三枚预设「只读 / 自动化 / 内容编辑」+
  「写类权限已含读取」置灰联动 + `schema_write` 二次确认），列表新增 `scopes` 列（Tag），9 个 locale 补键；
  审计页展示 `actor_type` / `Token: <name>`。
- **集成验收套件** `shell/itest_v1.9.sh`：覆盖 AC1–AC8、AC9–AC18、AC20–AC24、AC25–AC26 与 R1/R2/R4/R5/R6 可脚本化部分；
  支持 `--phase`，不内嵌凭据（全从环境变量读），自建数据用 `itest-v190-` 前缀并在退出时通过 admin API 清理（不写 SQL）。
- **文档**：`doc/cli-mcp.zh-CN.md` / `doc/cli-mcp.en.md`（CLI + MCP 快速开始、`.mcp.json` 示例、15 工具与 scope 速查、已知限制），
  根 `README.md` 增加「CLI 与 MCP」一节。

### Changed

- `openapi`：`RequireRead` / `RequireWrite` 保留签名不变，但语义改为按 scope 判定（`RequireScope("read" | "write_draft")` 的别名）；
  新增 `RequireScope(scope)` / `HasScope(tc, scope)`；`/configs`、`/graphql` 补 `read` 门禁。
- `admin`：`GET /tokens` 等管理面接口对 Token 一律不可达（JWT-only 组），Token 只能通过 `/tokens/self` 看自己的元数据。
- `AssetService.Upload` / `CreateFolder` 的 `userID` 参数改为 `*uuid.UUID`（Token 通道没有"责任人"时可为 NULL）。
- 审计写入不再「取不到用户就跳过」：Token 上下文存在时必写行。

### Fixed

- Token 通道的写操作原本**无审计留痕**（旧逻辑取不到 `"user"` 就静默 return）——v1.9 起 Token 的每条写操作都有
  `actor_type='token'` 的审计行（含 `created_by` 为 NULL 的 Token）。
- `delete` 类权限缺口：`DELETE /content/entries/:id` 等接口挂的是权限串，本轮起同步受 `delete` scope 约束。
- 修掉一处**审计 details 覆盖顺序**隐患：`;actor=token:<name>` 必须在默认 details 之后追加（`LogOption` 后者覆盖前者）。

### Known Issues

- **`expires_in_days` 是空操作**（既有）：Console 的 Token 表单提交 `expires_in_days`，而 admin 的
  `APITokenCreate` 只认 `expires_time`，因此"有效期 365 天"这类设置不生效（需显式传 `expires_time`）。
- **admin 的 Token 通道无限流**（既有架构缺口，F38）：本轮只靠 Token 可撤销 + 审计兜底，限流器排后续版本。
- **`contful_audit_logs.data_signature` 恒为空**（既有）：`/integrity/verify?entity=audit_log` 的结论目前不可信。
- **`version` 不因内容更新递增**（既有）：只有发布/取消发布才 `version++`，纯内容编辑只推进 `updated_time`；
  任何用 `version` 做乐观锁的方案在内容编辑场景会失效（CLI 的 `push` 已改为 `version` + `updated_time` 双向比对）。
- **清空「最后一个字段」不可表达**（既有）：admin 的 `PUT` 在 `values` 为空时跳过写值，故把条目最后一个字段
  清空这一操作在 API 语义上无解（MCP 的 `update_entry` 会返回 `_notes` 说明）。
- **MCP 的 `password` 字段不脱敏**：`get_entry` / `list_entries` 原样返回 `values` 里的密码字段（admin 的 GET 也不脱敏），
  这些明文会进入 LLM 上下文。建议敏感字段不要放进 MCP 会话要读的模型，或用 `include_fields` / 独立模型隔离。
- **MCP 工具集是启动期快照**：运行中在 Console 改动 Token 的 scope，MCP 不会重算 `tools/list`（重启生效）。
- **站点冲突本地拦截的覆盖范围**：`pkg/api` 只在「Token 通道 + 已通过 `/tokens/self` 学到 Token 站点 + 显式给了 `site_id`」时本地拦截；
  CLI 走 `rawapi`（schema 写侧）的路径由 `appCtx.checkSiteConflict` 复算一次；最终仍以服务端 403 兜底。
  另外 MCP **不接受** `CONTFUL_SITE_ID` 覆盖 Token 绑定站点（冲突即启动失败），这是刻意的。
- **MCP 的 `upload_asset` 只支持本地绝对路径**（stdio 本地场景）；远程 SSE/HTTP 与 Resources/Prompts 排后续版本。
- **MCP 无删除能力**：`delete_entry` / `delete_asset` 本轮不暴露，误传的资源只能从 Console 删。
- **Console 的 scope 门禁是快照**：Token 在 UI 上只影响后续请求；Token 的 scope 属于「服务端权威」，前端仅做展示与提交。
- **`draft_autosave_interval` 清空不可表达**（既有）：schema 的该字段只能写入正整数，无法通过 API 清回 NULL。

### Migration

1. **先跑 SQL**：`psql -f db/upgrade_v1.9.0_token_scopes.sql`
   - 幂等（`ADD COLUMN IF NOT EXISTS` / `CREATE INDEX IF NOT EXISTS`），**不含任何 UPDATE**；
   - 存量 Token 的 `scopes` 由列默认值 `'["read"]'` 得到 —— 能力集合与 v1.8.0 一致（零权限膨胀）；
   - 存量审计行 `actor_type='user'`、`actor_id IS NULL`（语义 = 见 `user_id`），无需回填。
2. **再上新二进制**（admin / openapi / console）。
3. **需要写能力的 Token**：到 Console → API Token 编辑，勾上 `write_draft` / `publish` / `delete` / `schema_write`
   （写类会自动补 `read`；已撤销/已过期的 Token 需先 regenerate 再重签）。
4. **CLI / MCP 使用方**：
   - 设置 `CONTFUL_BASE_URL` + `CONTFUL_TOKEN`（`ctf_` 前缀，**JWT 会话不能用于 MCP**）；
   - 需要发布能力时 **同时**满足：Token 带 `publish` scope **且** `CONTFUL_MCP_ENABLE_PUBLISH=1`（默认 0）；
   - 建议先跑 `./shell/itest_v1.9.sh` 验一遍（见脚本头部说明）。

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
