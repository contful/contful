-- =============================================================================
-- Contful 升级脚本 v1.9.0 — API Token 权限范围（scopes）+ 审计操作主体（actor）
-- =============================================================================
-- 用法: psql -d <database> -f db/upgrade_v1.9.0_token_scopes.sql
--
-- 幂等：可重复执行（全部用 IF NOT EXISTS / 存在性检查）。
-- 全新安装不需要本脚本，init_pg.sql 已包含同样两列与索引。
--
-- ⚠️ 本脚本**刻意不写任何 UPDATE**，两个阻断点：
--
--   1) contful_tokens 上有 update_tokens_updated_time 触发器（BEFORE UPDATE），
--      任何 UPDATE 都会把全表 updated_time 刷成迁移时间。而且 UPDATE 也**不必要** ——
--      PG 11+ 的 ADD COLUMN … DEFAULT '["read"]'::jsonb 是元数据操作（不重写表），
--      既有行立刻可读为 ["read"]，滚动升级窗口内老 admin 建的新 token 也拿到安全默认。
--
--   2) contful_audit_logs 上有防篡改 BEFORE UPDATE 触发器 prevent_audit_log_update()，
--      任何 UPDATE 都会 RAISE EXCEPTION（见 init_pg.sql 的 prevent_audit_logs_update）。
--      actor_type 的 DEFAULT 'user' 已经完成历史行回填：actor_id 保持 NULL，
--      读取侧按 COALESCE(actor_id, user_id) 语义读即可（无需回填）。
--
-- 索引 idx_audit_actor 用普通 CREATE INDEX（不加 CONCURRENTLY）：库还小，
-- CONCURRENTLY 不能进事务块、会把脚本劈成两半。若某生产库 contful_audit_logs
-- 已过千万行，请把下面那条 CREATE INDEX 单独拆出来，按
-- db/upgrade_v1.7.0_gin_index.sql 的 CONCURRENTLY + pg_indexes 存在性检查做法跑。
-- =============================================================================

BEGIN;

-- ---------------------------------------------------------------------------
-- ① contful_tokens.scopes —— 列默认值即回填（不写 UPDATE，见文件头说明）
-- ---------------------------------------------------------------------------
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_schema = current_schema()
          AND table_name = 'contful_tokens'
          AND column_name = 'scopes'
    ) THEN
        RAISE NOTICE 'contful_tokens.scopes 已存在，跳过';
    ELSE
        ALTER TABLE contful_tokens
            ADD COLUMN IF NOT EXISTS scopes JSONB NOT NULL DEFAULT '["read"]'::jsonb;
        RAISE NOTICE 'contful_tokens.scopes 已添加（存量行默认 ["read"]）';
    END IF;
END $$;

COMMENT ON COLUMN contful_tokens.scopes IS
    '权限范围（v1.9）：read|write_draft|publish|delete|schema_write；写类自动含 read';

-- ---------------------------------------------------------------------------
-- ② contful_audit_logs.actor_type / actor_id —— 操作主体（D6）
--    同样不写 UPDATE：actor_type 由 DEFAULT 'user' 回填历史行，actor_id 留 NULL
-- ---------------------------------------------------------------------------
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_schema = current_schema()
          AND table_name = 'contful_audit_logs'
          AND column_name = 'actor_type'
    ) THEN
        RAISE NOTICE 'contful_audit_logs.actor_type 已存在，跳过';
    ELSE
        ALTER TABLE contful_audit_logs
            ADD COLUMN IF NOT EXISTS actor_type VARCHAR(16) NOT NULL DEFAULT 'user';
        RAISE NOTICE 'contful_audit_logs.actor_type 已添加（历史行 = user）';
    END IF;

    IF EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_schema = current_schema()
          AND table_name = 'contful_audit_logs'
          AND column_name = 'actor_id'
    ) THEN
        RAISE NOTICE 'contful_audit_logs.actor_id 已存在，跳过';
    ELSE
        ALTER TABLE contful_audit_logs
            ADD COLUMN IF NOT EXISTS actor_id UUID;
        RAISE NOTICE 'contful_audit_logs.actor_id 已添加（历史行 = NULL）';
    END IF;
END $$;

COMMENT ON COLUMN contful_audit_logs.actor_type IS '操作主体类型（v1.9）：user | token';
COMMENT ON COLUMN contful_audit_logs.actor_id   IS '操作主体 ID：user→contful_system_users.id / token→contful_tokens.id；NULL 见 user_id（历史行）';

-- ---------------------------------------------------------------------------
-- ③ 审计主体查询索引
-- ---------------------------------------------------------------------------
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM pg_indexes
        WHERE schemaname = current_schema()
          AND tablename = 'contful_audit_logs'
          AND indexname = 'idx_audit_actor'
    ) THEN
        RAISE NOTICE '索引 idx_audit_actor 已存在，跳过';
    ELSE
        CREATE INDEX IF NOT EXISTS idx_audit_actor ON contful_audit_logs(actor_type, actor_id);
        RAISE NOTICE '索引 idx_audit_actor 已创建';
    END IF;
END $$;

COMMIT;

-- =============================================================================
-- 校验（人工执行）
-- =============================================================================
-- SELECT scopes, count(*) FROM contful_tokens GROUP BY 1;         -- 期望：存量行全部 ["read"]
-- SELECT actor_type, count(*) FROM contful_audit_logs GROUP BY 1; -- 期望：存量行全部 user
-- SELECT count(*) FROM contful_audit_logs WHERE actor_id IS NOT NULL; -- 期望：0（历史行）
-- SELECT column_name, data_type, is_nullable, column_default
--   FROM information_schema.columns
--  WHERE table_name IN ('contful_tokens','contful_audit_logs')
--    AND column_name IN ('scopes','actor_type','actor_id');
