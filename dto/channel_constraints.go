package dto

type ChannelPinSource string

const (
	PinSourceToken      ChannelPinSource = "token"       // Rank 0, highest
	PinSourceOriginTask ChannelPinSource = "origin_task" // Rank 10
)

const (
	PinRankToken      = 0
	PinRankOriginTask = 10
)

type PinRetryMode int

const (
	PinRetrySameChannel PinRetryMode = iota
	PinRetrySingleAttempt
)

func (m PinRetryMode) Stricter(other PinRetryMode) PinRetryMode {
	if m == PinRetrySingleAttempt || other == PinRetrySingleAttempt {
		return PinRetrySingleAttempt
	}
	return PinRetrySameChannel
}

type ChannelPin struct {
	ChannelId int
	Source    ChannelPinSource
	Rank      int
	RetryMode PinRetryMode
}

type ChannelFilterKind string

const (
	FilterRequestPath        ChannelFilterKind = "request_path"
	FilterTaskPluginEndpoint ChannelFilterKind = "task_plugin_endpoint"
	FilterTaskPluginIdentity ChannelFilterKind = "task_plugin_identity"
	FilterResponsesWebSocket ChannelFilterKind = "responses_websocket"
	// APIDUO:exclude-channels:BEGIN
	// FilterExcludeChannels drops channels already tried. Selection is by
	// priority and weight and cannot otherwise say "not that one again", which
	// is what a task needs after a rate-limited attempt.
	FilterExcludeChannels ChannelFilterKind = "exclude_channels"
	// APIDUO:exclude-channels:END
	// APIDUO:sync-bridge:BEGIN
	// FilterChannelTypes restricts selection to a set of channel types.
	//
	// A sync bridge serves the synchronous Images path through the task
	// pipeline. Its retries must stay on channels that have a task adaptor:
	// a synchronous channel selected on the retry has none, and the image body
	// would be handed to whatever plugin claims that channel type.
	FilterChannelTypes ChannelFilterKind = "channel_type"
	// APIDUO:sync-bridge:END
	// APIDUO:image-step-support:BEGIN
	// FilterImageStepSupport narrows selection to channels that can execute one
	// image enhance step. Every synchronous channel qualifies; an advanced-async
	// channel qualifies only with a built-in upstream driver, because a step
	// never passes through the route-level sync bridge.
	//
	// Filtering before selection is the point: a pool that mixes capable and
	// incapable channels used to be sampled first and validated second, so an
	// incompatible channel with higher priority could win and fail after the
	// base image had already been generated and billed.
	FilterImageStepSupport ChannelFilterKind = "image_step_support"
	// APIDUO:image-step-support:END
)

type ChannelFilter struct {
	Kind                   ChannelFilterKind
	RequestPath            string
	TaskPluginKey          string
	TaskPluginKeys         []string
	TaskPluginChannelTypes []int
	// TaskPluginRelayOnly excludes endpoint candidates after an ordinary relay
	// channel wins selection, so retries keep using the same protocol handler.
	TaskPluginRelayOnly bool
	// APIDUO:exclude-channels:BEGIN
	ExcludeChannelIDs []int
	// APIDUO:exclude-channels:END
	// APIDUO:sync-bridge:BEGIN
	ChannelTypes []int
	// APIDUO:sync-bridge:END
}

type ChannelConstraints struct {
	Pins    []ChannelPin
	Filters []ChannelFilter
}

func (cc *ChannelConstraints) AddPin(p ChannelPin) {
	if cc == nil {
		return
	}
	cc.Pins = append(cc.Pins, p)
}

func (cc *ChannelConstraints) AddFilter(f ChannelFilter) {
	if cc == nil {
		return
	}
	cc.Filters = append(cc.Filters, f)
}

// ResolvedPin returns the winning pin after priority resolution.
// Lowest Rank wins. Pins that name the same channel are merged (stricter RetryMode).
// overridden lists pins that lost to a different channel (for warn logging).
func (cc *ChannelConstraints) ResolvedPin() (ChannelPin, bool, []ChannelPin) {
	if cc == nil || len(cc.Pins) == 0 {
		return ChannelPin{}, false, nil
	}

	merged := make(map[int]ChannelPin, len(cc.Pins))
	order := make([]int, 0, len(cc.Pins))
	for _, pin := range cc.Pins {
		existing, seen := merged[pin.ChannelId]
		if !seen {
			merged[pin.ChannelId] = pin
			order = append(order, pin.ChannelId)
			continue
		}
		existing.RetryMode = existing.RetryMode.Stricter(pin.RetryMode)
		if pin.Rank < existing.Rank {
			existing.Rank = pin.Rank
			existing.Source = pin.Source
		}
		merged[pin.ChannelId] = existing
	}

	winner := merged[order[0]]
	for _, channelID := range order[1:] {
		candidate := merged[channelID]
		if candidate.Rank < winner.Rank {
			winner = candidate
		}
	}

	var overridden []ChannelPin
	for _, channelID := range order {
		candidate := merged[channelID]
		if candidate.ChannelId != winner.ChannelId {
			overridden = append(overridden, candidate)
		}
	}
	return winner, true, overridden
}

func (cc *ChannelConstraints) SuppressesRetry() bool {
	pin, found, _ := cc.ResolvedPin()
	return found && pin.RetryMode == PinRetrySingleAttempt
}
