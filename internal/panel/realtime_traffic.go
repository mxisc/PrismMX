package panel

import (
	"sync"
	"time"
)

const (
	fastHeartbeatIntervalSeconds = 3
	fastHeartbeatLeaseSeconds    = 30
	realtimeTrafficStaleMin      = 35 * time.Second
)

type userTrafficRateKey struct {
	nodeID   int64
	username string
}

type userTrafficRateSample struct {
	prevRX    int64
	prevTX    int64
	prevAt    time.Time
	rxBps     float64
	txBps     float64
	updatedAt time.Time
}

type realtimeTrafficEvent struct {
	Type        string           `json:"type"`
	NodeID      int64            `json:"node_id,omitempty"`
	Items       []map[string]any `json:"items"`
	SampledAtMS int64            `json:"sampled_at_ms"`
}

type realtimeTrafficSubscriber struct {
	id      uint64
	nodeIDs map[int64]bool
	ch      chan realtimeTrafficEvent
}

// realtimeTrafficHub computes per-user realtime transfer rates from consecutive agent
// heartbeats using the real elapsed interval, tracks active SSE viewers to issue temporary
// in-memory fast-heartbeat leases, and fans out live updates to browser subscribers.
type realtimeTrafficHub struct {
	mu             sync.RWMutex
	samples        map[userTrafficRateKey]userTrafficRateSample
	nextSubID      uint64
	subscribers    map[uint64]*realtimeTrafficSubscriber
	watchAllCount  int
	nodeWatchCount map[int64]int
}

func newRealtimeTrafficHub() *realtimeTrafficHub {
	return &realtimeTrafficHub{
		samples:        make(map[userTrafficRateKey]userTrafficRateSample),
		subscribers:    make(map[uint64]*realtimeTrafficSubscriber),
		nodeWatchCount: make(map[int64]int),
	}
}

func (h *realtimeTrafficHub) recordHeartbeat(nodeID int64, userTraffic map[string]any, now time.Time) {
	if h == nil || nodeID < 1 {
		return
	}
	seen := make(map[string]bool, len(userTraffic))

	h.mu.Lock()
	defer h.mu.Unlock()

	for username, raw := range userTraffic {
		stats, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		seen[username] = true
		rx := maxInt64(int64Value(stats["rx"]), 0)
		tx := maxInt64(int64Value(stats["tx"]), 0)
		key := userTrafficRateKey{nodeID: nodeID, username: username}
		prev, hasPrev := h.samples[key]

		next := userTrafficRateSample{
			prevRX:    rx,
			prevTX:    tx,
			prevAt:    now,
			updatedAt: now,
		}
		if hasPrev && !prev.prevAt.IsZero() {
			elapsed := now.Sub(prev.prevAt).Seconds()
			if elapsed >= 0.25 && elapsed <= 180 {
				if rx >= prev.prevRX && tx >= prev.prevTX {
					next.rxBps = float64(rx-prev.prevRX) / elapsed
					next.txBps = float64(tx-prev.prevTX) / elapsed
				} else {
					// Counter reset (e.g., periodic traffic sync clear or service restart):
					// preserve the previous rate for this single sample instead of flashing 0.
					next.rxBps = prev.rxBps
					next.txBps = prev.txBps
				}
			}
		}
		h.samples[key] = next
	}

	for key, sample := range h.samples {
		if key.nodeID != nodeID || seen[key.username] {
			continue
		}
		if now.Sub(sample.updatedAt) > 60*time.Second {
			delete(h.samples, key)
		}
	}
}

func (h *realtimeTrafficHub) rateFor(nodeID int64, username string, staleAfter time.Duration) (float64, float64, int64, bool) {
	if h == nil || nodeID < 1 || username == "" {
		return 0, 0, 0, false
	}
	if staleAfter < realtimeTrafficStaleMin {
		staleAfter = realtimeTrafficStaleMin
	}
	h.mu.RLock()
	sample, ok := h.samples[userTrafficRateKey{nodeID: nodeID, username: username}]
	h.mu.RUnlock()
	if !ok {
		return 0, 0, 0, false
	}
	if time.Since(sample.updatedAt) > staleAfter {
		return 0, 0, sample.updatedAt.UnixMilli(), true
	}
	return sample.rxBps, sample.txBps, sample.updatedAt.UnixMilli(), true
}

func (h *realtimeTrafficHub) subscribe(nodeIDs []int64) (<-chan realtimeTrafficEvent, func()) {
	filter := make(map[int64]bool, len(nodeIDs))
	for _, id := range nodeIDs {
		if id > 0 {
			filter[id] = true
		}
	}

	h.mu.Lock()
	h.nextSubID++
	subID := h.nextSubID
	sub := &realtimeTrafficSubscriber{
		id:      subID,
		nodeIDs: filter,
		ch:      make(chan realtimeTrafficEvent, 16),
	}
	h.subscribers[subID] = sub
	if len(filter) == 0 {
		h.watchAllCount++
	} else {
		for id := range filter {
			h.nodeWatchCount[id]++
		}
	}
	h.mu.Unlock()

	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			h.mu.Lock()
			if existing, ok := h.subscribers[subID]; ok {
				delete(h.subscribers, subID)
				if len(existing.nodeIDs) == 0 {
					if h.watchAllCount > 0 {
						h.watchAllCount--
					}
				} else {
					for id := range existing.nodeIDs {
						if h.nodeWatchCount[id] <= 1 {
							delete(h.nodeWatchCount, id)
						} else {
							h.nodeWatchCount[id]--
						}
					}
				}
			}
			h.mu.Unlock()
		})
	}
	return sub.ch, unsubscribe
}

func (h *realtimeTrafficHub) hasSubscribersForNode(nodeID int64) bool {
	if h == nil || nodeID < 1 {
		return false
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.watchAllCount > 0 || h.nodeWatchCount[nodeID] > 0
}

func (h *realtimeTrafficHub) fastHeartbeatLease(nodeID int64) (int, int) {
	if !h.hasSubscribersForNode(nodeID) {
		return 0, 0
	}
	return fastHeartbeatIntervalSeconds, fastHeartbeatLeaseSeconds
}

func (h *realtimeTrafficHub) publishNodeItems(nodeID int64, items []map[string]any, sampledAtMS int64) {
	if h == nil || nodeID < 1 {
		return
	}
	event := realtimeTrafficEvent{
		Type:        "traffic",
		NodeID:      nodeID,
		Items:       items,
		SampledAtMS: sampledAtMS,
	}

	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, sub := range h.subscribers {
		if len(sub.nodeIDs) > 0 && !sub.nodeIDs[nodeID] {
			continue
		}
		select {
		case sub.ch <- event:
		default:
			// Drop oldest queued event so slow browsers never block heartbeats.
			select {
			case <-sub.ch:
			default:
			}
			select {
			case sub.ch <- event:
			default:
			}
		}
	}
}
