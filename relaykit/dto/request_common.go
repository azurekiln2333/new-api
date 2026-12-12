package dto

import (
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/types"
)

type Request interface {
	GetTokenCountMeta() *types.TokenCountMeta
	IsStream(c *http.Request) bool
	SetModelName(modelName string)
}

// TokenEstimationRequest exposes pricing/media metadata without joining prompt
// text. Exact counting keeps using Request.GetTokenCountMeta after the response.
type TokenEstimationRequest interface {
	GetTokenCountMetaForEstimation() *types.TokenCountMeta
}

type tokenCountTexts struct {
	exact bool
	parts []string
}

func (text *tokenCountTexts) append(parts ...string) {
	if text.exact {
		text.parts = append(text.parts, parts...)
	}
}

func (text *tokenCountTexts) join() string {
	return strings.Join(text.parts, "\n")
}

type BaseRequest struct {
}

func (b *BaseRequest) GetTokenCountMeta() *types.TokenCountMeta {
	return &types.TokenCountMeta{
		TokenType: types.TokenTypeTokenizer,
	}
}
func (b *BaseRequest) IsStream(c *http.Request) bool {
	return false
}
func (b *BaseRequest) SetModelName(modelName string) {}
