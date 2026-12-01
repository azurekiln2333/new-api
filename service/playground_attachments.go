package service

import (
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
)

// ValidatePlaygroundAttachments admits only bounded inline media on Playground.
// It counts every occurrence in the resent history and leaves the original body
// reusable for relay parsing and passthrough. General API relay is unaffected.
func ValidatePlaygroundAttachments(c *gin.Context) error {
	const (
		maxAttachments = 4
		maxFileBytes   = 2 << 20
		maxTotalBytes  = 4 << 20
	)
	var request struct {
		Messages []dto.Message `json:"messages"`
	}
	if err := common.UnmarshalBodyReusableNoCopy(c, &request); err != nil {
		return err
	}

	// Localize only on rejection: language lookup may load the user cache.
	// The fixed error never contains a filename, URL or file bytes.
	invalidAttachment := func() error {
		return errors.New(i18n.T(c, i18n.MsgRelayRequestRejected))
	}
	count, totalBytes := 0, 0
	for _, message := range request.Messages {
		if message.Content == nil || message.IsStringContent() {
			continue
		}
		parts, ok := message.Content.([]any)
		if !ok {
			return invalidAttachment()
		}
		for _, part := range parts {
			content, ok := part.(map[string]any)
			if !ok {
				return invalidAttachment()
			}
			kind, _ := content["type"].(string)
			// Inspect the original parts: DTO ParseContent intentionally drops
			// malformed media and prefers file_id even alongside file_data.
			for _, field := range []string{"image_url", "file", "input_audio", "video_url"} {
				if _, present := content[field]; present && field != kind {
					return invalidAttachment()
				}
			}
			var dataURL string
			switch kind {
			case dto.ContentTypeText:
				if _, ok := content["text"].(string); !ok {
					return invalidAttachment()
				}
				continue
			case dto.ContentTypeImageURL:
				image, ok := content["image_url"].(map[string]any)
				if !ok {
					return invalidAttachment()
				}
				dataURL, ok = image["url"].(string)
				if !ok {
					return invalidAttachment()
				}
			case dto.ContentTypeFile:
				file, ok := content["file"].(map[string]any)
				if !ok {
					return invalidAttachment()
				}
				if _, hasFileID := file["file_id"]; hasFileID {
					return invalidAttachment()
				}
				filename, ok := file["filename"].(string)
				if !ok || filename == "" {
					return invalidAttachment()
				}
				dataURL, ok = file["file_data"].(string)
				if !ok {
					return invalidAttachment()
				}
			default:
				return invalidAttachment()
			}
			count++
			if count > maxAttachments {
				return invalidAttachment()
			}

			header, encoded, ok := strings.Cut(dataURL, ",")
			if !ok {
				return invalidAttachment()
			}
			mimeType, ok := strings.CutPrefix(header, "data:")
			if !ok {
				return invalidAttachment()
			}
			mimeType, ok = strings.CutSuffix(mimeType, ";base64")
			if !ok {
				return invalidAttachment()
			}
			switch mimeType {
			case "image/png", "image/jpeg", "image/webp", "image/gif":
				if kind != dto.ContentTypeImageURL {
					return invalidAttachment()
				}
			case "application/pdf", "text/plain":
				if kind != dto.ContentTypeFile {
					return invalidAttachment()
				}
			default:
				return invalidAttachment()
			}
			// Bound allocation before decoding; declared file sizes and HTTP
			// Content-Length are not attachment admission evidence. Strict mode
			// rejects noncanonical trailing bits as well as incomplete Base64.
			if len(encoded) == 0 || len(encoded) > base64.StdEncoding.EncodedLen(maxFileBytes) || len(encoded)%4 != 0 || strings.ContainsAny(encoded, "\r\n") {
				return invalidAttachment()
			}
			decoded, err := base64.StdEncoding.Strict().DecodeString(encoded)
			if err != nil || len(decoded) == 0 || len(decoded) > maxFileBytes || len(decoded) > maxTotalBytes-totalBytes {
				return invalidAttachment()
			}
			totalBytes += len(decoded)

			// Check the actual MIME signature and image header without expanding
			// image pixels. This is admission, not full document/codec validation.
			switch mimeType {
			case "text/plain":
				if !utf8.Valid(decoded) {
					return invalidAttachment()
				}
				for _, value := range decoded {
					if value < 0x20 && value != '\t' && value != '\n' && value != '\r' && value != '\f' || value == 0x7f {
						return invalidAttachment()
					}
				}
			case "application/pdf":
				if http.DetectContentType(decoded) != mimeType {
					return invalidAttachment()
				}
			default:
				if http.DetectContentType(decoded) != mimeType {
					return invalidAttachment()
				}
				config, format, err := decodeImageConfig(decoded)
				if err != nil || "image/"+format != mimeType || config.Width <= 0 || config.Height <= 0 {
					return invalidAttachment()
				}
			}
		}
	}
	return nil
}
