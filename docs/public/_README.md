# 对外文档（PandaWiki 知识库源）

这里只放**可以公开**的内容。`deploy/pandawiki/build-kb.sh` 会把这个目录打成 ZIP，导入 PandaWiki。

- 文件名用 ASCII，例如 `01-access.md`；标题写在文档 H1。
- 以 `_` 开头的文件（比如本文件）不会被打包。
- 内容边界、脱敏清单、五篇文档的结构见 `deploy/pandawiki/kb-checklist.md`。
- 价格、可用模型、余额、渠道状态不要写死，统一写「以控制台/模型广场为准」。
- 任何 `ops-*`、`*upgrade*`、`*e2e*`、`error-analysis*` 都会被脚本拦截。

目前已有五篇初稿：

- `01-access.md`（接入与鉴权）
- `02-billing.md`（计费与额度）
- `03-image-video.md`（图片与视频）
- `04-errors.md`（常见报错）
- `05-models.md`（模型与能力）

上线前重点复核三处：`https://jieapi.com/v1` 是否为当前控制台地址、`support@jieapi.com` 是否为真实邮箱、示例模型名是否仍在架。确认后跑 `build-kb.sh`。
