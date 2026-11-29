-- 模型广场的 kind：模型 / 工具 API / 文件上传
--
-- 为什么需要它：搜索（deepseek-search / deepseek-fetch）和图像处理（textin-*）是
-- 固定 API，有独立路由名和按次价格，但没有上下文、也不走 /v1/chat/completions。
-- 它们靠 abilities 出现在目录里，之前只能按「上下文 0 的文本模型」呈现。
--
-- 幂等：只改仍然是默认值（空或 model）的行；运营手动改成别的值不会被覆盖。
-- 先决条件：版本已 AutoMigrate 出 models.kind 列（0.0.226 及更早没有）。
--
--   mysql --default-character-set=utf8mb4 -h <host> -u <user> -p <db> \
--     < model-kind-2026-11-25.sql

UPDATE models
SET kind = 'tool',
    updated_time = UNIX_TIMESTAMP()
WHERE deleted_at IS NULL
  AND (kind IS NULL OR kind = '' OR kind = 'model')
  AND model_name IN (
    'deepseek-search',
    'deepseek-fetch',
    'textin-watermark',
    'textin-watermark-doc',
    'textin-demoire',
    'textin-crop-enhance'
  );

-- 核对：model 是默认，tool 应等于上面 IN 里存在的行数
SELECT kind, COUNT(*) AS rows_count
FROM models WHERE deleted_at IS NULL
GROUP BY kind ORDER BY kind;
