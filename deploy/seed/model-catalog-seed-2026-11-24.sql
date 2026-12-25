-- 模型广场元数据种子
-- 64 个可售模型；数据源：生产 /api/pricing 的可售集合 + 人工撰写的描述。
--
-- 幂等：重复执行安全。只填空字段，不覆盖运营已改过的描述/模态/能力。
--
-- 何时跑：**必须在带 catalog 字段的版本上线之后**（models 表已有
-- release_date / capabilities / context_length / alias_of 等列）。
-- 0.0.226 及更早的表只有 id/model_name/description/icon/tags/vendor_id/
-- endpoints/status/... 直接跑会报 1054 Unknown column。
-- 2026-11-24 核对生产：models 0 行、无 catalog 列 ⇒ 广场的「上新」条会空，
-- 不是数据缺失，是种子还没灌。灌完下面最后一条 SELECT 的
-- with_release_date 应等于 models。
--
-- 导入（必须带字符集，否则中文变乱码）：
--   mysql --default-character-set=utf8mb4 -h <host> -u <user> -p <db> \
--     < model-catalog-seed-2026-11-24.sql
--
-- 为什么分两步而不是一条 INSERT：
--   1) models 的唯一索引是 (model_name, deleted_at)，未删除行的 deleted_at
--      是 NULL，MySQL 里 NULL 互不相等 → ON DUPLICATE KEY 不生效，重复执行
--      会插入重复行（实测 50 条变 150 条）。
--   2) 厂商不能写内置负 ID。负 ID 只用于展示映射，库里没有对应行；写进
--      models.vendor_id 会让厂商名解析不到，控制台保存还会报
--      "select a saved vendor"。这里先按名字建真实厂商行，再用名字关联。

CREATE TEMPORARY TABLE seed_model_meta (
  model_name VARCHAR(128) PRIMARY KEY,
  description TEXT,
  tags VARCHAR(255),
  input_modalities VARCHAR(64),
  output_modalities VARCHAR(64),
  capabilities VARCHAR(255),
  context_length INT,
  max_output_tokens INT,
  release_date VARCHAR(10),
  vendor_name VARCHAR(128),
  alias_of VARCHAR(128)
) DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

INSERT INTO seed_model_meta VALUES
('HappyHorse', '可灵级视频模型（HappyHorse），运动幅度大、画面稳定。', '视频,运动', 'text,image', 'video', NULL, 0, 0, '2026-06-25', '快手', NULL),
('claude-haiku-5-5', 'Anthropic 快速档，指令遵循与长文档处理稳定，适合实时客服与文档问答。', '快速,长文', 'text,image,file', 'text', 'streaming,function_calling,system_prompt,json_mode,reasoning,vision,caching', 200000, 64000, '2026-09-02', 'Anthropic', NULL),
('deepseek-fetch', '网页抓取工具，给定 URL 返回正文与元数据，常用在检索后取详情。', '网页抓取', 'text,file', 'text', 'web_search', 0, 0, '2026-06-01', 'DeepSeek', NULL),
('deepseek-search', '联网搜索工具，输入查询返回带来源的实时结果，按调用次数计费。', '联网搜索', 'text', 'text', 'web_search', 0, 0, '2026-06-01', 'DeepSeek', NULL),
('deepseek-v4-1-flash-261017', 'DeepSeek 主力对话模型，中文理解与代码能力突出，性价比高。', '中文,代码', 'text', 'text', 'streaming,function_calling,system_prompt,json_mode,reasoning', 256000, 65536, '2026-10-17', 'DeepSeek', NULL),
('deepseek-v4-1-flash-economy-261017', 'DeepSeek 经济档，价格更低、吞吐更高，适合大批量离线处理。', '经济,批处理', 'text', 'text', 'streaming,function_calling,system_prompt,json_mode', 128000, 32768, '2026-10-17', 'DeepSeek', NULL),
('doubao-seedream-5-0-flash-260915', '豆包极速出图，秒级返回，适合营销图与缩略图批量生产。', '极速,文生图', 'text', 'image', NULL, 0, 0, '2026-09-15', '字节跳动', NULL),
('flux-3-image', 'FLUX 3，写实风格与光影表现突出，适合产品图与人像。', '写实,文生图', 'text,image', 'image', NULL, 0, 0, '2026-08-01', 'Black Forest Labs', NULL),
('gpt-4o-mini', '经典小模型，能力与价格平衡，适合作为兜底与批处理模型。', '经济', 'text,image', 'text', 'streaming,function_calling,system_prompt,json_mode,vision', 128000, 16384, '2024-07-18', 'OpenAI', NULL),
('gpt-5.4', 'OpenAI 旗舰通用模型，长上下文推理与工具调用稳定，适合作为复杂业务的主力模型。', '旗舰,推理', 'text,image', 'text', 'streaming,function_calling,system_prompt,json_mode,reasoning,vision,structured_output', 400000, 128000, '2026-08-14', 'OpenAI', NULL),
('gpt-5.4-mini', 'gpt-5.4 的轻量版本，延迟与价格更低，适合高并发的分类、抽取与摘要。', '轻量,高并发', 'text,image', 'text', 'streaming,function_calling,system_prompt,json_mode,reasoning,vision', 400000, 64000, '2026-08-14', 'OpenAI', NULL),
('gpt-6-astra', 'OpenAI 新一代推理模型，长链路任务与代码生成表现最强，适合 Agent 主控。', '旗舰,Agent', 'text,image', 'text', 'streaming,function_calling,system_prompt,json_mode,reasoning,vision,structured_output,caching', 1000000, 200000, '2026-11-05', 'OpenAI', NULL),
('gpt-6-luna', '兼顾推理深度与吞吐的均衡档，适合大多数生产对话场景。', '均衡', 'text,image', 'text', 'streaming,function_calling,system_prompt,json_mode,reasoning,vision,structured_output', 600000, 128000, '2026-11-05', 'OpenAI', NULL),
('gpt-image-2', 'OpenAI 图像模型，擅长指令精确跟随与图中文字渲染。', '文字渲染,图生图', 'text,image', 'image', NULL, 0, 0, '2026-04-02', 'OpenAI', NULL),
('gpt-image-2.6-flare', 'gpt-image 2.6 版本，画质与一致性提升，支持参考图风格迁移。', '图生图,风格迁移', 'text,image', 'image', NULL, 0, 0, '2026-09-27', 'OpenAI', NULL),
('hailuo-3.0', '海螺 3.0，人物动作与口型同步质量提升。', '视频,口型', 'text,image', 'video', NULL, 0, 0, '2026-09-08', 'MiniMax', NULL),
('hailuo-3.0-max', '海螺 3.0 旗舰，最高画质与最长时长档。', '视频,高清', 'text,image', 'video', NULL, 0, 0, '2026-09-08', 'MiniMax', NULL),
('hailuo-i2i', '海螺图生图端点，支持参考图与局部重绘。', '图生图', 'text,image', 'image', NULL, 0, 0, '2026-01-20', 'MiniMax', NULL),
('hailuo-image', '海螺图像模型，构图稳定，适合通用商业出图。', '文生图', 'text', 'image', NULL, 0, 0, '2026-02-11', 'MiniMax', NULL),
('hailuo-image-01', '海螺图像 01 版本，风格偏插画与设计稿。', '插画', 'text', 'image', NULL, 0, 0, '2026-02-11', 'MiniMax', NULL),
('hailuo-t2i', '海螺文生图端点，按张计费。', '文生图', 'text', 'image', NULL, 0, 0, '2026-01-20', 'MiniMax', NULL),
('hailuo-video', '海螺视频，按次计费，适合短片段生成。', '视频,按次', 'text,image', 'video', NULL, 0, 0, '2026-03-22', 'MiniMax', NULL),
('hailuo-video-sec', '海螺视频按秒计费端点，可按实际时长结算并叠加分辨率倍率。', '视频,按秒', 'text,image', 'video', NULL, 0, 0, '2026-03-22', 'MiniMax', NULL),
('happyhorse1.1', 'HappyHorse 1.1，细节与稳定性小幅升级。', '视频', 'text,image', 'video', NULL, 0, 0, '2026-09-30', '快手', NULL),
('happyhorse11', 'HappyHorse 1.1 别名通道。', '视频,别名', 'text,image', 'video', NULL, 0, 0, '2026-09-30', '快手', 'happyhorse1.1'),
('i2v', '图生视频通用端点，首帧驱动，按秒计费。', '图生视频,按秒', 'text,image', 'video', NULL, 0, 0, '2026-02-02', '字节跳动', NULL),
('i2v_v3', '图生视频 v3，支持更长时长与镜头延展。', '图生视频', 'text,image', 'video', NULL, 0, 0, '2026-08-20', '字节跳动', NULL),
('image-1.0', '通用图像生成 1.0，接口简洁，适合快速接入。', '通用', 'text', 'image', NULL, 0, 0, '2026-01-08', '字节跳动', NULL),
('ltx23', 'LTX 2.3，生成速度快，适合社媒短视频批量产出。', '视频,快速', 'text,image', 'video', NULL, 0, 0, '2026-04-28', 'Lightricks', NULL),
('midjourney-niji7', 'Niji 7 动漫风格模型，二次元与插画场景专用。', '二次元,插画', 'text,image', 'image', NULL, 0, 0, '2025-06-10', 'Midjourney', NULL),
('midjourney-v7', 'Midjourney V7，艺术风格与氛围感强，适合概念与视觉稿。', '艺术,概念', 'text,image', 'image', NULL, 0, 0, '2025-04-04', 'Midjourney', NULL),
('minimax-h3', 'MiniMax H3 视频模型（按用量结算）。', '视频', 'text,image', 'video', NULL, 0, 0, '2026-05-06', 'MiniMax', NULL),
('minimaxH3', 'MiniMax H3 别名通道，与 minimax-h3 同源。', '视频,别名', 'text,image', 'video', NULL, 0, 0, '2026-05-06', 'MiniMax', 'minimax-h3'),
('mj-niji7', 'Niji 7 通道（短别名）。', '二次元,别名', 'text,image', 'image', NULL, 0, 0, '2025-06-10', 'Midjourney', 'midjourney-niji7'),
('mj-v7', 'Midjourney V7 通道（短别名），与 midjourney-v7 同源同价。', '艺术,别名', 'text,image', 'image', NULL, 0, 0, '2025-04-04', 'Midjourney', 'midjourney-v7'),
('mj_niji7', 'Niji 7 通道（下划线别名）。', '二次元,别名', 'text,image', 'image', NULL, 0, 0, '2025-06-10', 'Midjourney', 'midjourney-niji7'),
('mj_v7', 'Midjourney V7 通道（下划线别名）。', '艺术,别名', 'text,image', 'image', NULL, 0, 0, '2025-04-04', 'Midjourney', 'midjourney-v7'),
('nano-banana', '轻量出图模型，速度快，适合草图与灵感探索。', '快速,文生图', 'text,image', 'image', NULL, 0, 0, '2026-03-05', 'Google', NULL),
('nano-banana-2', '第二代 nano banana，人物一致性与细节明显提升。', '人物一致性', 'text,image', 'image', NULL, 0, 0, '2026-07-19', 'Google', NULL),
('nano-banana-pro', '专业版，支持高分辨率输出与精细局部编辑。', '高清,局部编辑', 'text,image', 'image', NULL, 0, 0, '2026-07-19', 'Google', NULL),
('nano_banana21_flash', '极速档，单位成本最低，适合大批量预览图。', '极速,经济', 'text,image', 'image', NULL, 0, 0, '2026-10-30', 'Google', NULL),
('qwen-image-3.0', '通义万相 3.0，中文海报与国风题材表现优秀。', '中文,海报', 'text', 'image', NULL, 0, 0, '2026-10-22', '阿里巴巴', NULL),
('qwen3.5-omni-plus', '全模态增强版，支持语音与视频的实时理解与转写。', '全模态', 'text,image,audio,video', 'text,audio', 'streaming,function_calling,system_prompt,json_mode,vision', 262144, 32768, '2026-05-20', '阿里巴巴', NULL),
('qwen3.5-plus', '通义千问 3.5 增强版，中文写作与长文本摘要表现均衡。', '中文,通用', 'text', 'text', 'streaming,function_calling,system_prompt,json_mode', 131072, 16384, '2026-05-20', '阿里巴巴', NULL),
('qwen3.6-plus', '通义千问 3.6 增强版，在 3.5 基础上升级推理与多轮稳定性。', '中文,通用', 'text', 'text', 'streaming,function_calling,system_prompt,json_mode,reasoning', 262144, 32768, '2026-07-08', '阿里巴巴', NULL),
('qwen3.7-max', '通义千问 3.7 旗舰，复杂推理与专业领域问答的首选。', '旗舰,推理', 'text,image', 'text', 'streaming,function_calling,system_prompt,json_mode,reasoning,vision,structured_output', 524288, 65536, '2026-09-16', '阿里巴巴', NULL),
('qwen3.7-plus', '通义千问 3.7 增强版，长上下文与工具编排能力增强。', '中文,长上下文', 'text,image', 'text', 'streaming,function_calling,system_prompt,json_mode,reasoning,vision', 524288, 65536, '2026-09-16', '阿里巴巴', NULL),
('qwen3.8-flash-agent', '3.8 轻量 Agent 档，低延迟、低成本，适合高频工具调用循环。', 'Agent,轻量', 'text', 'text', 'streaming,function_calling,system_prompt,json_mode,reasoning', 262144, 32768, '2026-11-12', '阿里巴巴', NULL),
('qwen3.8-max', '通义千问 3.8 旗舰，当前最强的中文综合能力档。', '旗舰,中文', 'text,image', 'text', 'streaming,function_calling,system_prompt,json_mode,reasoning,vision,structured_output,caching', 1000000, 131072, '2026-11-12', '阿里巴巴', NULL),
('qwen3.8-max-agent', '针对 Agent 场景优化的 3.8 旗舰，强化工具调用与多步规划。', 'Agent,工具', 'text,image', 'text', 'streaming,function_calling,system_prompt,json_mode,reasoning,vision,structured_output,caching', 1000000, 131072, '2026-11-12', '阿里巴巴', NULL),
('qwen3.8-omni-flash', '全模态轻量模型，音视频输入直接理解，适合质检与内容审核。', '全模态,轻量', 'text,image,audio,video', 'text,audio', 'streaming,function_calling,system_prompt,json_mode,vision', 131072, 16384, '2026-11-12', '阿里巴巴', NULL),
('qwen4.0-max-preview', '通义千问 4.0 旗舰预览版，能力前沿，适合灰度验证新场景。', '预览,前沿', 'text,image', 'text', 'streaming,function_calling,system_prompt,json_mode,reasoning,vision,structured_output', 1000000, 131072, '2026-11-20', '阿里巴巴', NULL),
('seedance20', 'Seedance 2.0 视频生成，运动自然、镜头语言稳定，支持首尾帧控制。', '视频,首尾帧', 'text,image', 'video', NULL, 0, 0, '2026-06-12', '字节跳动', NULL),
('seedance25', 'Seedance 2.5，时长与分辨率上限提升，适合成片级生成。', '视频,成片', 'text,image', 'video', NULL, 0, 0, '2026-10-15', '字节跳动', NULL),
('seedream-4.5', 'Seedream 4.5，稳定的上一代主力出图模型，风格覆盖面广。', '文生图', 'text', 'image', NULL, 0, 0, '2026-03-18', '字节跳动', NULL),
('seedream-5.0', 'Seedream 5.0 文生图，中文语义理解与画面细节表现优秀，支持多比例输出。', '文生图,中文', 'text', 'image', NULL, 0, 0, '2026-10-09', '字节跳动', NULL),
('seedream-5.0-lite', 'Seedream 5.0 轻量版，出图更快、单价更低，适合批量素材生成。', '文生图,经济', 'text', 'image', NULL, 0, 0, '2026-10-09', '字节跳动', NULL),
('t2v', '文生视频通用端点，按秒计费。', '文生视频,按秒', 'text', 'video', NULL, 0, 0, '2026-02-02', '字节跳动', NULL),
('t2v_v3', '文生视频 v3，画面一致性与运镜控制改进。', '文生视频', 'text', 'video', NULL, 0, 0, '2026-08-20', '字节跳动', NULL),
('textin-crop-enhance', '智能裁边与清晰度增强，常用于证照与票据预处理。', '裁剪,增强', 'image', 'image', NULL, 0, 0, '2026-04-16', 'TextIn', NULL),
('textin-demoire', '去摩尔纹，消除屏幕翻拍产生的条纹干扰。', '去摩尔纹', 'image', 'image', NULL, 0, 0, '2026-04-16', 'TextIn', NULL),
('textin-watermark', '图片去水印，保留原图纹理，适合素材清洗。', '去水印,图像处理', 'image', 'image', NULL, 0, 0, '2026-04-16', 'TextIn', NULL),
('textin-watermark-doc', '文档去水印，针对扫描件与截图优化。', '去水印,文档', 'image', 'image', NULL, 0, 0, '2026-04-16', 'TextIn', NULL),
('wan30', '通义万相 3.0 视频，中文场景与国风题材表现好。', '视频,中文', 'text,image', 'video', NULL, 0, 0, '2026-07-30', '阿里巴巴', NULL);

-- 1) 厂商：建真实行（负数 ID 是展示映射，不能落库）
INSERT INTO vendors (name, description, icon, status, created_time, updated_time)
SELECT s.vendor_name,
       CONCAT(s.vendor_name, ' 官方模型'),
       CASE s.vendor_name
         WHEN 'Anthropic' THEN 'Claude.Color'
         WHEN 'Black Forest Labs' THEN NULL
         WHEN 'DeepSeek' THEN 'DeepSeek.Color'
         WHEN 'Google' THEN 'Gemini.Color'
         WHEN 'Lightricks' THEN NULL
         WHEN 'Midjourney' THEN NULL
         WHEN 'MiniMax' THEN 'Minimax.Color'
         WHEN 'OpenAI' THEN 'OpenAI'
         WHEN 'StepFun' THEN 'Stepfun'
         WHEN 'TextIn' THEN NULL
         WHEN '字节跳动' THEN 'Doubao.Color'
         WHEN '快手' THEN 'Kling.Color'
         WHEN '阿里巴巴' THEN 'Qwen.Color'
         ELSE '' END,
       1, UNIX_TIMESTAMP(), UNIX_TIMESTAMP()
FROM (SELECT DISTINCT vendor_name FROM seed_model_meta WHERE vendor_name IS NOT NULL) s
WHERE NOT EXISTS (
  SELECT 1 FROM vendors v
  WHERE v.name = s.vendor_name AND v.deleted_at IS NULL
);

-- 2) 已有模型：只补空字段，厂商只在未设置时补
UPDATE models m
JOIN seed_model_meta s ON m.model_name = s.model_name
LEFT JOIN vendors v ON v.name = s.vendor_name AND v.deleted_at IS NULL
SET m.description = IF(m.description IS NULL OR m.description = '', s.description, m.description),
    m.tags = IF(m.tags IS NULL OR m.tags = '', s.tags, m.tags),
    m.input_modalities = IF(m.input_modalities IS NULL OR m.input_modalities = '', s.input_modalities, m.input_modalities),
    m.output_modalities = IF(m.output_modalities IS NULL OR m.output_modalities = '', s.output_modalities, m.output_modalities),
    m.capabilities = IF(m.capabilities IS NULL OR m.capabilities = '', s.capabilities, m.capabilities),
    m.context_length = IF(m.context_length IS NULL OR m.context_length = 0, s.context_length, m.context_length),
    m.max_output_tokens = IF(m.max_output_tokens IS NULL OR m.max_output_tokens = 0, s.max_output_tokens, m.max_output_tokens),
    m.release_date = IF(m.release_date IS NULL OR m.release_date = '', s.release_date, m.release_date),
    m.alias_of = IF(m.alias_of IS NULL OR m.alias_of = '', s.alias_of, m.alias_of),
    m.vendor_id = IF(m.vendor_id IS NULL OR m.vendor_id = 0, COALESCE(v.id, 0), m.vendor_id),
    m.updated_time = UNIX_TIMESTAMP()
WHERE m.deleted_at IS NULL;

-- 3) 缺失的模型：插入，厂商按名字解析
INSERT INTO models (model_name, description, tags, input_modalities,
  output_modalities, capabilities, context_length, max_output_tokens,
  release_date, alias_of, vendor_id, status, sync_official,
  created_time, updated_time)
SELECT s.model_name, s.description, s.tags, s.input_modalities,
  s.output_modalities, s.capabilities, s.context_length, s.max_output_tokens,
  NULLIF(s.release_date, ''), NULLIF(s.alias_of, ''), COALESCE(v.id, 0),
  1, 1, UNIX_TIMESTAMP(), UNIX_TIMESTAMP()
FROM seed_model_meta s
LEFT JOIN vendors v ON v.name = s.vendor_name AND v.deleted_at IS NULL
WHERE NOT EXISTS (
  SELECT 1 FROM models m
  WHERE m.model_name = s.model_name AND m.deleted_at IS NULL
);

DROP TEMPORARY TABLE seed_model_meta;

-- 核对：总行数、厂商关联率、发布日期覆盖率（with_release_date 应等于 models）
SELECT COUNT(*) AS models,
       SUM(vendor_id > 0) AS with_vendor,
       SUM(alias_of IS NOT NULL AND alias_of <> '') AS aliases,
       SUM(release_date IS NOT NULL AND release_date <> '') AS with_release_date
FROM models WHERE deleted_at IS NULL;
