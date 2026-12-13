package openai

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relay/requestplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

type realtimeSocketMessage struct {
	body       []byte
	fromClient bool
	closeErr   error
}

func OpenaiRealtimeHandler(c *gin.Context, info *relaycommon.RelayInfo) (*types.NewAPIError, *dto.RealtimeUsage) {
	if info == nil || info.ClientWs == nil || info.TargetWs == nil {
		return types.NewError(fmt.Errorf("invalid websocket connection"), types.ErrorCodeBadResponse), nil
	}
	info.IsStream = true
	clientConn, targetConn := info.ClientWs, info.TargetWs
	ctx, cancel := context.WithCancel(c.Request.Context())
	originalRequest := c.Request
	c.Request = originalRequest.WithContext(ctx)
	defer func() { c.Request = originalRequest }()
	var closeOnce sync.Once
	closePeers := func() {
		closeOnce.Do(func() { cancel(); _ = clientConn.Close(); _ = targetConn.Close() })
	}
	stopClose := context.AfterFunc(ctx, closePeers)
	var workers sync.WaitGroup
	var plugins *requestplugin.Realtime
	// Even a panic in token counting, billing or a plugin cannot return the
	// pooled Gin context or capacity owner while a socket reader still runs.
	defer func() {
		stopClose()
		closePeers()
		workers.Wait()
		if plugins != nil {
			plugins.Close(info)
		}
	}()

	messages := make(chan realtimeSocketMessage)
	errors := make(chan error, 2)
	for _, peer := range []struct {
		conn   *websocket.Conn
		client bool
	}{{clientConn, true}, {targetConn, false}} {
		workers.Go(func() {
			defer peer.conn.Close()
			defer func() {
				if recovered := recover(); recovered != nil {
					select {
					case errors <- fmt.Errorf("panic in realtime socket reader: %v", recovered):
					default:
					}
					closePeers()
				}
			}()
			for {
				_, body, err := peer.conn.ReadMessage()
				if err != nil && peer.client {
					// A client close must interrupt upstream I/O immediately, even
					// while the request worker is inside billing or a reply hook.
					if !websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) && ctx.Err() == nil {
						select {
						case errors <- err:
						default:
						}
					}
					closePeers()
					return
				}
				// Upstream EOF is ordered behind frames already handed to the
				// request worker. It cannot close the downstream before that
				// worker settles and forwards a preceding response.done.
				select {
				case messages <- realtimeSocketMessage{body: body, fromClient: peer.client, closeErr: err}:
				case <-ctx.Done():
					return
				}
				if err != nil {
					return
				}
			}
		})
	}

	var clientWriteMu, targetWriteMu sync.Mutex
	writeClient := func(message []byte) error {
		clientWriteMu.Lock()
		defer clientWriteMu.Unlock()
		if err := clientConn.SetWriteDeadline(time.Now().Add(30 * time.Second)); err != nil {
			return err
		}
		if err := helper.WssString(c, clientConn, string(message)); err != nil {
			return err
		}
		service.RecordGatewayErrorResponse(c, message, 0)
		return nil
	}
	writeTarget := func(message []byte) error {
		targetWriteMu.Lock()
		defer targetWriteMu.Unlock()
		if err := targetConn.SetWriteDeadline(time.Now().Add(30 * time.Second)); err != nil {
			return err
		}
		return helper.WssString(c, targetConn, string(message))
	}
	plugins = requestplugin.NewRealtime(c, info, func(message []byte) {
		if err := writeClient(message); err != nil {
			select {
			case errors <- err:
			default:
			}
			closePeers()
		}
	}, func(message []byte) {
		if err := writeTarget(message); err != nil {
			select {
			case errors <- err:
			default:
			}
			closePeers()
		}
	})

	// Only this goroutine touches usage, RelayInfo session fields or plugins.
	// Reader shutdown can cancel/close sockets while billing/hooks are blocked,
	// but cannot perform a second charge or use Gin after this function exits.
	usage, localUsage, sumUsage := &dto.RealtimeUsage{}, &dto.RealtimeUsage{}, &dto.RealtimeUsage{}
	var terminalErr error
session:
	for {
		select {
		case incoming := <-messages:
			if incoming.closeErr != nil {
				if !websocket.IsCloseError(incoming.closeErr, websocket.CloseNormalClosure, websocket.CloseGoingAway) && ctx.Err() == nil {
					terminalErr = incoming.closeErr
				}
				break session
			}
			message := incoming.body
			event := &dto.RealtimeEvent{}
			if err := common.Unmarshal(message, event); err != nil {
				terminalErr = err
				break session
			}
			if incoming.fromClient {
				if plugins != nil {
					patched, dropped := plugins.ClientEvent(event.Type, message)
					if dropped {
						continue
					}
					if patched != nil {
						message, event = patched, &dto.RealtimeEvent{}
						if err := common.Unmarshal(message, event); err != nil {
							terminalErr = err
							break session
						}
					}
				}
				if event.Type == dto.RealtimeEventTypeSessionUpdate && event.Session != nil && event.Session.Tools != nil {
					info.RealtimeTools = event.Session.Tools
				}
				text, audio, err := service.CountTokenRealtime(info, *event, info.UpstreamModelName)
				if err != nil {
					terminalErr = err
					break session
				}
				localUsage.TotalTokens += text + audio
				localUsage.InputTokens += text + audio
				localUsage.InputTokenDetails.TextTokens += text
				localUsage.InputTokenDetails.AudioTokens += audio
				if err := writeTarget(message); err != nil {
					terminalErr = err
					break session
				}
				continue
			}
			info.SetFirstResponseTime()
			quota := 0
			if event.Type == dto.RealtimeEventTypeResponseDone && event.Response != nil {
				if reported := event.Response.Usage; reported != nil {
					usage.TotalTokens += reported.TotalTokens
					usage.InputTokens += reported.InputTokens
					usage.OutputTokens += reported.OutputTokens
					usage.InputTokenDetails.AudioTokens += reported.InputTokenDetails.AudioTokens
					usage.InputTokenDetails.CachedTokens += reported.InputTokenDetails.CachedTokens
					usage.InputTokenDetails.TextTokens += reported.InputTokenDetails.TextTokens
					usage.OutputTokenDetails.AudioTokens += reported.OutputTokenDetails.AudioTokens
					usage.OutputTokenDetails.TextTokens += reported.OutputTokenDetails.TextTokens
					var err error
					quota, err = preConsumeUsage(c, info, usage, sumUsage)
					// Transfer this response exactly once even if the charge returns
					// an error; final cleanup must not replay a partial debit.
					usage, localUsage = &dto.RealtimeUsage{}, &dto.RealtimeUsage{}
					if err != nil {
						terminalErr = err
						break session
					}
				} else {
					text, audio, err := service.CountTokenRealtime(info, *event, info.UpstreamModelName)
					if err != nil {
						terminalErr = err
						break session
					}
					localUsage.TotalTokens += text + audio
					info.IsFirstRequest = false
					localUsage.InputTokens += text + audio
					localUsage.InputTokenDetails.TextTokens += text
					localUsage.InputTokenDetails.AudioTokens += audio
					quota, err = preConsumeUsage(c, info, localUsage, sumUsage)
					localUsage = &dto.RealtimeUsage{}
					if err != nil {
						terminalErr = err
						break session
					}
				}
			} else if event.Type == dto.RealtimeEventTypeSessionUpdated || event.Type == dto.RealtimeEventTypeSessionCreated {
				if session := event.Session; session != nil {
					info.InputAudioFormat = common.GetStringIfEmpty(session.InputAudioFormat, info.InputAudioFormat)
					info.OutputAudioFormat = common.GetStringIfEmpty(session.OutputAudioFormat, info.OutputAudioFormat)
				}
			} else {
				text, audio, err := service.CountTokenRealtime(info, *event, info.UpstreamModelName)
				if err != nil {
					terminalErr = err
					break session
				}
				localUsage.TotalTokens += text + audio
				localUsage.OutputTokens += text + audio
				localUsage.OutputTokenDetails.TextTokens += text
				localUsage.OutputTokenDetails.AudioTokens += audio
			}
			clientMessage, err := service.SanitizeUpstreamErrorEvent(c, message, 0)
			if err != nil {
				terminalErr = err
				break session
			}
			if plugins != nil {
				var reported *dto.RealtimeUsage
				if event.Response != nil {
					reported = event.Response.Usage
				}
				plugins.ServerEvent(event.Type, clientMessage, reported, quota)
			} else if err = writeClient(clientMessage); err != nil {
				terminalErr = err
				break session
			}
		case terminalErr = <-errors:
			break session
		case <-ctx.Done():
			break session
		}
	}
	closePeers()
	workers.Wait()
	if terminalErr != nil {
		logger.LogError(c, common.LogText("realtime error: %s", terminalErr.Error()))
	}
	if usage.TotalTokens != 0 {
		_, _ = preConsumeUsage(c, info, usage, sumUsage)
	}
	if localUsage.TotalTokens != 0 {
		_, _ = preConsumeUsage(c, info, localUsage, sumUsage)
	}
	return nil, sumUsage
}

func preConsumeUsage(ctx *gin.Context, info *relaycommon.RelayInfo, usage *dto.RealtimeUsage, totalUsage *dto.RealtimeUsage) (int, error) {
	if usage == nil || totalUsage == nil {
		return 0, fmt.Errorf("invalid usage pointer")
	}
	totalUsage.TotalTokens += usage.TotalTokens
	totalUsage.InputTokens += usage.InputTokens
	totalUsage.OutputTokens += usage.OutputTokens
	totalUsage.InputTokenDetails.CachedTokens += usage.InputTokenDetails.CachedTokens
	totalUsage.InputTokenDetails.TextTokens += usage.InputTokenDetails.TextTokens
	totalUsage.InputTokenDetails.AudioTokens += usage.InputTokenDetails.AudioTokens
	totalUsage.OutputTokenDetails.TextTokens += usage.OutputTokenDetails.TextTokens
	totalUsage.OutputTokenDetails.AudioTokens += usage.OutputTokenDetails.AudioTokens
	return service.PreWssConsumeQuota(ctx, info, usage)
}
