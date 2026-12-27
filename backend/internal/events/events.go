package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"carthedge/internal/middleware"

	"github.com/redis/go-redis/v9"
)

// Bus pushes live board updates (new order, status change, payment) to the
// seller's open dashboards over SSE. Redis pub/sub so any replica can serve
// a stream regardless of which one handled the write.
type Bus struct {
	rdb  *redis.Client
	log  *slog.Logger
	done chan struct{}
}

func New(rdb *redis.Client, log *slog.Logger) *Bus {
	return &Bus{rdb: rdb, log: log, done: make(chan struct{})}
}

// Close hangs up on every open dashboard: a server that is stopping would
// otherwise wait for them, refusing buyers meanwhile. They reconnect.
func (b *Bus) Close() { close(b.done) }

func channel(bizID string) string { return "events:" + bizID }

// DashboardKey is the cached dashboard payload; any published event invalidates it.
func DashboardKey(bizID string) string { return "dash:" + bizID }

// Publish fans an event out to open dashboards and drops the cached dashboard,
// which the same change has just invalidated.
func (b *Bus) Publish(ctx context.Context, bizID, kind string, payload any) {
	msg, err := json.Marshal(map[string]any{
		"type": kind, "data": payload, "at": time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		return
	}
	b.rdb.Del(ctx, DashboardKey(bizID))
	if err := b.rdb.Publish(ctx, channel(bizID), msg).Err(); err != nil {
		b.log.Error("event publish failed", "kind", kind, "businessId", bizID, "err", err)
	}
}

// AccessChanged is the event that makes someone's open app look at its login
// again: signed in elsewhere, switches changed, paused, removed.
const AccessChanged = "accessChanged"

// Kick publishes it for one person (a staff id, or the business id for its owner).
func (b *Bus) Kick(ctx context.Context, bizID, person string) {
	b.Publish(ctx, bizID, AccessChanged, map[string]string{"person": person})
}

// heardBy is the switch that lets a helper hear each event: one of them is
// enough. An event missing here reaches the owner and admins only.
var heardBy = map[string][]string{
	"orderCreated":       {"orders", "payments"},
	"orderStatusChanged": {"orders", "payments"},
	"orderUpdated":       {"orders", "payments"},
	"orderPaid":          {"orders", "payments"},
	"paymentClaimed":     {"orders", "payments"},
	"codConfirmed":       {"orders", "payments"},
	"returnUpdated":      {"orders", "payments"},
	"enquiryReady":       {"chats"},
	"draftReady":         {"chats"},
	"chatNeedsSeller":    {"chats"},
	"messageReceived":    {"chats"},
	"usageChanged":       {"chats"},
}

// forPerson is an event as p may see it; false when it is not theirs to hear.
func forPerson(p *middleware.Person, bizID, raw string) (msg []byte, mine bool, ok bool) {
	var e struct {
		Type string `json:"type"`
		Data struct {
			Person string `json:"person"`
		} `json:"data"`
	}
	json.Unmarshal([]byte(raw), &e)
	if e.Type == AccessChanged {
		mine = p != nil && e.Data.Person == p.ID(bizID)
		return []byte(raw), mine, mine || p == nil || p.Admin()
	}
	if p == nil || p.Admin() {
		return []byte(raw), false, true
	}
	return p.Redact([]byte(raw)), false, slices.ContainsFunc(heardBy[e.Type], p.Can)
}

// Stream holds a signed-in person's SSE connection open and forwards the
// events their login may hear.
func (b *Bus) Stream(w http.ResponseWriter, r *http.Request, bizID string) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	// a stream outlives the server-wide write timeout
	http.NewResponseController(w).SetWriteDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no") // nginx must not buffer SSE
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	sub := b.rdb.Subscribe(r.Context(), channel(bizID))
	defer sub.Close()
	ch := sub.Channel()

	person := middleware.Who(r.Context())
	// recheck looks the login up again; false when it no longer works. A lookup
	// that failed decides nothing
	recheck := func() bool {
		p, err := middleware.Recheck(r.Context())
		var out middleware.SignedOut
		if errors.As(err, &out) {
			return false
		}
		if err == nil {
			person = p
		}
		return true
	}
	send := func(msg []byte) {
		fmt.Fprintf(w, "data: %s\n\n", msg)
		flusher.Flush()
	}
	opened := time.Now()
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-b.done:
			return
		case msg, open := <-ch:
			if !open {
				return
			}
			out, mine, ok := forPerson(person, bizID, msg.Payload)
			if !ok {
				continue
			}
			send(out)
			// the app asks who it is now; a login that ended ends the stream too
			if mine && !recheck() {
				return
			}
		case <-ping.C:
			// signed out since: the token is only checked on connect
			if !recheck() {
				send([]byte(`{"type":"` + AccessChanged + `","data":{"person":"` + person.ID(bizID) + `"}}`))
				return
			}
			if revoked, err := b.rdb.Get(r.Context(), middleware.RevokedKey(bizID)).Int64(); err == nil && revoked > opened.UnixMilli() {
				return
			}
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}
