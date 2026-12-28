package trace

import (
	"cmp"
	"container/list"
	"strings"
	"sync"
)

type observationCache struct {
	mu           sync.Mutex
	order        list.List
	items        map[string]*list.Element
	bytes, limit int
}

type observationEntry struct {
	key              string
	obs              Observation
	hasMeta, hasBody bool
	size             int
}

func newObservationCache(limit int) *observationCache {
	return &observationCache{limit: limit, items: make(map[string]*list.Element)}
}

func observationKey(traceID, requestID string) string {
	if requestID == "" {
		return ""
	}
	return strings.ToLower(traceID) + "\x00" + requestID
}

func (obs *Observation) metaSize(key string) int {
	return 512 + len(key) + len(obs.ObservationID) + len(obs.TraceID) + len(obs.Name) +
		len(obs.Type) + len(obs.Level) + len(obs.StatusMessage) + len(obs.StartTime) +
		len(obs.EndTime) + len(obs.Model) + len(obs.Environment) + len(obs.Release) +
		len(obs.ContentFlag) + len(obs.RequestID) + len(obs.ChannelID) + len(obs.Group) +
		len(obs.TokenName) + len(obs.Format)
}

func (c *observationCache) remove(el *list.Element) {
	entry := c.order.Remove(el).(*observationEntry)
	delete(c.items, entry.key)
	c.bytes -= entry.size
}

func (c *observationCache) getFull(key string) *Observation {
	return c.get(key, true, true)
}

func (c *observationCache) getMeta(key string) *Observation {
	return c.get(key, true, false)
}

func (c *observationCache) getBody(key string) *Observation {
	return c.get(key, false, true)
}

func (c *observationCache) get(key string, meta, body bool) *Observation {
	if key == "" || c.limit <= 0 {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	el := c.items[key]
	if el == nil {
		return nil
	}
	entry := el.Value.(*observationEntry)
	if (meta && !entry.hasMeta) || (body && !entry.hasBody) {
		return nil
	}
	c.order.MoveToFront(el)
	return entry.view(body)
}

func (entry *observationEntry) view(body bool) *Observation {
	obs := entry.obs
	if !body {
		obs.Input, obs.Output = "", ""
	}
	return &obs
}

func (c *observationCache) putFull(key string, obs *Observation) *Observation {
	return c.put(key, obs, true, true)
}

func (c *observationCache) putMeta(key string, obs *Observation) *Observation {
	return c.put(key, obs, true, false)
}

func (c *observationCache) putBody(key string, obs *Observation) *Observation {
	return c.put(key, obs, false, true)
}

// Return the same merged view on a partial miss as on the next hit.
func (c *observationCache) put(key string, incoming *Observation, meta, body bool) *Observation {
	if key == "" || c.limit <= 0 {
		return incoming
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	el := c.items[key]
	obs := *incoming
	hasMeta, hasBody := meta, body
	if !body {
		obs.Input, obs.Output = "", ""
	}
	if el != nil {
		oldID := el.Value.(*observationEntry).obs.ObservationID
		if oldID != "" && obs.ObservationID != "" && oldID != obs.ObservationID {
			c.remove(el)
			el = nil
		}
	}
	if el != nil {
		old := el.Value.(*observationEntry)
		if !body && old.hasBody {
			obs.Input, obs.Output = old.obs.Input, old.obs.Output
			hasBody = true
		} else if !meta && old.hasMeta {
			in, out := obs.Input, obs.Output
			obs = old.obs
			obs.Input, obs.Output = in, out
			hasMeta = true
		}
		obs.ObservationID = cmp.Or(incoming.ObservationID, old.obs.ObservationID)
		// A late fragment must not restore content suppressed for this span.
		if old.obs.ContentFlag == "stripped" || incoming.ContentFlag == "stripped" {
			obs.ContentFlag = "stripped"
		}
	}
	switch obs.ContentFlag {
	case "sampled":
		obs.ContentSampled = true
	case "stripped":
		obs.ContentSampled = false
		obs.Input, obs.Output = "", ""
	default:
		obs.ContentSampled = obs.ContentSampled || (hasBody && (obs.Input != "" || obs.Output != ""))
	}

	metaSize := obs.metaSize(key)
	size := metaSize + len(obs.Input) + len(obs.Output)
	if size > c.limit {
		if !meta || metaSize > c.limit {
			if obs.ContentFlag == "stripped" {
				if el != nil {
					c.remove(el)
				}
				return &obs
			}
			return incoming
		}
		obs.Input, obs.Output = "", ""
		size, hasBody = metaSize, false
	}
	entry := &observationEntry{key: key, obs: obs, hasMeta: hasMeta, hasBody: hasBody, size: size}
	if el != nil {
		c.bytes -= el.Value.(*observationEntry).size
		el.Value = entry
		c.order.MoveToFront(el)
	} else {
		c.items[key] = c.order.PushFront(entry)
	}
	c.bytes += size
	for c.bytes > c.limit {
		c.remove(c.order.Back())
	}
	if meta && body && obs.ContentFlag != "stripped" {
		return incoming
	}
	return entry.view(body)
}
