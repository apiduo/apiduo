VERDICT: SHIP

上一轮问题已修复。插件返回非空套餐时跳过内置表，同名 SKU 由插件覆盖静态配置。插件缺失或返回空表时才启用内置表，同名 SKU 由静态配置覆盖内置表。 [studioServer.mjs](/tmp/apiduo-studio-manifest/server/studioServer.mjs:144)

只读审查未发现新增高危或中危资金风险。目录和在线下单共用站点基础套餐，下单时将服务端选定的价格和权益固化到订单。 [目录](/tmp/apiduo-studio-manifest/server/studioServer.mjs:1164) · [下单](/tmp/apiduo-studio-manifest/server/studioServer.mjs:1267)

MF-R5-1 断言插件 SKU `only_plug` 存在且内置 SKU `img_p29` 缺席。测试仅覆盖目录接口，本次未运行。 [site-manifest.test.mjs](/tmp/apiduo-studio-manifest/server/tests/site-manifest.test.mjs:844)