package openai

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relay/requestplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/tidwall/gjson"
)

func OpenaiRealtimeHandler(c *gin.Context, info *relaycommon.RelayInfo) (*types.NewAPIError, *dto.RealtimeUsage) {
	if info == nil || info.ClientWs == nil || info.TargetWs == nil {
		return types.NewError(fmt.Errorf("invalid websocket connection"), types.ErrorCodeBadResponse), nil
	}

	info.IsStream = true
	clientConn := info.ClientWs
	targetConn := info.TargetWs

	clientClosed := make(chan struct{})
	targetClosed := make(chan struct{})
	sendChan := make(chan []byte, 100)
	receiveChan := make(chan []byte, 100)
	errChan := make(chan error, 2)
	readersDone := make(chan struct{}, 2)
	reportError := func(err error) {
		select {
		case errChan <- err:
		default:
		}
	}

	var accounting realtimeAccounting

	// The request plugins answer the client and cancel upstream responses
	// from either reader, so each socket takes one writer at a time.
	var clientWriteMu, targetWriteMu sync.Mutex
	writeClient := func(message []byte) error {
		clientWriteMu.Lock()
		defer clientWriteMu.Unlock()
		if err := helper.WssString(c, clientConn, string(message)); err != nil {
			return err
		}
		service.RecordGatewayErrorResponse(c, message, 0)
		return nil
	}
	writeTarget := func(message []byte) error {
		targetWriteMu.Lock()
		defer targetWriteMu.Unlock()
		return helper.WssString(c, targetConn, string(message))
	}
	plugins := requestplugin.NewRealtime(c, info, func(message []byte) {
		if err := writeClient(message); err != nil {
			reportError(fmt.Errorf("error writing to client: %v", err))
		}
	}, func(message []byte) {
		if err := writeTarget(message); err != nil {
			reportError(fmt.Errorf("error writing to target: %v", err))
		}
	})
	if plugins != nil {
		// The consume log reads what the plugins did once the session ends.
		defer plugins.Close(info)
	}

	gopool.Go(func() {
		defer func() { readersDone <- struct{}{} }()
		defer func() {
			if r := recover(); r != nil {
				reportError(fmt.Errorf("panic in client reader: %v", r))
			}
		}()
		for {
			select {
			case <-c.Done():
				return
			default:
				_, message, err := clientConn.ReadMessage()
				if err != nil {
					if !websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
						reportError(fmt.Errorf("error reading from client: %v", err))
					}
					close(clientClosed)
					return
				}

				realtimeEvent := &dto.RealtimeEvent{}
				err = common.Unmarshal(message, realtimeEvent)
				if err != nil {
					reportError(fmt.Errorf("error unmarshalling message: %v", err))
					return
				}
				if plugins != nil {
					patched, dropped := plugins.ClientEvent(realtimeEvent.Type, message)
					if dropped {
						continue
					}
					if patched != nil {
						message, realtimeEvent = patched, &dto.RealtimeEvent{}
						if err = common.Unmarshal(message, realtimeEvent); err != nil {
							reportError(fmt.Errorf("error unmarshalling message: %v", err))
							return
						}
					}
				}

				if err := accounting.clientEvent(info, realtimeEvent); err != nil {
					reportError(err)
					return
				}

				err = writeTarget(message)
				if err != nil {
					reportError(fmt.Errorf("error writing to target: %v", err))
					return
				}

				select {
				case sendChan <- message:
				default:
				}
			}
		}
	})

	gopool.Go(func() {
		defer func() { readersDone <- struct{}{} }()
		defer func() {
			if r := recover(); r != nil {
				reportError(fmt.Errorf("panic in target reader: %v", r))
			}
		}()
		for {
			select {
			case <-c.Done():
				return
			default:
				_, message, err := targetConn.ReadMessage()
				if err != nil {
					if !websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
						reportError(fmt.Errorf("error reading from target: %v", err))
					}
					close(targetClosed)
					return
				}
				info.SetFirstResponseTime()
				realtimeEvent := &dto.RealtimeEvent{}
				err = common.Unmarshal(message, realtimeEvent)
				if err != nil {
					reportError(fmt.Errorf("error unmarshalling message: %v", err))
					return
				}

				responseID := gjson.GetBytes(message, "response.id").Str
				quota, err := accounting.serverEvent(c, info, realtimeEvent, responseID)
				if err != nil {
					reportError(err)
					return
				}

				// Usage and session decisions above retain the original event. Only
				// the client/plugin copy receives fixed-safe upstream error fields.
				clientMessage, sanitizeErr := service.SanitizeUpstreamErrorEvent(c, message, 0)
				if sanitizeErr != nil {
					reportError(fmt.Errorf("invalid upstream realtime event: %w", sanitizeErr))
					return
				}
				if plugins != nil {
					var responseUsage *dto.RealtimeUsage
					if realtimeEvent.Response != nil {
						responseUsage = realtimeEvent.Response.Usage
					}
					plugins.ServerEvent(realtimeEvent.Type, clientMessage, responseUsage, quota)
				} else if err = writeClient(clientMessage); err != nil {
					reportError(fmt.Errorf("error writing to client: %v", err))
					return
				}

				select {
				case receiveChan <- message:
				default:
				}
			}
		}
	})

	select {
	case <-clientClosed:
	case <-targetClosed:
	case err := <-errChan:
		//return service.OpenAIErrorWrapper(err, "realtime_error", http.StatusInternalServerError), nil
		logger.LogError(c, common.LogText("realtime error: %s", err.Error()))
	case <-c.Done():
	}

	_ = clientConn.Close()
	_ = targetConn.Close()
	// Both readers must release their plugin/context state before its final
	// report and the host settlement. Closing sockets also unblocks writes.
	<-readersDone
	<-readersDone
	return nil, accounting.finish(c, info)
}

// realtimeAccounting serializes both socket readers with finalization. Pending
// text/audio estimates are used only until an authoritative response usage
// arrives, and no event can reserve after finish closes the accounting state.
type realtimeAccounting struct {
	mu        sync.Mutex
	closed    bool
	finalized bool
	active    bool
	pending   dto.RealtimeUsage
	inFlight  dto.RealtimeUsage
	billing   service.RealtimeBilling
	completed map[[sha256.Size]byte]struct{}
}

func (accounting *realtimeAccounting) clientEvent(info *relaycommon.RelayInfo, event *dto.RealtimeEvent) error {
	accounting.mu.Lock()
	defer accounting.mu.Unlock()
	if accounting.closed {
		return fmt.Errorf("realtime accounting closed")
	}
	if info == nil || event == nil {
		return fmt.Errorf("invalid realtime client event")
	}
	if event.Type == dto.RealtimeEventTypeSessionUpdate && event.Session != nil && event.Session.Tools != nil {
		info.RealtimeTools = event.Session.Tools
	}
	if event.Type == dto.RealtimeEventTypeResponseCreate {
		if accounting.active {
			return fmt.Errorf("realtime response already active")
		}
		accounting.inFlight = accounting.pending
		accounting.pending = dto.RealtimeUsage{}
		accounting.active = true
		return nil
	}
	text, audio, err := service.CountTokenRealtime(info, *event, info.GetUpstreamModelName())
	if err != nil {
		return fmt.Errorf("error counting text token: %w", err)
	}
	return accounting.addUsage(&accounting.pending, text, audio, true)
}

func (accounting *realtimeAccounting) serverEvent(c *gin.Context, info *relaycommon.RelayInfo, event *dto.RealtimeEvent, responseIDs ...string) (int, error) {
	accounting.mu.Lock()
	defer accounting.mu.Unlock()
	if accounting.closed {
		return 0, fmt.Errorf("realtime accounting closed")
	}
	if info == nil || event == nil {
		return 0, fmt.Errorf("invalid realtime server event")
	}
	switch event.Type {
	case dto.RealtimeEventTypeResponseDone:
		// Response IDs survive event replays. Fall back to the protocol's
		// unique server event ID for compatible providers without response.id.
		identity := ""
		if len(responseIDs) > 0 && responseIDs[0] != "" {
			identity = "response:" + responseIDs[0]
		} else if event.EventId != "" {
			identity = "event:" + event.EventId
		}
		var key [sha256.Size]byte
		if identity != "" {
			key = sha256.Sum256([]byte(identity))
			if _, exists := accounting.completed[key]; exists {
				return 0, nil
			}
		}
		limitReached := identity != "" && len(accounting.completed) == 4096
		var part *dto.RealtimeUsage
		if event.Response != nil {
			part = event.Response.Usage
		}
		fallback := &accounting.pending
		if accounting.active {
			fallback = &accounting.inFlight
		}
		if part == nil {
			text, audio, err := service.CountTokenRealtime(info, *event, info.GetUpstreamModelName())
			if err != nil {
				return 0, fmt.Errorf("error counting text token: %w", err)
			}
			if err := accounting.addUsage(fallback, text, audio, true); err != nil {
				return 0, err
			}
			part = fallback
		}
		info.IsFirstRequest = false
		quota, err := accounting.billing.AddResponse(c, info, part)
		if err != nil {
			if errors.Is(err, service.ErrInvalidRealtimeUsage) && fallback.TotalTokens > 0 {
				// Rejected facts never replace valid local estimates. A failed
				// hold, unlike invalid facts, already accepted the authoritative
				// usage and must not add the same fallback a second time.
				_, _ = accounting.billing.AddResponse(c, info, fallback)
			}
			*fallback = dto.RealtimeUsage{}
			accounting.active = false
			accounting.closed = true
			return 0, fmt.Errorf("error consume usage: %w", err)
		}
		*fallback = dto.RealtimeUsage{}
		accounting.active = false
		if limitReached {
			// Keep this response's accepted usage for final settlement, then
			// stop before accepting events that cannot be replay-deduplicated.
			accounting.closed = true
			return quota, fmt.Errorf("realtime response accounting limit reached")
		}
		if identity != "" {
			if accounting.completed == nil {
				accounting.completed = make(map[[sha256.Size]byte]struct{})
			}
			accounting.completed[key] = struct{}{}
		}
		return quota, nil
	case dto.RealtimeEventTypeSessionUpdated, dto.RealtimeEventTypeSessionCreated:
		if event.Session != nil {
			info.InputAudioFormat = common.GetStringIfEmpty(event.Session.InputAudioFormat, info.InputAudioFormat)
			info.OutputAudioFormat = common.GetStringIfEmpty(event.Session.OutputAudioFormat, info.OutputAudioFormat)
		}
	default:
		text, audio, err := service.CountTokenRealtime(info, *event, info.GetUpstreamModelName())
		if err != nil {
			return 0, fmt.Errorf("error counting text token: %w", err)
		}
		// conversation.item.created acknowledges input_text accepted into the
		// conversation; client item.create is not counted again. Assistant
		// text is counted from response deltas, not the item snapshot.
		input := event.Type == dto.RealtimeEventConversationItemCreated
		target := &accounting.pending
		if accounting.active {
			target = &accounting.inFlight
		}
		if err := accounting.addUsage(target, text, audio, input); err != nil {
			return 0, err
		}
	}
	return 0, nil
}

func (accounting *realtimeAccounting) addUsage(usage *dto.RealtimeUsage, text, audio int, input bool) error {
	if usage == nil {
		return fmt.Errorf("invalid realtime usage")
	}
	if text < 0 || audio < 0 || audio > math.MaxInt-text {
		return fmt.Errorf("invalid realtime token count")
	}
	tokens := text + audio
	inputTokens := &usage.OutputTokens
	textTokens := &usage.OutputTokenDetails.TextTokens
	audioTokens := &usage.OutputTokenDetails.AudioTokens
	if input {
		inputTokens = &usage.InputTokens
		textTokens = &usage.InputTokenDetails.TextTokens
		audioTokens = &usage.InputTokenDetails.AudioTokens
	}
	fields := [...]struct {
		dst   *int
		count int
	}{
		{&usage.TotalTokens, tokens},
		{inputTokens, tokens},
		{textTokens, text},
		{audioTokens, audio},
	}
	for _, field := range fields {
		if *field.dst < 0 || field.count > math.MaxInt-*field.dst {
			return fmt.Errorf("invalid realtime token count")
		}
	}
	for _, field := range fields {
		*field.dst += field.count
	}
	return nil
}

func (accounting *realtimeAccounting) finish(c *gin.Context, info *relaycommon.RelayInfo) *dto.RealtimeUsage {
	if accounting == nil {
		return &dto.RealtimeUsage{}
	}
	accounting.mu.Lock()
	defer accounting.mu.Unlock()
	if accounting.finalized {
		return &accounting.billing.Usage
	}
	accounting.closed = true
	accounting.finalized = true
	for _, pending := range []*dto.RealtimeUsage{&accounting.inFlight, &accounting.pending} {
		if pending.TotalTokens == 0 {
			continue
		}
		if c != nil && info != nil {
			if _, err := accounting.billing.AddResponse(c, info, pending); err != nil {
				logger.LogError(c, common.LogText("realtime pending usage reservation failed at disconnect"))
			}
			continue
		}
		if err := accounting.billing.AddUsage(pending); err != nil {
			logger.LogError(c, common.LogText("invalid pending realtime usage at disconnect"))
		}
	}
	accounting.pending = dto.RealtimeUsage{}
	accounting.inFlight = dto.RealtimeUsage{}
	accounting.active = false
	return &accounting.billing.Usage
}
