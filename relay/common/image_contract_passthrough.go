package common

import (
	"github.com/gin-gonic/gin"

	"github.com/QuantumNous/new-api/relaykit/dto"
)

// ImageContractPassthroughHook returns the upstream payload object for an
// OpenAI-compatible image conversion, optionally preserving contract-declared
// extension parameters that live in ImageRequest.Extra (whose upstream
// MarshalJSON intentionally omits them to avoid leaking unvetted fields).
//
// Registered once at startup by an OWN service file (service package already
// imports model pricing snapshot readers), so relay/channel/openai does not
// import model and no import cycle is created. The default is a pure identity
// function: behaviour is unchanged unless a contract explicitly declares the
// parameter keys present in request.Extra.
type ImageContractPassthroughHook func(c *gin.Context, info *RelayInfo, request dto.ImageRequest) any

var imageContractPassthroughHook ImageContractPassthroughHook

func RegisterImageContractPassthroughHook(fn ImageContractPassthroughHook) {
	if fn != nil {
		imageContractPassthroughHook = fn
	}
}

// ApplyImageContractPassthrough returns a non-nil replacement payload only when
// contract-declared Extra fields should be preserved; returning nil means the
// caller keeps its original `return request, nil` statement untouched.
func ApplyImageContractPassthrough(c *gin.Context, info *RelayInfo, request dto.ImageRequest) any {
	if imageContractPassthroughHook != nil && len(request.Extra) > 0 {
		return imageContractPassthroughHook(c, info, request)
	}
	return nil
}
