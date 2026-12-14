package openai

import (
	"fmt"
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
			select {
			case errChan <- fmt.Errorf("error writing to client: %v", err):
			default:
			}
		}
	}, func(message []byte) {
		if err := writeTarget(message); err != nil {
			select {
			case errChan <- fmt.Errorf("error writing to target: %v", err):
			default:
			}
		}
	})
	if plugins != nil {
		// The consume log reads what the plugins did once the session ends.
		defer plugins.Close(info)
	}

	gopool.Go(func() {
		defer func() {
			if r := recover(); r != nil {
				errChan <- fmt.Errorf("panic in client reader: %v", r)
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
						errChan <- fmt.Errorf("error reading from client: %v", err)
					}
					close(clientClosed)
					return
				}

				realtimeEvent := &dto.RealtimeEvent{}
				err = common.Unmarshal(message, realtimeEvent)
				if err != nil {
					errChan <- fmt.Errorf("error unmarshalling message: %v", err)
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
							errChan <- fmt.Errorf("error unmarshalling message: %v", err)
							return
						}
					}
				}

				if err := accounting.clientEvent(info, realtimeEvent); err != nil {
					errChan <- err
					return
				}

				err = writeTarget(message)
				if err != nil {
					errChan <- fmt.Errorf("error writing to target: %v", err)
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
		defer func() {
			if r := recover(); r != nil {
				errChan <- fmt.Errorf("panic in target reader: %v", r)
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
						errChan <- fmt.Errorf("error reading from target: %v", err)
					}
					close(targetClosed)
					return
				}
				info.SetFirstResponseTime()
				realtimeEvent := &dto.RealtimeEvent{}
				err = common.Unmarshal(message, realtimeEvent)
				if err != nil {
					errChan <- fmt.Errorf("error unmarshalling message: %v", err)
					return
				}

				quota, err := accounting.serverEvent(c, info, realtimeEvent)
				if err != nil {
					errChan <- err
					return
				}

				// Usage and session decisions above retain the original event. Only
				// the client/plugin copy receives fixed-safe upstream error fields.
				clientMessage, sanitizeErr := service.SanitizeUpstreamErrorEvent(c, message, 0)
				if sanitizeErr != nil {
					errChan <- fmt.Errorf("invalid upstream realtime event: %w", sanitizeErr)
					return
				}
				if plugins != nil {
					var responseUsage *dto.RealtimeUsage
					if realtimeEvent.Response != nil {
						responseUsage = realtimeEvent.Response.Usage
					}
					plugins.ServerEvent(realtimeEvent.Type, clientMessage, responseUsage, quota)
				} else if err = writeClient(clientMessage); err != nil {
					errChan <- fmt.Errorf("error writing to client: %v", err)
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

	return nil, accounting.finish(c, info)
}

// Both socket readers contribute to the local estimate. Serialize each event
// with final settlement so a late reader cannot reserve after disconnect.
type realtimeAccounting struct {
	mu      sync.Mutex
	closed  bool
	pending dto.RealtimeUsage
	billing service.RealtimeBilling
}

func (a *realtimeAccounting) clientEvent(info *relaycommon.RelayInfo, event *dto.RealtimeEvent) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return fmt.Errorf("realtime accounting closed")
	}
	if event.Type == dto.RealtimeEventTypeSessionUpdate && event.Session != nil && event.Session.Tools != nil {
		info.RealtimeTools = event.Session.Tools
	}
	return a.countInput(info, event)
}

func (a *realtimeAccounting) countInput(info *relaycommon.RelayInfo, event *dto.RealtimeEvent) error {
	text, audio, err := service.CountTokenRealtime(info, *event, info.UpstreamModelName)
	if err != nil {
		return fmt.Errorf("error counting text token: %w", err)
	}
	a.pending.TotalTokens += text + audio
	a.pending.InputTokens += text + audio
	a.pending.InputTokenDetails.TextTokens += text
	a.pending.InputTokenDetails.AudioTokens += audio
	return nil
}

func (a *realtimeAccounting) serverEvent(c *gin.Context, info *relaycommon.RelayInfo, event *dto.RealtimeEvent) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return 0, fmt.Errorf("realtime accounting closed")
	}
	switch event.Type {
	case dto.RealtimeEventTypeResponseDone:
		var part *dto.RealtimeUsage
		if event.Response != nil {
			part = event.Response.Usage
		}
		if part == nil {
			if err := a.countInput(info, event); err != nil {
				return 0, err
			}
			info.IsFirstRequest = false
			part = &a.pending
		}
		quota, err := a.billing.AddResponse(c, info, part)
		// AddResponse already counted this response even if funding failed.
		a.pending = dto.RealtimeUsage{}
		if err != nil {
			a.closed = true
			return 0, fmt.Errorf("error consume usage: %w", err)
		}
		return quota, nil
	case dto.RealtimeEventTypeSessionUpdated, dto.RealtimeEventTypeSessionCreated:
		if event.Session != nil {
			info.InputAudioFormat = common.GetStringIfEmpty(event.Session.InputAudioFormat, info.InputAudioFormat)
			info.OutputAudioFormat = common.GetStringIfEmpty(event.Session.OutputAudioFormat, info.OutputAudioFormat)
		}
	default:
		text, audio, err := service.CountTokenRealtime(info, *event, info.UpstreamModelName)
		if err != nil {
			return 0, fmt.Errorf("error counting text token: %w", err)
		}
		a.pending.TotalTokens += text + audio
		a.pending.OutputTokens += text + audio
		a.pending.OutputTokenDetails.TextTokens += text
		a.pending.OutputTokenDetails.AudioTokens += audio
	}
	return 0, nil
}

func (a *realtimeAccounting) finish(c *gin.Context, info *relaycommon.RelayInfo) *dto.RealtimeUsage {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.closed = true
	if a.pending.TotalTokens != 0 {
		_, _ = a.billing.AddResponse(c, info, &a.pending)
		a.pending = dto.RealtimeUsage{}
	}
	return &a.billing.Usage
}
