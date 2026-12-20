package service

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"sync"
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
	// Capture inline media lengths before media estimation, which can clear
	// large base64 sources. Keep URL sources in the text bound: they are not
	// inline payload bytes, and ordinary prompt text must remain reserved.
	inlineMediaBytes := int64(0)
	for _, file := range meta.Files {
		if file == nil || file.Source == nil || file.Source.IsURL() {
			continue
		}
		rawData := file.Source.GetRawData()
		if strings.HasPrefix(rawData, "data:") {
			_, encoded, ok := strings.Cut(rawData, ";base64,")
			if !ok {
				continue
			}
			rawData = encoded
		}
		if rawData == "" {
			continue
		}
		dataBytes := int64(len(rawData))
		if dataBytes > bodyBytes || inlineMediaBytes > bodyBytes-dataBytes {
			return 0, meta, errors.New("invalid inline media byte estimate")
		}
		inlineMediaBytes += dataBytes
	}
	mediaTokens, err := countRequestMediaTokens(c, meta, info)
	if err != nil {
		return 0, meta, err
	}
	textBytes := bodyBytes - inlineMediaBytes
	// OpenAI BPE has a one-token-per-byte upper bound. Weighted estimators can
	// exceed that (for example repeated '@'), so preserve main's fourfold text
	// headroom for those families. Inline media stays separately estimated.
	textMultiplier := 4.0
	if tokenkit.ModelFamily(common.GetContextKeyString(c, constant.ContextKeyOriginalModel)) == tokenkit.FamilyOpenAI {
		textMultiplier = 1
	}
	reservation, err := common.QuotaFromFloatStrict(float64(textBytes)*textMultiplier + 3 + float64(mediaTokens))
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
		tokens, countErr := countRequestToken(c, &textMeta, &frozen, &fallbackPromptPrefixes)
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
	return countRequestToken(c, meta, info, nil)
}

func countRequestToken(c *gin.Context, meta *types.TokenCountMeta, info *relaycommon.RelayInfo, prefixes *promptPrefixCache) (int, error) {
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
	} else if prefixes != nil {
		tkm = prefixes.count(info, model, meta.CombineText, tokenkit.Count)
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
	case dto.RealtimeEventResponseAudioDelta, "response.output_audio.delta":
		// count audio token
		atk, err := CountAudioTokenOutput(request.Delta, info.OutputAudioFormat)
		if err != nil {
			return 0, 0, fmt.Errorf("error counting audio token: %v", err)
		}
		audioToken += atk
	case dto.RealtimeEventResponseAudioTranscriptionDelta, "response.output_audio_transcript.delta",
		"response.text.delta", "response.output_text.delta", dto.RealtimeEventResponseFunctionCallArgumentsDelta:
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
					if content.Type == "input_text" && (request.Item.Role == "" || request.Item.Role == "user") {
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

// One fixed-size entry per slot. Collisions evict a count, never an identity
// check. No prompt, model string or conversation identifier is retained.
var fallbackPromptPrefixes promptPrefixCache

type promptPrefixCache struct {
	mu      sync.Mutex
	entries [2048]promptPrefix
}

type promptPrefix struct {
	user, token   int
	model, digest [sha256.Size]byte
	end, tokens   int
}

// Both cl100k and o200k end a piece after LF followed by an ASCII letter.
// This also resets tokenkit's long-run splitting. Other families round a
// fractional estimate once over the entire text and cannot be split here.
func (cache *promptPrefixCache) count(info *relaycommon.RelayInfo, model, text string, count func(string, string) int) int {
	const minimum = 16 << 10
	if len(text) <= minimum || tokenkit.ModelFamily(model) != tokenkit.FamilyOpenAI {
		return count(model, text)
	}
	end := len(text) - 1
	for end >= minimum {
		next := text[end]
		if text[end-1] == '\n' && (next >= 'a' && next <= 'z' || next >= 'A' && next <= 'Z') {
			break
		}
		end--
	}
	if end < minimum {
		return count(model, text)
	}
	current := promptPrefix{user: info.UserId, token: info.TokenId, model: sha256.Sum256([]byte(model)), end: end}
	// Shared system prompts should not funnel unrelated owners into one slot.
	var key [16 + sha256.Size + 1024]byte
	binary.LittleEndian.PutUint64(key[:8], uint64(current.user))
	binary.LittleEndian.PutUint64(key[8:16], uint64(current.token))
	copy(key[16:], current.model[:])
	copy(key[16+sha256.Size:], text[:1024])
	lead := sha256.Sum256(key[:])
	index := int(binary.LittleEndian.Uint16(lead[:])) % len(cache.entries)
	cache.mu.Lock()
	previous := cache.entries[index]
	cache.mu.Unlock()
	// Stream the prefix through one bounded scratch buffer. When history
	// grows, continue the same hash past the previously cached boundary.
	digest := sha256.New()
	var scratch [8192]byte
	start, hashed := 0, 0
	hashThrough := func(limit int) {
		for hashed < limit {
			n := copy(scratch[:], text[hashed:limit])
			_, _ = digest.Write(scratch[:n])
			hashed += n
		}
		digest.Sum(current.digest[:0])
	}
	if previous.end >= minimum && previous.end <= end &&
		previous.user == current.user && previous.token == current.token && previous.model == current.model {
		next := text[previous.end]
		if next >= 'a' && next <= 'z' || next >= 'A' && next <= 'Z' {
			hashThrough(previous.end)
			if current.digest == previous.digest {
				current.tokens = previous.tokens
				start = previous.end
			}
		}
	}
	if start < end {
		current.tokens += count(model, text[start:end])
		hashThrough(end)
		cache.mu.Lock()
		cache.entries[index] = current
		cache.mu.Unlock()
	}
	return current.tokens + count(model, text[end:])
}
