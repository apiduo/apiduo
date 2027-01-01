VERDICT: FIX_REQUIRED

- **中危** [server/studioServer.mjs](/tmp/apiduo-studio-manifest/server/studioServer.mjs:150) 当 Manifest 配置 `fallbackPlansKey: "site_image"`，且实例插件的 `getPlans()` 返回非空套餐表但未包含 `img_p29` 时，当前实现仍合并内置套餐，导致 `img_p29` 出现在 `/api/plans` 并进入收银下单校验。应在 `getPlans()` 未提供有效套餐时才读取内置表。