package helper

import (
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
)

// A Claude SSE data line ends with exactly one blank-line pair ("\n\n"); the
// frame must not carry an extra newline from the payload path.
func TestClaudeChunkDataEndsFrameWithBlankLine(t *testing.T) {
	c, recorder := newStreamTestContext(t)

	ClaudeChunkData(c, dto.ClaudeResponse{Type: "content_block_delta"}, `{"type":"content_block_delta","index":0}`)

	body := recorder.Body.String()
	assert.Equal(t, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0}\n\n", body)
	assert.NotContains(t, body, "\n\n\n")
}
