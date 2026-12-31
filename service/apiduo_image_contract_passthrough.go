package service

import (
	"github.com/gin-gonic/gin"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

// contractPassthroughImage wraps dto.ImageRequest without altering its type in
// RelayInfo, and appends only contract-declared Extra keys during JSON encoding.
type contractPassthroughImage struct {
	request  dto.ImageRequest
	passthru map[string]any
}

func (w contractPassthroughImage) MarshalJSON() ([]byte, error) {
	base, err := w.request.MarshalJSON()
	if err != nil {
		return nil, err
	}
	out := make(map[string]common.RawMessage, len(w.passthru)+4)
	if err := common.Unmarshal(base, &out); err != nil {
		return nil, err
	}
	for k, v := range w.passthru {
		// Never let an extension key overwrite a canonical ImageRequest struct
		// field that the adaptor already serialized.
		if _, exists := out[k]; exists {
			continue
		}
		raw, mErr := common.Marshal(v)
		if mErr != nil {
			return nil, mErr
		}
		out[k] = raw
	}
	return common.Marshal(out)
}

func init() {
	relaycommon.RegisterImageContractPassthroughHook(func(c *gin.Context, info *relaycommon.RelayInfo, request dto.ImageRequest) any {
		if len(request.Extra) == 0 || info == nil {
			return nil
		}
		declared := contractImageParamAllowlist(info.GetOriginModelName())
		if len(declared) == 0 {
			return nil
		}
		extra := make(map[string]any, 2)
		for k, raw := range request.Extra {
			if _, ok := declared[k]; !ok {
				continue
			}
			// Never forward control fields or model selectors via Extra.
			if k == "model" || k == "prompt" || k == "group" || k == "stream" {
				continue
			}
			var val any
			if err := common.Unmarshal(raw, &val); err != nil {
				continue
			}
			extra[k] = val
		}
		if len(extra) == 0 {
			return nil
		}
		return contractPassthroughImage{request: request, passthru: extra}
	})
}

func contractImageParamAllowlist(modelName string) map[string]struct{} {
	if modelName == "" {
		return nil
	}
	for _, row := range model.GetPricing() {
		if row.ModelName != modelName {
			continue
		}
		for _, op := range row.OperationContracts {
			if op.Operation == "images.generate" {
				out := make(map[string]struct{}, len(op.Params))
				for k := range op.Params {
					out[k] = struct{}{}
				}
				return out
			}
		}
		return nil
	}
	return nil
}
