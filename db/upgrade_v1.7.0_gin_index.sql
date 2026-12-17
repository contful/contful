-- =============================================================================
-- Contful 升级脚本 v1.7.0 — contful_entry_values.value 的 GIN 索引（N6）
-- =============================================================================
-- 用法: psql -d <database> -f db/upgrade_v1.7.0_gin_index.sql
--
-- 背景：
--   relation 的反向引用查询用 JSONB 包含操作符：
--       SELECT … FROM contful_entry_values ev WHERE ev.value @> '{"refs":[{"id":"…"}]}'::jsonb
--   在 v1.6.11 里它只能顺序扫描 contful_entry_values，条目量上来后删除保护
--   （409 引用检查）与反向引用列表会明显变慢。
--
-- 为什么单独一个文件而不是写进 init_pg.sql：
--   init_pg.sql 只用于全新安装；存量库需要一个可单独执行的幂等脚本。
--
-- 为什么用 CONCURRENTLY：
--   CREATE INDEX 默认会加 ACCESS EXCLUSIVE 级别的阻塞（写锁），在存量库上会卡住
--   正在写入的 admin/openapi 服务。CONCURRENTLY 不阻塞读写，代价是耗时更长。
--
-- ⚠️ CONCURRENTLY **不能在事务块内执行**：请勿用 `psql -1` 或把它包进 BEGIN/COMMIT，
--    也不要放进会开事务的迁移框架；失败会留下 INVALID 索引，见文末清理步骤。
--
-- ⚠️ 幂等：CREATE INDEX CONCURRENTLY **不支持** IF NOT EXISTS（PG < 9.5 之后仍不支持
--    带 CONCURRENTLY 的 IF NOT EXISTS 组合在所有版本上的并发场景），因此用
--    pg_indexes 存在性检查 + \gexec 风格的条件执行。
-- =============================================================================

-- 索引已存在则整个脚本是 no-op
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM pg_indexes
        WHERE schemaname = current_schema()
          AND tablename = 'contful_entry_values'
          AND indexname = 'idx_entry_values_value_gin'
    ) THEN
        RAISE NOTICE '索引 idx_entry_values_value_gin 已存在，跳过';
    END IF;
END $$;

-- 条件 DDL：借助 psql 的 \gexec，只在不存在时执行 CONCURRENTLY 建索引
SELECT format(
    'CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_entry_values_value_gin
     ON contful_entry_values USING gin(value jsonb_path_ops)'
)
WHERE NOT EXISTS (
    SELECT 1 FROM pg_indexes
    WHERE schemaname = current_schema()
      AND tablename = 'contful_entry_values'
      AND indexname = 'idx_entry_values_value_gin'
)\gexec

-- =============================================================================
-- 验证
-- =============================================================================
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM pg_indexes
        WHERE schemaname = current_schema()
          AND tablename = 'contful_entry_values'
          AND indexname = 'idx_entry_values_value_gin'
    ) THEN
        RAISE NOTICE '✅ GIN 索引升级 v1.7.0 完成: idx_entry_values_value_gin';
    ELSE
        RAISE NOTICE '⚠️ 索引未创建，请检查是否在事务块内执行了 CONCURRENTLY';
    END IF;
END $$;

-- =============================================================================
-- 失败恢复（CONCURRENTLY 中途失败会留下 INVALID 索引，需手工清理后重跑）
-- =============================================================================
--   SELECT indisvalid FROM pg_index WHERE indexrelid = 'idx_entry_values_value_gin'::regclass;
--   -- 若 indisvalid = false:
--   DROP INDEX CONCURRENTLY IF EXISTS idx_entry_values_value_gin;
--   -- 然后重新执行本脚本
