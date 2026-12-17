package controller

import (
	"strings"

	/* APIDUO:coding-surface:BEGIN */
	"github.com/QuantumNous/new-api/common"
	/* APIDUO:coding-surface:END */
	"github.com/QuantumNous/new-api/setting/system_setting"
)

func paymentReturnPath(suffix string) string {
	/* APIDUO:coding-surface:BEGIN */
	// 独立运营门面（APIDUO_SURFACE=coding）没有钱包页：/wallet 与 /coding-plan/console
	// 的回跳统一收敛到 /console，保留 ?pay=... 查询串；full 门面保持原路径。
	if common.ApiduoSurface() == common.SurfaceCoding {
		switch {
		case strings.HasPrefix(suffix, "/wallet"):
			suffix = "/console" + strings.TrimPrefix(suffix, "/wallet")
		case strings.HasPrefix(suffix, "/coding-plan/console"):
			suffix = "/console" + strings.TrimPrefix(suffix, "/coding-plan/console")
		}
	}
	/* APIDUO:coding-surface:END */
	base := strings.TrimRight(system_setting.ServerAddress, "/")
	return base + suffix
}
