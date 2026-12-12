package service

import (
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	constant2 "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/tokenkit"

	"github.com/gin-gonic/gin"
)

func getImageToken(c *gin.Context, fileMeta *types.FileMeta, model string, stream bool) (int, error) {
	if fileMeta == nil || fileMeta.Source == nil {
		return 0, fmt.Errorf("image_url_is_nil")
	}

	img := tokenkit.Image{Detail: fileMeta.Detail}
	// Reading the size may download a URL image; operators can turn that off,
	// and the estimate then assumes a typical image size.
	measure := constant.GetMediaToken && (stream || constant.GetMediaTokenNotStream)
	if !measure || !tokenkit.ImageNeedsSize(model, img.Detail) {
		return tokenkit.ImageTokens(model, img), nil
	}

	config, format, err := GetImageConfig(c, fileMeta.Source)
	if err != nil {
		return 0, err
	}
	if (config.Width == 0 || config.Height == 0) && format == "" {
		return 0, fmt.Errorf("fail to decode image config: %s", fileMeta.GetIdentifier())
	}
	img.Width, img.Height = config.Width, config.Height
	logger.LogDebug(c, "image token input: format=%s, width=%d, height=%d", format, img.Width, img.Height)
	return tokenkit.ImageTokens(model, img), nil
}

func EstimateRequestToken(c *gin.Context, meta *types.TokenCountMeta, info *relaycommon.RelayInfo) (int, error) {
	// 是否统计token
	if !constant.CountToken {
		return 0, nil
	}
	return CountRequestToken(c, meta, info)
}

// PrepareRequestTokenEstimate reserves a byte-based upper bound without running
// the tokenizer. Only the missing-usage getter builds the exact prompt metadata.
// Media prices still use the existing size/policy calculation before admission.
func PrepareRequestTokenEstimate(c *gin.Context, info *relaycommon.RelayInfo) (int, *types.TokenCountMeta, error) {
	meta := &types.TokenCountMeta{TokenType: types.TokenTypeTokenizer}
	if request, ok := info.Request.(dto.TokenEstimationRequest); ok {
		meta = request.GetTokenCountMetaForEstimation()
	} else {
		switch request := info.Request.(type) {
		case *dto.OpenAIResponsesCompactionRequest, *dto.GeminiEmbeddingRequest, *dto.GeminiBatchEmbeddingRequest,
			*dto.RerankRequest, *dto.AlphaSearchRequest, *dto.DeepSeekToolsRequest:
			// These DTOs have no media or scalar billing multipliers.
		default:
			if request != nil {
				meta = request.GetTokenCountMeta()
			}
		}
	}
	if !constant.CountToken || info.RelayFormat == types.RelayFormatOpenAIRealtime {
		info.SetEstimatePromptTokens(0)
		return 0, meta, nil
	}
	// Transcription/translation count file duration, not text. Retain their
	// existing multipart validation and duration saturation before submission.
	if info.RelayMode == constant2.RelayModeAudioTranscription || info.RelayMode == constant2.RelayModeAudioTranslation {
		tokens, err := CountRequestToken(c, meta, info)
		info.SetEstimatePromptTokens(tokens)
		return tokens, meta, err
	}
	if meta == nil || meta.MaxTokens < 0 || meta.MessagesCount < 0 || meta.ToolsCount < 0 || meta.NameCount < 0 {
		return 0, meta, errors.New("invalid request token metadata")
	}
	var bodyBytes int64
	if info.BillingRequestInput != nil && info.BillingRequestInput.Body != nil {
		bodyBytes = int64(len(info.BillingRequestInput.Body))
	} else {
		storage, err := common.GetBodyStorage(c)
		if err != nil {
			return 0, meta, err
		}
		bodyBytes = storage.Size()
	}
	if bodyBytes < 0 {
		return 0, meta, errors.New("invalid request body size")
	}
	if bodyBytes == 0 && info.Request != nil {
		// Synthetic/internal requests can have a DTO without a body store.
		// Do not trust Content-Length or silently reserve zero for that DTO.
		body, err := common.Marshal(info.Request)
		if err != nil {
			return 0, meta, err
		}
		bodyBytes = int64(len(body))
	}
	mediaTokens, err := countRequestMediaTokens(c, meta, info)
	if err != nil {
		return 0, meta, err
	}
	// A BPE token covers at least one byte. Four per original JSON byte also
	// covers replacement UTF-8, joined separators and per-message/tool framing.
	// Media quantities are independent and retain their established estimates.
	reservation, err := common.QuotaFromFloatStrict(float64(bodyBytes)*4 + 3 + float64(mediaTokens))
	if err != nil {
		return 0, meta, err
	}
	request := info.Request
	frozen := *info
	info.SetPromptTokenEstimate(reservation, func() int {
		exactMeta := meta
		if request != nil {
			exactMeta = request.GetTokenCountMeta()
		}
		if exactMeta == nil {
			logger.LogWarn(c, common.LogText("request token fallback failed"))
			return 0
		}
		textMeta := *exactMeta
		textMeta.Files = nil
		tokens, countErr := CountRequestToken(c, &textMeta, &frozen)
		if countErr != nil {
			logger.LogWarn(c, common.LogText("request token fallback failed"))
			return 0
		}
		common.SetContextKey(c, constant.ContextKeyLocalCountTokens, true)
		return common.QuotaFromFloat(float64(tokens) + float64(mediaTokens))
	})
	return reservation, meta, nil
}

// CountRequestToken counts request tokens regardless of the billing estimation
// switch. Utility endpoints such as Claude's messages/count_tokens must remain
// available even when operators disable request-token estimation for relays.
func CountRequestToken(c *gin.Context, meta *types.TokenCountMeta, info *relaycommon.RelayInfo) (int, error) {
	if meta == nil {
		return 0, errors.New("token count meta is nil")
	}
	if meta.MessagesCount < 0 || meta.ToolsCount < 0 || meta.NameCount < 0 {
		return 0, errors.New("invalid request token metadata")
	}

	if info.RelayFormat == types.RelayFormatOpenAIRealtime {
		return 0, nil
	}
	if info.RelayMode == constant2.RelayModeAudioTranscription || info.RelayMode == constant2.RelayModeAudioTranslation {
		multiForm, err := common.ParseMultipartFormReusable(c)
		if err != nil {
			return 0, fmt.Errorf("error parsing multipart form: %v", err)
		}
		fileHeaders := multiForm.File["file"]
		totalAudioToken := 0
		for _, fileHeader := range fileHeaders {
			file, err := fileHeader.Open()
			if err != nil {
				return 0, fmt.Errorf("error opening audio file: %v", err)
			}
			defer file.Close()
			// get ext and io.seeker
			ext := filepath.Ext(fileHeader.Filename)
			duration, err := common.GetAudioDuration(c.Request.Context(), file, ext)
			if err != nil {
				return 0, fmt.Errorf("error getting audio duration: %v", err)
			}
			// duration 来自用户上传文件的元数据，可被伪造成天文数字或负数。
			// 负值会让 token 估算变成负数（低估预扣费），先钳到 0 再转换。
			if duration < 0 {
				duration = 0
			}
			// 一分钟 1000 token，与 $price / minute 对齐。
			totalAudioToken = common.QuotaFromFloat(float64(totalAudioToken) + float64(common.QuotaRound(math.Ceil(duration)/60.0*1000)))
		}
		return totalAudioToken, nil
	}

	model := common.GetContextKeyString(c, constant.ContextKeyOriginalModel)
	tkm := 0

	if meta.TokenType == types.TokenTypeTextNumber {
		tkm += utf8.RuneCountInString(meta.CombineText)
	} else {
		tkm += tokenkit.Count(model, meta.CombineText)
	}

	if info.RelayFormat == types.RelayFormatOpenAI {
		var err error
		tkm, err = common.QuotaFromFloatStrict(float64(tkm) + float64(meta.ToolsCount)*8 + float64(meta.MessagesCount)*3 + float64(meta.NameCount)*3 + 3)
		if err != nil {
			return 0, err
		}
	}

	mediaTokens, err := countRequestMediaTokens(c, meta, info)
	if err != nil {
		return 0, err
	}
	tkm = common.QuotaFromFloat(float64(tkm) + float64(mediaTokens))
	common.SetContextKey(c, constant.ContextKeyPromptTokens, tkm)
	return tkm, nil
}

func countRequestMediaTokens(c *gin.Context, meta *types.TokenCountMeta, info *relaycommon.RelayInfo) (int, error) {
	model := common.GetContextKeyString(c, constant.ContextKeyOriginalModel)
	tkm := 0
	shouldFetchFiles := true

	if info.RelayFormat == types.RelayFormatGemini {
		shouldFetchFiles = false
	}

	// 是否本地计算媒体token数量
	if !constant.GetMediaToken {
		shouldFetchFiles = false
	}

	// 是否在非流模式下本地计算媒体token数量
	if !constant.GetMediaTokenNotStream && !info.IsStream {
		shouldFetchFiles = false
	}

	// 使用统一的文件服务获取文件类型
	for _, file := range meta.Files {
		if file == nil || file.Source == nil {
			continue
		}

		// 如果文件类型未知且需要获取，通过 MIME 类型检测
		if file.FileType == "" || (file.Source.IsURL() && shouldFetchFiles) {
			// 注意：这里我们直接调用 LoadFileSource 而不是 GetMimeType
			// 因为 GetMimeType 内部可能会调用 GetFileTypeFromUrl (HEAD 请求)
			// 而我们这里既然要计算 token，通常需要完整数据
			cachedData, err := LoadFileSource(c, file.Source, "token_counter")
			if err != nil {
				if shouldFetchFiles {
					return 0, fmt.Errorf("error getting file type: %v", err)
				}
				continue
			}
			file.FileType = DetectFileType(cachedData.MimeType)
		}
	}

	for i, file := range meta.Files {
		if file == nil {
			continue
		}
		token := 4096
		switch file.FileType {
		case types.FileTypeImage:
			imageToken, err := getImageToken(c, file, model, info.IsStream)
			if err != nil {
				return 0, fmt.Errorf("error counting image token, media index[%d], identifier[%s], err: %v", i, file.GetIdentifier(), err)
			}
			token = imageToken
		case types.FileTypeAudio:
			token = 256
		case types.FileTypeVideo:
			token = 4096 * 2
		}
		var err error
		tkm, err = common.QuotaFromFloatStrict(float64(tkm) + float64(token))
		if err != nil {
			return 0, err
		}
	}

	return tkm, nil
}

func CountTokenRealtime(info *relaycommon.RelayInfo, request dto.RealtimeEvent, model string) (int, int, error) {
	audioToken := 0
	textToken := 0
	switch request.Type {
	case dto.RealtimeEventTypeSessionUpdate:
		if request.Session != nil {
			msgTokens := tokenkit.Count(model, request.Session.Instructions)
			textToken += msgTokens
		}
	case dto.RealtimeEventResponseAudioDelta:
		// count audio token
		atk, err := CountAudioTokenOutput(request.Delta, info.OutputAudioFormat)
		if err != nil {
			return 0, 0, fmt.Errorf("error counting audio token: %v", err)
		}
		audioToken += atk
	case dto.RealtimeEventResponseAudioTranscriptionDelta, dto.RealtimeEventResponseFunctionCallArgumentsDelta:
		// count text token
		tkm := tokenkit.Count(model, request.Delta)
		textToken += tkm
	case dto.RealtimeEventInputAudioBufferAppend:
		// count audio token
		atk, err := CountAudioTokenInput(request.Audio, info.InputAudioFormat)
		if err != nil {
			return 0, 0, fmt.Errorf("error counting audio token: %v", err)
		}
		audioToken += atk
	case dto.RealtimeEventConversationItemCreated:
		if request.Item != nil {
			switch request.Item.Type {
			case "message":
				for _, content := range request.Item.Content {
					if content.Type == "input_text" {
						tokens := tokenkit.Count(model, content.Text)
						textToken += tokens
					}
				}
			}
		}
	case dto.RealtimeEventTypeResponseDone:
		// count tools token
		if !info.IsFirstRequest {
			if info.RealtimeTools != nil && len(info.RealtimeTools) > 0 {
				for _, tool := range info.RealtimeTools {
					toolTokens := CountTokenInput(tool, model)
					textToken += 8
					textToken += toolTokens
				}
			}
		}
	}
	return textToken, audioToken, nil
}

func CountTokenInput(input any, model string) int {
	switch v := input.(type) {
	case string:
		return tokenkit.Count(model, v)
	case []string:
		var text strings.Builder
		for _, s := range v {
			text.WriteString(s)
		}
		return tokenkit.Count(model, text.String())
	case []any:
		var text strings.Builder
		for _, item := range v {
			text.WriteString(fmt.Sprintf("%v", item))
		}
		return tokenkit.Count(model, text.String())
	}
	return CountTokenInput(fmt.Sprintf("%v", input), model)
}

func CountAudioTokenInput(audioBase64 string, audioFormat string) (int, error) {
	if audioBase64 == "" {
		return 0, nil
	}
	duration, err := parseAudio(audioBase64, audioFormat)
	if err != nil {
		return 0, err
	}
	// duration 来自用户提供的音频元数据，饱和转换防止 int 回绕
	return common.QuotaFromFloat(duration / 60 * 100 / 0.06), nil
}

func CountAudioTokenOutput(audioBase64 string, audioFormat string) (int, error) {
	if audioBase64 == "" {
		return 0, nil
	}
	duration, err := parseAudio(audioBase64, audioFormat)
	if err != nil {
		return 0, err
	}
	// duration 来自上游返回的音频元数据，饱和转换防止 int 回绕
	return common.QuotaFromFloat(duration / 60 * 200 / 0.24), nil
}
