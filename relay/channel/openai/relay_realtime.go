package openai

import (
	"fmt"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	// APIDUO:ws-usage:BEGIN
	"github.com/QuantumNous/new-api/pkg/wsmanager"
	// APIDUO:ws-usage:END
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
	// APIDUO:ws-lifecycle:BEGIN
	var readers sync.WaitGroup
	var eventMu sync.Mutex
	var chargeFailed bool
	readers.Add(2)
	reportError := func(err error) {
		select {
		case errChan <- err:
		default:
		}
	}
	// APIDUO:ws-lifecycle:END

	usage := &dto.RealtimeUsage{}
	localUsage := &dto.RealtimeUsage{}
	// APIDUO:ws-responses:BEGIN
	meter := realtimeResponses{input: localUsage, model: info.UpstreamModelName, open: make(map[string]*dto.RealtimeUsage), done: make(map[string]bool)}
	// APIDUO:ws-responses:END
	sumUsage := &dto.RealtimeUsage{}

	// The request plugins answer the client and cancel upstream responses
	// from either reader, so each socket takes one writer at a time.
	var clientWriteMu, targetWriteMu sync.Mutex
	writeClient := func(message []byte) error {
		clientWriteMu.Lock()
		defer clientWriteMu.Unlock()
		return helper.WssString(c, clientConn, string(message))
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
		// APIDUO:ws-lifecycle:BEGIN
		defer readers.Done()
		locked := false
		defer func() {
			if locked {
				eventMu.Unlock()
			}
		}()
		// APIDUO:ws-lifecycle:END
		defer func() {
			if r := recover(); r != nil {
				// APIDUO:ws-lifecycle:BEGIN
				reportError(fmt.Errorf("panic in client reader: %v", r))
				// APIDUO:ws-lifecycle:END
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
						// APIDUO:ws-lifecycle:BEGIN
						reportError(fmt.Errorf("error reading from client: %v", err))
						// APIDUO:ws-lifecycle:END
					}
					close(clientClosed)
					return
				}

				realtimeEvent := &dto.RealtimeEvent{}
				err = common.Unmarshal(message, realtimeEvent)
				if err != nil {
					// APIDUO:ws-lifecycle:BEGIN
					reportError(fmt.Errorf("error unmarshalling message: %v", err))
					// APIDUO:ws-lifecycle:END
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
							// APIDUO:ws-lifecycle:BEGIN
							reportError(fmt.Errorf("error unmarshalling message: %v", err))
							// APIDUO:ws-lifecycle:END
							return
						}
					}
				}

				// APIDUO:ws-lifecycle:BEGIN
				eventMu.Lock()
				locked = true
				// APIDUO:ws-lifecycle:END
				if realtimeEvent.Type == dto.RealtimeEventTypeSessionUpdate {
					if realtimeEvent.Session != nil {
						if realtimeEvent.Session.Tools != nil {
							info.RealtimeTools = realtimeEvent.Session.Tools
						}
					}
				}

				textToken, audioToken, err := service.CountTokenRealtime(info, *realtimeEvent, info.UpstreamModelName)
				if err != nil {
					// APIDUO:ws-lifecycle:BEGIN
					reportError(fmt.Errorf("error counting text token: %v", err))
					// APIDUO:ws-lifecycle:END
					return
				}
				logger.LogInfo(c, common.LogText("type: %s, textToken: %d, audioToken: %d", realtimeEvent.Type, textToken, audioToken))
				// APIDUO:realtime-input:BEGIN
				if err := meter.client(message, realtimeEvent.Type, textToken, audioToken); err != nil {
					reportError(err)
					return
				}
				// APIDUO:realtime-input:END
				// APIDUO:ws-lifecycle:BEGIN
				locked = false
				eventMu.Unlock()
				// APIDUO:ws-lifecycle:END
				err = writeTarget(message)
				if err != nil {
					// APIDUO:ws-lifecycle:BEGIN
					reportError(fmt.Errorf("error writing to target: %v", err))
					// APIDUO:ws-lifecycle:END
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
		// APIDUO:ws-lifecycle:BEGIN
		defer readers.Done()
		locked := false
		defer func() {
			if locked {
				eventMu.Unlock()
			}
		}()
		// APIDUO:ws-lifecycle:END
		defer func() {
			if r := recover(); r != nil {
				// APIDUO:ws-lifecycle:BEGIN
				reportError(fmt.Errorf("panic in target reader: %v", r))
				// APIDUO:ws-lifecycle:END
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
						// APIDUO:ws-lifecycle:BEGIN
						reportError(fmt.Errorf("error reading from target: %v", err))
						// APIDUO:ws-lifecycle:END
					}
					close(targetClosed)
					return
				}
				// APIDUO:ws-lifecycle:BEGIN
				eventMu.Lock()
				locked = true
				// APIDUO:ws-lifecycle:END
				info.SetFirstResponseTime()
				realtimeEvent := &dto.RealtimeEvent{}
				err = common.Unmarshal(message, realtimeEvent)
				if err != nil {
					// APIDUO:ws-lifecycle:BEGIN
					reportError(fmt.Errorf("error unmarshalling message: %v", err))
					// APIDUO:ws-lifecycle:END
					return
				}

				// quota is what a response.done was charged.
				// APIDUO:ws-responses:BEGIN
				localUsage, duplicate, meterErr := meter.response(message, realtimeEvent.Type)
				if meterErr != nil {
					if ws := wsmanager.FromContext(c.Request.Context()); ws != nil {
						id := c.GetString(common.RequestIdKey)
						ws.Attempt(id, "ambiguous_response", 0)
						ws.Uncertain(id)
					}
					reportError(meterErr)
					return
				}
				// APIDUO:ws-responses:END
				quota := 0
				// APIDUO:ws-responses:BEGIN
				if realtimeEvent.Type == dto.RealtimeEventTypeResponseDone && !duplicate {
					var realtimeUsage *dto.RealtimeUsage
					if realtimeEvent.Response != nil {
						realtimeUsage = realtimeEvent.Response.Usage
					}
					// APIDUO:ws-responses:END
					// APIDUO:ws-usage:BEGIN
					if realtimeUsage != nil {
						// APIDUO:ws-usage:END
						usage.TotalTokens += realtimeUsage.TotalTokens
						usage.InputTokens += realtimeUsage.InputTokens
						usage.OutputTokens += realtimeUsage.OutputTokens
						usage.InputTokenDetails.AudioTokens += realtimeUsage.InputTokenDetails.AudioTokens
						usage.InputTokenDetails.CachedTokens += realtimeUsage.InputTokenDetails.CachedTokens
						usage.InputTokenDetails.TextTokens += realtimeUsage.InputTokenDetails.TextTokens
						usage.OutputTokenDetails.AudioTokens += realtimeUsage.OutputTokenDetails.AudioTokens
						usage.OutputTokenDetails.TextTokens += realtimeUsage.OutputTokenDetails.TextTokens
						quota, err = preConsumeUsage(c, info, usage, sumUsage)
						if err != nil {
							// APIDUO:ws-lifecycle:BEGIN
							chargeFailed = true
							reportError(fmt.Errorf("error consume usage: %v", err))
							// APIDUO:ws-lifecycle:END
							return
						}
						// 本次计费完成，清除
						usage = &dto.RealtimeUsage{}

						localUsage = &dto.RealtimeUsage{}
						// APIDUO:billing-recovery:BEGIN
					} else if localUsage.OutputTokens > 0 {
						textToken, audioToken, err := service.CountTokenRealtime(info, *realtimeEvent, info.UpstreamModelName)
						// APIDUO:billing-recovery:END
						if err != nil {
							// APIDUO:ws-lifecycle:BEGIN
							reportError(fmt.Errorf("error counting text token: %v", err))
							// APIDUO:ws-lifecycle:END
							return
						}
						logger.LogInfo(c, common.LogText("type: %s, textToken: %d, audioToken: %d", realtimeEvent.Type, textToken, audioToken))
						localUsage.TotalTokens += textToken + audioToken
						info.IsFirstRequest = false
						localUsage.InputTokens += textToken + audioToken
						localUsage.InputTokenDetails.TextTokens += textToken
						localUsage.InputTokenDetails.AudioTokens += audioToken
						quota, err = preConsumeUsage(c, info, localUsage, sumUsage)
						if err != nil {
							// APIDUO:ws-lifecycle:BEGIN
							chargeFailed = true
							reportError(fmt.Errorf("error consume usage: %v", err))
							// APIDUO:ws-lifecycle:END
							return
						}
						// 本次计费完成，清除
						localUsage = &dto.RealtimeUsage{}
						// print now usage
					}
					logger.LogInfo(c, common.LogText("realtime streaming sumUsage: %v", sumUsage))
					logger.LogInfo(c, common.LogText("realtime streaming localUsage: %v", localUsage))
					logger.LogInfo(c, common.LogText("realtime streaming localUsage: %v", localUsage))

					// APIDUO:realtime-input:BEGIN
				} else if realtimeEvent.Type == dto.RealtimeEventConversationItemCreated {
					// 消息已在客户端 create 计入对话输入，服务端回显不再计入输出。
				} else if realtimeEvent.Type == dto.RealtimeEventTypeSessionUpdated || realtimeEvent.Type == dto.RealtimeEventTypeSessionCreated {
					// APIDUO:realtime-input:END
					realtimeSession := realtimeEvent.Session
					if realtimeSession != nil {
						// update audio format
						info.InputAudioFormat = common.GetStringIfEmpty(realtimeSession.InputAudioFormat, info.InputAudioFormat)
						info.OutputAudioFormat = common.GetStringIfEmpty(realtimeSession.OutputAudioFormat, info.OutputAudioFormat)
					}
				} else {
					textToken, audioToken, err := service.CountTokenRealtime(info, *realtimeEvent, info.UpstreamModelName)
					if err != nil {
						// APIDUO:ws-lifecycle:BEGIN
						if session := wsmanager.FromContext(c.Request.Context()); session != nil {
							id := c.GetString(common.RequestIdKey)
							session.Attempt(id, "unmeasurable_output", 0)
							session.Uncertain(id)
						}
						reportError(fmt.Errorf("error counting text token: %v", err))
						// APIDUO:ws-lifecycle:END
						return
					}
					logger.LogInfo(c, common.LogText("type: %s, textToken: %d, audioToken: %d", realtimeEvent.Type, textToken, audioToken))
					localUsage.TotalTokens += textToken + audioToken
					localUsage.OutputTokens += textToken + audioToken
					localUsage.OutputTokenDetails.TextTokens += textToken
					localUsage.OutputTokenDetails.AudioTokens += audioToken
				}

				// APIDUO:ws-lifecycle:BEGIN
				locked = false
				eventMu.Unlock()
				// APIDUO:ws-lifecycle:END
				if plugins != nil {
					var responseUsage *dto.RealtimeUsage
					if realtimeEvent.Response != nil {
						responseUsage = realtimeEvent.Response.Usage
					}
					plugins.ServerEvent(realtimeEvent.Type, message, responseUsage, quota)
				} else if err = writeClient(message); err != nil {
					// APIDUO:ws-lifecycle:BEGIN
					reportError(fmt.Errorf("error writing to client: %v", err))
					// APIDUO:ws-lifecycle:END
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

	// APIDUO:ws-lifecycle:BEGIN
	// 任一端先断开时，另一端仍可能正在处理最后一次 response.done。
	_ = clientConn.Close()
	_ = targetConn.Close()
	readers.Wait()
	// APIDUO:ws-lifecycle:END
	// APIDUO:ws-lifecycle:BEGIN
	if !chargeFailed && usage.TotalTokens != 0 {
		// APIDUO:ws-lifecycle:END
		_, _ = preConsumeUsage(c, info, usage, sumUsage)
	}

	// APIDUO:ws-lifecycle:BEGIN
	// 尚未完成的响应在断开时只参加最终差额结算，不再发起新的逐次预扣。
	// APIDUO:billing-recovery:BEGIN
	for _, b := range meter.unbound {
		if b.usage.OutputTokens > 0 && !meter.bindInput(b, true) {
			meter.unmeasured = true
		}
	}
	if meter.unmeasured {
		if ws := wsmanager.FromContext(c.Request.Context()); ws != nil {
			id := c.GetString(common.RequestIdKey)
			ws.Attempt(id, "ambiguous_response", 0)
			ws.Uncertain(id)
		}
	} else {
		for _, pending := range meter.deferred {
			accumulateRealtimeUsage(pending, sumUsage)
		}
	}
	// APIDUO:billing-recovery:END
	for _, pending := range meter.open {
		if pending.OutputTokens > 0 {
			accumulateRealtimeUsage(pending, sumUsage)
		}
	}
	// APIDUO:ws-lifecycle:END

	// check usage total tokens, if 0, use local usage

	return nil, sumUsage
}

func preConsumeUsage(ctx *gin.Context, info *relaycommon.RelayInfo, usage *dto.RealtimeUsage, totalUsage *dto.RealtimeUsage) (int, error) {
	if usage == nil || totalUsage == nil {
		return 0, fmt.Errorf("invalid usage pointer")
	}

	// APIDUO:ws-lifecycle:BEGIN
	if usage.TotalTokens == 0 && usage.InputTokens == 0 && usage.OutputTokens == 0 {
		return 0, nil
	}
	accumulateRealtimeUsage(usage, totalUsage)
	return service.PreWssConsumeQuota(ctx, info, usage)
}

func accumulateRealtimeUsage(usage, totalUsage *dto.RealtimeUsage) {
	// 上游已经返回的用量先纳入总计。未发起的扣款由最终差额结算接手。
	if usage.TotalTokens == 0 && (usage.InputTokens > 0 || usage.OutputTokens > 0) {
		usage.TotalTokens = usage.InputTokens + usage.OutputTokens
	}
	// APIDUO:ws-lifecycle:END
	totalUsage.TotalTokens += usage.TotalTokens
	totalUsage.InputTokens += usage.InputTokens
	totalUsage.OutputTokens += usage.OutputTokens
	totalUsage.InputTokenDetails.CachedTokens += usage.InputTokenDetails.CachedTokens
	totalUsage.InputTokenDetails.TextTokens += usage.InputTokenDetails.TextTokens
	totalUsage.InputTokenDetails.AudioTokens += usage.InputTokenDetails.AudioTokens
	totalUsage.OutputTokenDetails.TextTokens += usage.OutputTokenDetails.TextTokens
	totalUsage.OutputTokenDetails.AudioTokens += usage.OutputTokenDetails.AudioTokens
	// APIDUO:ws-lifecycle:BEGIN
	// APIDUO:ws-lifecycle:END
}
