package openai

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/tokenkit"
)

// 客户端输入归属于下一次对话响应。带外响应不消费其它响应的输入或输出。
type realtimeResponses struct {
	input        *dto.RealtimeUsage
	model        string
	instructions int
	serial       uint64
	pending      []*realtimeRequest
	unbound      map[string]*realtimeBinding
	unmeasured   bool
	deferred     []*dto.RealtimeUsage
	open         map[string]*dto.RealtimeUsage
	done         map[string]bool
}

type realtimeBinding struct {
	through         uint64
	outside, scoped bool
	metadata        map[string]string
	usage           *dto.RealtimeUsage
	override        *string
	complete        bool
}

type realtimeRequest struct {
	metadata     map[string]string
	serial       uint64
	outside      bool
	instructions int
	input        dto.RealtimeUsage
}

// 只保留配置的估算量。每次 create 冻结当时生效的指令，显式空串也覆盖默认值。
func (m *realtimeResponses) client(data []byte, kind string, text, audio int) error {
	switch kind {
	case dto.RealtimeEventTypeSessionUpdate, dto.RealtimeEventTypeResponseCreate:
		var event struct {
			Session struct {
				Instructions *string `json:"instructions"`
			} `json:"session"`
			Response struct {
				Conversation string            `json:"conversation"`
				Metadata     map[string]string `json:"metadata"`
				Instructions *string           `json:"instructions"`
			} `json:"response"`
		}
		if err := common.Unmarshal(data, &event); err != nil {
			return err
		}
		if kind == dto.RealtimeEventTypeSessionUpdate {
			if event.Session.Instructions != nil {
				m.instructions = text
			}
			return nil
		}
		req := &realtimeRequest{metadata: event.Response.Metadata, outside: event.Response.Conversation == "none", instructions: m.instructions}
		if event.Response.Instructions != nil {
			req.instructions = tokenkit.Count(m.model, *event.Response.Instructions)
		}
		if !req.outside {
			req.input = *m.input
			*m.input = dto.RealtimeUsage{}
		}
		m.serial++
		req.serial = m.serial
		m.pending = append(m.pending, req)
	case dto.RealtimeEventTypeConversationCreate, dto.RealtimeEventInputAudioBufferAppend:
		m.input.TotalTokens += text + audio
		m.input.InputTokens += text + audio
		m.input.InputTokenDetails.TextTokens += text
		m.input.InputTokenDetails.AudioTokens += audio
	}
	return nil
}

// 只在候选唯一或估算完全等价时分配输入。响应的输出始终独立按 ID 保存。
func (m *realtimeResponses) bind(b *realtimeBinding) bool {
	return m.bindInput(b, false)
}

// 终局前保留可由后续 metadata 认领的身份，终局只取等价估算，不再消耗候选。
func (m *realtimeResponses) bindInput(b *realtimeBinding, final bool) bool {
	var match *realtimeRequest
	for _, req := range m.pending {
		if req.serial > b.through {
			break
		}
		if b.scoped && b.outside != req.outside || len(b.metadata) > 0 && !maps.Equal(b.metadata, req.metadata) {
			continue
		}
		if match != nil && (req.input != match.input || req.instructions != match.instructions || req.outside != match.outside ||
			!final && !maps.Equal(req.metadata, match.metadata)) {
			return false
		}
		match = req
	}
	if match == nil {
		return false
	}
	if !final {
		m.pending = slices.DeleteFunc(m.pending, func(r *realtimeRequest) bool { return r == match })
	}
	m.addInput(b.usage, match.input, match.instructions, b.override)
	return true
}

func (m *realtimeResponses) addInput(row *dto.RealtimeUsage, input dto.RealtimeUsage, instructions int, override *string) {
	if override != nil {
		instructions = tokenkit.Count(m.model, *override)
	}
	input.InputTokens += instructions
	input.InputTokenDetails.TextTokens += instructions
	input.TotalTokens += instructions
	accumulateRealtimeUsage(&input, row)
}

// 后到的 metadata 可以解除其它响应的歧义。未取得权威用量的已交付输出留到最终结算。
func (m *realtimeResponses) resolveInputs() {
	for {
		before := len(m.unbound)
		for id, b := range m.unbound {
			if m.bind(b) {
				delete(m.unbound, id)
			}
		}
		if len(m.unbound) == before {
			break
		}
	}
	if len(m.unbound) == 0 || len(m.unbound) != len(m.pending) {
		return
	}
	for _, b := range m.unbound {
		if !b.complete {
			return
		}
	}
	for _, b := range m.unbound {
		if b.usage.OutputTokens != 0 && !m.bindInput(b, true) {
			m.unmeasured = true
		}
	}
	m.pending = nil
	clear(m.unbound)
}

func (m *realtimeResponses) response(data []byte, kind string) (*dto.RealtimeUsage, bool, error) {
	if !strings.HasPrefix(kind, "response.") || kind != "response.created" && kind != "response.done" && !strings.HasSuffix(kind, ".delta") {
		return m.input, false, nil
	}
	var event struct {
		ID       string `json:"response_id"`
		Response struct {
			ID           string             `json:"id"`
			Instructions *string            `json:"instructions"`
			Conversation json.RawMessage    `json:"conversation_id"`
			Metadata     map[string]string  `json:"metadata"`
			Output       []json.RawMessage  `json:"output"`
			Usage        *dto.RealtimeUsage `json:"usage"`
		} `json:"response"`
	}
	if err := common.Unmarshal(data, &event); err != nil {
		return nil, false, err
	}
	id := event.ID
	if id == "" {
		id = event.Response.ID
	}
	if event.Response.ID != "" && event.Response.ID != id {
		return nil, false, errors.New("conflicting realtime response ids")
	}
	if id != "" && m.done[id] {
		if kind == "response.done" {
			return &dto.RealtimeUsage{}, true, nil
		}
		return nil, false, errors.New("output after realtime response completed")
	}
	if id == "" && len(m.open) > 0 {
		if len(m.open) != 1 || m.open[""] == nil {
			return nil, false, errors.New("ambiguous realtime output without response id")
		}
	}
	if id != "" && m.open[""] != nil {
		return nil, false, errors.New("unidentified realtime output before named response")
	}
	row := m.open[id]
	if row == nil {
		row = &dto.RealtimeUsage{}
		outside := string(event.Response.Conversation) == "null"
		b := &realtimeBinding{usage: row, override: event.Response.Instructions, metadata: event.Response.Metadata, through: m.serial, outside: outside, scoped: len(event.Response.Conversation) > 0}
		// 用创建序号限定候选范围，不为每条并行响应复制全部请求。
		if !slices.ContainsFunc(m.pending, func(req *realtimeRequest) bool { return !b.scoped || req.outside == outside }) {
			var input dto.RealtimeUsage
			if !outside && (len(event.Response.Conversation) > 0 || len(m.open) == 0) {
				input = *m.input
				*m.input = dto.RealtimeUsage{}
			}
			m.addInput(row, input, m.instructions, b.override)
		} else if !m.bind(b) {
			if m.unbound == nil {
				m.unbound = map[string]*realtimeBinding{}
			}
			m.unbound[id] = b
		}
		m.open[id] = row
		if kind != "response.done" {
			m.resolveInputs()
		}
	} else if b := m.unbound[id]; b != nil {
		if event.Response.Instructions != nil {
			b.override = event.Response.Instructions
		}
		if len(event.Response.Metadata) > 0 {
			b.metadata = event.Response.Metadata
		}
		if len(event.Response.Conversation) > 0 {
			b.scoped = true
			b.outside = string(event.Response.Conversation) == "null"
		}
		if m.bind(b) {
			delete(m.unbound, id)
		}
	}
	if kind == "response.done" {
		delete(m.open, id)
		if event.Response.Usage == nil && row.OutputTokens == 0 && len(event.Response.Output) > 0 {
			return nil, false, errors.New("realtime output without usage or measured deltas")
		}
		if id != "" {
			m.done[id] = true
		}
		if b := m.unbound[id]; b != nil {
			b.complete = true
			if event.Response.Usage != nil {
				b.usage = &dto.RealtimeUsage{}
			} else if row.OutputTokens > 0 {
				// 未归属的估算不参与逐次扣费；若后续消歧，关停时只汇总一次。
				m.deferred = append(m.deferred, row)
				row = &dto.RealtimeUsage{}
			}
		}
		m.resolveInputs()
	}
	return row, false, nil
}
