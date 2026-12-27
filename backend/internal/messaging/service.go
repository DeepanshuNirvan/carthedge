package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"carthedge/internal/ai"
	"carthedge/internal/alert"
	"carthedge/internal/audit"
	"carthedge/internal/customer"
	"carthedge/internal/enquiry"
	"carthedge/internal/events"
	"carthedge/internal/httpx"
	"carthedge/internal/middleware"
	"carthedge/internal/secure"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// lull is how long a conversation must be quiet before its new messages are
// handled together — buyers type in bursts, and one answer to the whole burst
// reads like a person and costs one turn instead of five.
const lull = 6 * time.Second

// chatSession is how long a chat may sit quiet and still be the same
// conversation; past it the buyer's next message starts fresh.
const chatSession = 72 * time.Hour

// tokenSweep is how often connections are checked for an approaching expiry,
// and tokenRenewLead how far ahead of it a token is renewed. The lead is wide
// so a few sweeps can fail before a seller actually loses their DM capture.
const (
	tokenSweep     = 6 * time.Hour
	tokenRenewLead = 7 * 24 * time.Hour
)

// Service ingests Instagram/WhatsApp DMs, batches them into AI order drafts the
// seller approves, and sends replies back on the seller's own channel token.
type Service struct {
	pool   *pgxpool.Pool
	client *Client
	ai     *ai.Service
	bus    *events.Bus
	cipher *secure.Cipher
	alerts *alert.Service
	// enquiries is where a chat about a service ends up
	enquiries *enquiry.Service
	log       *slog.Logger
	// can answers plan entitlements (plan.Service.HasFeature): drafts need
	// "ai", automatic replies need "aiReply"
	can func(ctx context.Context, bizID, feature string) bool
	// meter is the plan's AI allowance (plan.Service); nil = no cap
	meter Meter
	// ownerAlert reaches CartHedge's owner (SetOwnerAlert); nil = logged only
	ownerAlert func(subject, body string)
	// busy holds the chats a turn is running on right now — one at a time
	// per chat. ponytail: in-process, fine for one instance; a Redis lock if
	// the service ever runs as several replicas.
	busy sync.Map
	// replying holds the chats a person's reply is going out on right now
	replying sync.Map
	// turns counts the chats being answered right now (turnsAtOnce)
	turns atomic.Int32
	// aiDown remembers when the owner was last told a chat got no answer
	// because the model failed
	aiDown sync.Map
	// templateChecked is when each seller's offer template review was last
	// asked about. ponytail: in-process, like busy.
	templateChecked sync.Map
	// offersPaused holds when the owner was last told the partner refuses to bill
	offersPaused sync.Map
}

func NewService(pool *pgxpool.Pool, client *Client, aiSvc *ai.Service, bus *events.Bus, cipher *secure.Cipher,
	alerts *alert.Service, enquiries *enquiry.Service, can func(ctx context.Context, bizID, feature string) bool, log *slog.Logger) *Service {
	return &Service{pool: pool, client: client, ai: aiSvc, bus: bus, cipher: cipher, alerts: alerts, enquiries: enquiries, can: can, log: log}
}

// Meter is the plan's AI allowance: whether the assistant may still answer
// on its own (AIReply) or read chats into drafts and enquiries (AIDraft),
// and booking what it used on that buyer's chat, in half-replies (an answer
// sent 2, a read 1).
type Meter interface {
	AIReply(ctx context.Context, bizID, convID string) bool
	AIDraft(ctx context.Context, bizID, convID string) bool
	ChargeAI(ctx context.Context, bizID, convID string, halves int)
}

// SetMeter caps the assistant at the plan's AI allowance.
func (s *Service) SetMeter(m Meter) { s.meter = m }

func (s *Service) aiReply(ctx context.Context, c dueConv) bool {
	return s.meter == nil || s.meter.AIReply(ctx, c.biz, c.id)
}

func (s *Service) aiDraft(ctx context.Context, c dueConv) bool {
	return s.meter == nil || s.meter.AIDraft(ctx, c.biz, c.id)
}

func (s *Service) charge(ctx context.Context, c dueConv, halves int) {
	if s.meter != nil {
		s.meter.ChargeAI(ctx, c.biz, c.id, halves)
	}
}

// Start runs the debounce loop: quiet conversations with new messages get one
// AI parse and become a draft.
func (s *Service) Start(ctx context.Context) {
	go func() {
		// a short tick keeps the reply ~7–10s after the buyer's last message:
		// quick, but not the instant answer that gives a bot away
		t := time.NewTicker(2 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.ingestDue(ctx)
			}
		}
	}()
	go func() {
		t := time.NewTicker(tokenSweep)
		defer t.Stop()
		s.refreshExpiring(ctx) // catch up on anything that lapsed while down
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.refreshExpiring(ctx)
			}
		}
	}()
	go func() {
		t := time.NewTicker(nudgeSweep)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.nudgeQuiet(ctx)
			}
		}
	}()
}

// alreadySeen reports whether this Meta message id is already in a thread.
// Meta message ids are globally unique, so no business scoping is needed.
func (s *Service) alreadySeen(ctx context.Context, messageID string) bool {
	if messageID == "" {
		return false
	}
	var exists bool
	if err := s.pool.QueryRow(ctx,
		`select exists(select 1 from conversation_messages where external_id=$1)`, messageID).Scan(&exists); err != nil {
		return false // a failed check must not drop a real message
	}
	return exists
}

// refreshExpiring renews Instagram tokens before their 60-day expiry. A failure
// flips the connection to 'error' so Settings can prompt the seller to
// reconnect, rather than the DMs just stopping.
func (s *Service) refreshExpiring(ctx context.Context) {
	rows, err := s.pool.Query(ctx, `select id, access_token from channel_connections
		where channel='instagram' and status='connected'
		  and expires_at is not null and expires_at < now() + make_interval(secs => $1)`,
		tokenRenewLead.Seconds())
	if err != nil {
		s.log.Error("token refresh query failed", "err", err)
		return
	}
	type due struct{ id, enc string }
	var pending []due
	for rows.Next() {
		var d due
		if rows.Scan(&d.id, &d.enc) == nil {
			pending = append(pending, d)
		}
	}
	rows.Close()

	for _, d := range pending {
		token, err := s.cipher.Decrypt(d.enc)
		if err != nil {
			s.log.Error("could not decrypt channel token", "connection", d.id, "err", err)
			continue
		}
		fresh, ttl, err := s.client.RefreshInstagram(ctx, token)
		if err != nil {
			s.log.Warn("instagram token refresh failed", "connection", d.id, "err", err)
			s.pool.Exec(ctx, `update channel_connections set status='error', updated_at=now() where id=$1`, d.id)
			continue
		}
		enc, err := s.cipher.Encrypt(fresh)
		if err != nil {
			continue
		}
		if _, err := s.pool.Exec(ctx, `update channel_connections
			set access_token=$2, expires_at=now()+make_interval(secs => $3), updated_at=now()
			where id=$1`, d.id, enc, ttl.Seconds()); err != nil {
			s.log.Error("could not store refreshed token", "connection", d.id, "err", err)
		}
	}
}

// ConnectChannel stores (or refreshes) a seller's channel token, encrypted.
// billing and phone only apply to WhatsApp ("" and "" otherwise): see
// migration 0018 for what billing means.
func (s *Service) ConnectChannel(ctx context.Context, bizID, channel, externalID, token, displayName, billing, phone string) error {
	if channel != "whatsapp" && channel != "instagram" {
		return errors.New("channel must be whatsapp or instagram")
	}
	if externalID == "" || token == "" {
		return errors.New("account id and access token are required")
	}
	if err := s.Taken(ctx, bizID, channel, externalID, phone); err != nil {
		return err
	}
	if channel == "instagram" {
		if err := s.client.SubscribeInstagram(ctx, token); err != nil {
			s.log.Error("instagram webhook subscribe failed", "businessId", bizID, "err", err)
			return errors.New("Instagram would not turn on message delivery. Check the account is a Business/Creator account and try again")
		}
	}
	enc, err := s.cipher.Encrypt(token)
	if err != nil {
		return err
	}
	// Instagram tokens die at 60 days and are renewed by refreshExpiring;
	// WhatsApp business tokens do not expire, so they carry no deadline.
	var expiresAt any
	if channel == "instagram" {
		expiresAt = time.Now().Add(instagramTokenTTL)
	}
	_, err = s.pool.Exec(ctx, `insert into channel_connections (business_id, channel, external_id, display_name, access_token, status, expires_at, billing, phone)
		values ($1,$2,$3,$4,$5,'connected',$6,$7,$8)
		on conflict (business_id, channel) do update set
		  external_id=excluded.external_id, display_name=excluded.display_name,
		  access_token=excluded.access_token, status='connected',
		  expires_at=excluded.expires_at, billing=excluded.billing, phone=excluded.phone, updated_at=now()`,
		bizID, channel, externalID, displayName, enc, expiresAt, billing, phone)
	// unique (channel, external_id) and the WhatsApp number index: one
	// Instagram account or WhatsApp number belongs to one business only
	if pgErr := (*pgconn.PgError)(nil); errors.As(err, &pgErr) && pgErr.Code == "23505" {
		if channel == "whatsapp" {
			return errors.New("this WhatsApp number is already connected to another CartHedge store")
		}
		return errors.New("this Instagram account is already connected to another CartHedge store")
	}
	if err != nil {
		s.log.Error("store channel connection failed", "businessId", bizID, "channel", channel, "err", err)
		return errors.New("could not save the connection. Try again")
	}
	// the store page offers buyers the account just connected, unless the
	// seller has put another one there (or another store already shows it)
	if n, ok := httpx.NormalizePhone(phone); channel == "whatsapp" && ok {
		s.pool.Exec(ctx, `update businesses set whatsapp=$2, updated_at=now() where id=$1 and whatsapp=''`, bizID, n)
	}
	if h := httpx.NormalizeHandle(displayName); channel == "instagram" && igHandle.MatchString(h) {
		s.pool.Exec(ctx, `update businesses set instagram=$2, updated_at=now() where id=$1 and instagram=''`, bizID, h)
	}
	return nil
}

var igHandle = regexp.MustCompile(`^[a-z0-9._]{1,30}$`)

// Taken refuses an account another business already holds, before anything is
// done with it on Meta's or the partner's side. The unique indexes stay the
// guarantee under a race; this is the early, readable answer.
func (s *Service) Taken(ctx context.Context, bizID, channel, externalID, phone string) error {
	var other bool
	if err := s.pool.QueryRow(ctx, `select exists(select 1 from channel_connections
		where channel=$1 and business_id<>$2 and (external_id=$3 or ($1='whatsapp' and $4<>'' and phone=$4)))`,
		channel, bizID, externalID, phone).Scan(&other); err != nil {
		return errors.New("could not check the account. Try again")
	}
	if !other {
		return nil
	}
	if channel == "whatsapp" {
		return errors.New("this WhatsApp number is already connected to another CartHedge store")
	}
	return errors.New("this Instagram account is already connected to another CartHedge store")
}

// Disconnect drops a seller's channel. A CartHedge-pays number stays with
// YCloud, still counting toward its channel limit, so the owner is told.
func (s *Service) Disconnect(ctx context.Context, bizID, channel string) error {
	var billing, phone string
	err := s.pool.QueryRow(ctx, `delete from channel_connections where business_id=$1 and channel=$2
		returning billing, phone`, bizID, channel).Scan(&billing, &phone)
	if errors.Is(err, pgx.ErrNoRows) {
		audit.Skip(ctx)
		return nil
	}
	audit.Target(ctx, channel, channel)
	if err != nil {
		return err
	}
	if billing == "partner" {
		s.FreeSlot(phone, "disconnected its WhatsApp")
	}
	return nil
}

// SetOwnerAlert wires alerts for CartHedge's owner (ADMIN_EMAIL).
func (s *Service) SetOwnerAlert(fn func(subject, body string)) { s.ownerAlert = fn }

func (s *Service) alertAdmin(subject, body string) {
	s.log.Warn("owner alert", "subject", subject)
	if s.ownerAlert != nil {
		s.ownerAlert(subject, body)
	}
}

// FreeSlot asks the owner to remove a number from YCloud by hand: YCloud has
// no API for it, and until it goes the number fills one of the plan's slots.
func (s *Service) FreeSlot(phone, why string) {
	s.alertAdmin("Free a YCloud WhatsApp slot: "+phone,
		"A CartHedge store "+why+", so "+phone+" no longer uses CartHedge but still counts toward YCloud's channel limit.\n\n"+
			"Remove it in YCloud → WhatsApp → WhatsApp Accounts. The seller keeps the number in their WhatsApp Business app.")
}

// StoreClosed runs when a seller deletes their account: their CartHedge-pays
// number can leave YCloud (the store can still be restored during its grace
// period; it reconnects WhatsApp then).
func (s *Service) StoreClosed(ctx context.Context, bizID string) {
	if phone := s.PartnerPhone(ctx, bizID); phone != "" {
		s.FreeSlot(phone, "was deleted")
	}
}

// PartnerPhone is the seller's CartHedge-pays WhatsApp number, "" if none.
func (s *Service) PartnerPhone(ctx context.Context, bizID string) string {
	var phone string
	s.pool.QueryRow(ctx, `select phone from channel_connections
		where business_id=$1 and channel='whatsapp' and billing='partner'`, bizID).Scan(&phone)
	return phone
}

// connectedPartners counts the CartHedge-pays numbers in use here.
func (s *Service) connectedPartners(ctx context.Context) int {
	var n int
	s.pool.QueryRow(ctx, `select count(*) from channel_connections
		where channel='whatsapp' and billing='partner' and status='connected'`).Scan(&n)
	return n
}

// ForgetInstagram handles a seller removing CartHedge on Instagram's side:
// the token is already revoked, so the connection goes. purge also deletes
// the captured DM threads (a data deletion request); drafts and orders stay,
// they are the seller's own business records.
func (s *Service) ForgetInstagram(ctx context.Context, igID string, purge bool) error {
	var bizID string
	err := s.pool.QueryRow(ctx, `delete from channel_connections where channel='instagram' and external_id=$1
		returning business_id`, igID).Scan(&bizID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // already gone, or never connected
	}
	if err != nil {
		return err
	}
	if purge {
		_, err = s.pool.Exec(ctx, `delete from conversations where business_id=$1 and channel='instagram'`, bizID)
	}
	return err
}

func (s *Service) ListChannels(ctx context.Context, bizID string) ([]httpx.M, error) {
	rows, err := s.pool.Query(ctx, `select channel, external_id, display_name, status,
		to_char(connected_at, 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), billing from channel_connections where business_id=$1 order by channel`, bizID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []httpx.M{}
	for rows.Next() {
		var channel, externalID, name, status, connectedAt, billing string
		if err := rows.Scan(&channel, &externalID, &name, &status, &connectedAt, &billing); err != nil {
			return nil, err
		}
		out = append(out, httpx.M{"channel": channel, "externalId": externalID, "displayName": name,
			"status": status, "connectedAt": connectedAt, "billing": billing})
	}
	return out, rows.Err()
}

// Receive routes each inbound DM to its business, appends it to the thread and
// marks the conversation for the next parse pass.
func (s *Service) Receive(ctx context.Context, body []byte) {
	s.receive(ctx, parseWebhook(body))
}

// ReceivePartner takes a YCloud event. YCloud names the business by its
// number, so the number is resolved to the connection's routing key, and only
// for a seller connected through the partner: a number on a seller's own Meta
// billing is never reached this way.
func (s *Service) ReceivePartner(ctx context.Context, body []byte) {
	if rep, ok := parseReport(body); ok {
		s.offerReport(ctx, rep)
		return
	}
	ins := parseYCloud(body)
	keep := ins[:0]
	for _, in := range ins {
		if err := s.pool.QueryRow(ctx, `select external_id from channel_connections
			where channel='whatsapp' and billing='partner' and phone=$1 and status='connected'`, in.ExternalID).Scan(&in.ExternalID); err != nil {
			s.log.Warn("partner inbound for unknown number")
			continue
		}
		keep = append(keep, in)
	}
	s.receive(ctx, keep)
}

var errSeen = errors.New("message already stored")

func (s *Service) receive(ctx context.Context, ins []Inbound) {
	for _, in := range ins {
		// Meta retries until it gets a 200. Without this a retry re-bumps the
		// unread count and re-triggers the AI parse on the same message.
		if s.alreadySeen(ctx, in.MessageID) {
			continue
		}
		var bizID, tokenEnc string
		err := s.pool.QueryRow(ctx, `select business_id, access_token from channel_connections
			where channel=$1 and external_id=$2 and status='connected'`, in.Channel, in.ExternalID).Scan(&bizID, &tokenEnc)
		if err != nil {
			s.log.Warn("inbound for unknown channel", "channel", in.Channel, "externalId", in.ExternalID)
			continue
		}
		if in.Echo {
			s.recordEcho(ctx, bizID, in)
			continue
		}
		// a bare STOP or START on WhatsApp is a request about offers: it is
		// answered below and must not wake the assistant
		optIn, keyword := false, false
		if in.Channel == "whatsapp" {
			optIn, keyword = customer.Keyword(in.Text)
		}
		// a buyer back after days of quiet is starting a new conversation: the
		// assistant reads only from here, with an empty cart. Without this a
		// "is the kurti available?" weeks later was read with the old chat's
		// bargaining and cart, and handed to the owner as a discount request.
		// A chat waiting on the seller (draft, handoff) keeps its state.
		s.pool.Exec(ctx, `update conversations set cutoff_at=now(), stage='open', cart='{}'::jsonb, summary_hash=''
			where business_id=$1 and channel=$2 and contact_id=$3 and stage in ('open','confirming')
			and last_message_at < now() - make_interval(secs => $4)`, bizID, in.Channel, in.ContactID, chatSession.Seconds())
		// one transaction: Meta and the WhatsApp partner both deliver a partner
		// number's messages, often in the same instant. The chat's row lock
		// lines the two up, and the second finds the message and changes nothing.
		var convID, name string
		err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			if err := tx.QueryRow(ctx, `insert into conversations
				(business_id, channel, contact_id, contact_name, last_message_at, last_inbound_at, unread, parse_pending)
				values ($1,$2,$3,$4,now(),now(),1,$5)
				on conflict (business_id, channel, contact_id) do update set
				  last_message_at=now(), last_inbound_at=now(),
				  unread=conversations.unread+1, parse_pending=conversations.parse_pending or excluded.parse_pending,
				  contact_name=case when conversations.contact_name='' then excluded.contact_name else conversations.contact_name end
				returning id, contact_name`, bizID, in.Channel, in.ContactID, in.Name, !keyword).Scan(&convID, &name); err != nil {
				return err
			}
			ct, err := tx.Exec(ctx, `insert into conversation_messages (conversation_id, direction, external_id, body, author)
				values ($1,'in',$2,$3,'buyer') on conflict do nothing`, convID, in.MessageID, in.Text)
			if err == nil && ct.RowsAffected() == 0 {
				return errSeen
			}
			return err
		})
		if errors.Is(err, errSeen) {
			continue
		}
		if err != nil {
			s.log.Error("could not store an inbound message", "err", err)
			continue
		}
		// Instagram webhooks carry only an opaque sender id — resolve the handle
		// once per conversation so the seller sees a name, not a number
		if name == "" {
			if token, err := s.cipher.Decrypt(tokenEnc); err == nil {
				if name = s.client.Profile(ctx, in.Channel, token, in.ContactID); name != "" {
					s.pool.Exec(ctx, `update conversations set contact_name=$2 where id=$1 and contact_name=''`, convID, name)
				}
			}
		}
		s.bus.Publish(ctx, bizID, "messageReceived", httpx.M{
			"conversationId": convID, "channel": in.Channel, "contact": name, "preview": preview(in.Text)})
		if keyword {
			s.answerKeyword(ctx, bizID, convID, name, in, optIn)
		}
	}
}

// answerKeyword records a STOP or START sent to the shop's WhatsApp number and
// confirms it in the chat; the buyer just wrote, so the window is open.
func (s *Service) answerKeyword(ctx context.Context, bizID, convID, name string, in Inbound, optIn bool) {
	phone, ok := httpx.NormalizePhone(in.ContactID)
	if !ok {
		return
	}
	var store string
	if err := s.pool.QueryRow(ctx, `select name from businesses where id=$1`, bizID).Scan(&store); err != nil {
		return
	}
	if err := customer.RecordConsent(ctx, s.pool, customer.Consent{BusinessID: bizID, Phone: phone, OptIn: optIn,
		Source: customer.SourceWhatsApp, Name: name,
		Wording: fmt.Sprintf("Sent %q to %s on WhatsApp", strings.TrimSpace(in.Text), store)}); err != nil {
		s.log.Error("whatsapp consent not recorded", "businessId", bizID, "err", err)
		return
	}
	reply := fmt.Sprintf("Done, you won't get offers from %s on WhatsApp any more. Order updates still come here. Reply START to get offers again.", store)
	if optIn {
		reply = fmt.Sprintf("You're subscribed to offers and new arrivals from %s. Reply STOP any time to stop them.", store)
	}
	if err := s.send(ctx, convID, "system", reply); err != nil {
		s.log.Warn("consent confirmation not sent", "businessId", bizID, "err", err)
	}
}

// turnsAtOnce is how many chats are answered at the same time, all shops
// together: enough that slow model calls hold nobody up, few enough for the
// model's rate limit and the database pool.
const turnsAtOnce = 16

// turnLimit bounds one answer, model timeouts and retries included, so a chat
// still marked as being answered after it was cut off by a crash.
const turnLimit = 4 * time.Minute

// Idle says no chat is being answered right now, so stopping cuts nobody off.
func (s *Service) Idle() bool { return s.turns.Load() == 0 }

// ingestDue handles every quiet conversation with new messages exactly once:
// the DM assistant answers it, or (auto-reply off / chat paused) it becomes a
// draft for the seller as before. It never waits for a turn to end: one slow
// model call must not hold up every other buyer.
func (s *Service) ingestDue(ctx context.Context) {
	free := turnsAtOnce - s.turns.Load()
	if free <= 0 {
		return
	}
	// a turn that never ended and never said anything: its buyer still waits
	s.pool.Exec(ctx, `update conversations set parse_pending=true, turn_at=null
		where turn_at < now() - make_interval(secs => $1) and last_message_at <= last_inbound_at`, (turnLimit + time.Minute).Seconds())
	// claim and clear in one statement: with two instances up (a deploy
	// overlap) select-then-update let both answer the same buyer. Clearing
	// before the turn also means a failing turn (no LLM key) never loops.
	rows, err := s.pool.Query(ctx, `update conversations set parse_pending=false, turn_at=now()
		where id in (select id from conversations
			where parse_pending and last_inbound_at < now() - make_interval(secs => $1)
			order by last_inbound_at limit $2 for update skip locked)
		returning id, business_id, channel`, lull.Seconds(), free)
	if err != nil {
		return
	}
	var due []dueConv
	for rows.Next() {
		var c dueConv
		if rows.Scan(&c.id, &c.biz, &c.channel) == nil {
			due = append(due, c)
		}
	}
	rows.Close()

	for _, c := range due {
		s.turns.Add(1)
		go func(c dueConv) {
			defer s.turns.Add(-1)
			if _, running := s.busy.LoadOrStore(c.id, true); running {
				// still answering the previous burst: look again next tick
				s.pool.Exec(ctx, `update conversations set parse_pending=true where id=$1`, c.id)
				return
			}
			defer s.busy.Delete(c.id)
			ctx := context.WithoutCancel(ctx) // a stopping server lets this answer finish
			defer func() {
				if r := recover(); r != nil {
					s.log.Error("dm turn panicked", "conversationId", c.id, "err", r)
				}
				s.pool.Exec(ctx, `update conversations set turn_at=null where id=$1`, c.id)
			}()
			turn, cancel := context.WithTimeout(ctx, turnLimit)
			defer cancel()
			s.handle(turn, c)
		}(c)
	}
}

type dueConv struct{ id, biz, channel string }

// draftOnly is the original behaviour: read the chat since the last order and
// leave a draft card for the seller. A business that offers services also has
// the chat read for an enquiry, and one that offers nothing else gets no order
// draft at all: there is no order in a chat about a service.
func (s *Service) draftOnly(ctx context.Context, c dueConv, sells string) {
	if !s.aiDraft(ctx, c) {
		return // the allowance and its grace are spent: the chat waits in the inbox
	}
	if sells != "products" {
		s.listen(ctx, c)
		if sells == "services" {
			return
		}
	}
	thread, err := s.thread(ctx, c.id)
	if err != nil || thread == "" {
		return
	}
	draft, err := s.ai.ParseConversation(ctx, c.biz, thread, c.channel, c.id)
	if err != nil {
		s.log.Warn("dm parse failed", "conversationId", c.id, "err", err)
		return
	}
	s.charge(ctx, c, 1)
	s.pool.Exec(ctx, `update conversations set draft_id=$2 where id=$1`, c.id, draft.ID)
	s.bus.Publish(ctx, c.biz, "draftReady", httpx.M{
		"conversationId": c.id, "draftId": draft.ID, "confidence": draft.Confidence})
}

func (s *Service) thread(ctx context.Context, convID string) (string, error) {
	// the newest 40 messages, then back into reading order. Taking the first 40
	// instead would mean a repeat buyer's thread is pinned to its oldest messages
	// forever, and their new order would never reach the parser.
	// Only what came after the last placed order: a repeat buyer's new order
	// must not re-read the items of the one they already received.
	rows, err := s.pool.Query(ctx, `select direction, body from (
			select m.direction, m.body, m.created_at from conversation_messages m
			join conversations c on c.id = m.conversation_id
			where m.conversation_id=$1 and m.created_at > coalesce(c.cutoff_at, '-infinity')
			order by m.created_at desc limit 40
		) recent order by created_at asc`, convID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var dir, body string
		if err := rows.Scan(&dir, &body); err != nil {
			return "", err
		}
		who := "buyer"
		if dir == "out" {
			who = "seller"
		}
		b.WriteString(who + ": " + body + "\n")
	}
	return b.String(), rows.Err()
}

func (s *Service) ListConversations(ctx context.Context, bizID string, limit, offset int) ([]httpx.M, error) {
	// draftId is only a draft still waiting for the seller; a confirmed one is
	// reported as lastOrder instead, so the Inbox never says "draft ready" for
	// an order that already exists
	rows, err := s.pool.Query(ctx, `select c.id, c.channel, c.contact_id, c.contact_name, c.unread, c.status,
		to_char(c.last_message_at, 'YYYY-MM-DD"T"HH24:MI:SS"Z"'),
		coalesce((select d.id::text from ai_drafts d where d.conversation_id=c.id and d.status='pending'
			order by d.created_at desc limit 1),''),
		coalesce((select body from conversation_messages m where m.conversation_id=c.id order by created_at desc limit 1),''),
		c.stage, coalesce(c.ai_paused_until > now(), false),
		coalesce((select o.order_code from orders o where o.conversation_id=c.id order by o.created_at desc limit 1),''),
		coalesce((select o.status from orders o where o.conversation_id=c.id order by o.created_at desc limit 1),'')
		from conversations c where c.business_id=$1 order by c.last_message_at desc, c.id limit $2 offset $3`, bizID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []httpx.M{}
	for rows.Next() {
		var id, channel, contactID, name, status, lastAt, draftID, last, stage, orderCode, orderStatus string
		var unread int
		var paused bool
		if err := rows.Scan(&id, &channel, &contactID, &name, &unread, &status, &lastAt, &draftID, &last,
			&stage, &paused, &orderCode, &orderStatus); err != nil {
			return nil, err
		}
		out = append(out, httpx.M{"id": id, "channel": channel, "contactId": contactID, "contactName": name,
			"unread": unread, "status": status, "lastMessageAt": lastAt, "draftId": draftID, "preview": preview(last),
			"stage": stage, "aiPaused": paused, "lastOrderCode": orderCode, "lastOrderStatus": orderStatus})
	}
	return out, rows.Err()
}

// Conversation returns the full thread (and clears the unread badge).
func (s *Service) Conversation(ctx context.Context, bizID, convID string) (httpx.M, error) {
	var channel, contactID, name, draftID, stage string
	var paused bool
	var cart []byte
	err := s.pool.QueryRow(ctx, `select channel, contact_id, contact_name,
		coalesce((select d.id::text from ai_drafts d where d.conversation_id=c.id and d.status='pending'
			order by d.created_at desc limit 1),''),
		stage, coalesce(ai_paused_until > now(), false), cart
		from conversations c where id=$1 and business_id=$2`, convID, bizID).Scan(&channel, &contactID, &name, &draftID, &stage, &paused, &cart)
	if err != nil {
		return nil, errors.New("conversation not found")
	}
	s.pool.Exec(ctx, `update conversations set unread=0 where id=$1`, convID)

	// the latest 100, oldest first
	rows, err := s.pool.Query(ctx, `select id, direction, body, at, author, sent_by from (
			select id, direction, body, to_char(created_at, 'YYYY-MM-DD"T"HH24:MI:SS"Z"') at, author, sent_by, created_at
			from conversation_messages where conversation_id=$1 order by created_at desc limit 100
		) recent order by created_at asc`, convID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	msgs := []httpx.M{}
	for rows.Next() {
		var id, dir, body, at, author, by string
		if err := rows.Scan(&id, &dir, &body, &at, &author, &by); err != nil {
			return nil, err
		}
		msgs = append(msgs, httpx.M{"id": id, "direction": dir, "body": body, "createdAt": at, "author": author, "sentBy": by})
	}
	var c ai.Cart
	json.Unmarshal(cart, &c)
	return httpx.M{"id": convID, "channel": channel, "contactId": contactID, "contactName": name,
		"draftId": draftID, "messages": msgs, "stage": stage, "aiPaused": paused, "cart": c}, rows.Err()
}

// Reply sends the seller's message back on the buyer's channel and records it.
// The seller speaking pauses the assistant on this chat for a while, so the two
// never talk over each other. seen is the newest message on the writer's
// screen: if a colleague has answered the buyer since, nothing is sent and they
// are told, so a buyer never gets two answers to one question.
func (s *Service) Reply(ctx context.Context, bizID, convID, text, seen string) error {
	if strings.TrimSpace(text) == "" {
		return errors.New("message is empty")
	}
	var late bool
	var name string
	if err := s.pool.QueryRow(ctx, `select coalesce(last_inbound_at < now() - interval '24 hours', true), contact_name from conversations
		where id=$1 and business_id=$2`, convID, bizID).Scan(&late, &name); err != nil {
		return errors.New("conversation not found")
	}
	// ponytail: in-process like busy above; Redis if it ever runs as several replicas
	if _, sending := s.replying.LoadOrStore(convID, true); sending {
		return httpx.Changed("someone in your team is replying to this buyer right now")
	}
	defer s.replying.Delete(convID)
	if httpx.ValidID(seen) {
		var by string
		if s.pool.QueryRow(ctx, `select sent_by from conversation_messages where conversation_id=$1 and direction='out' and author='seller'
			and created_at > (select created_at from conversation_messages where id=$2 and conversation_id=$1)
			order by created_at desc limit 1`, convID, seen).Scan(&by) == nil {
			switch by {
			case "":
				by = "Someone in your team"
			case middleware.OwnerName:
				by = "The owner"
			}
			return httpx.Changed(by + " just replied to this buyer. Read it before you send yours")
		}
	}
	audit.Target(ctx, convID, name)
	if err := s.send(ctx, convID, "seller", text); err != nil {
		if errors.Is(err, errNotConnected) || errors.Is(err, errAddonOff) {
			return err
		}
		if late {
			return errOutsideWindow
		}
		return errors.New("could not send right now. Reconnect the account or try again")
	}
	s.pool.Exec(ctx, `update conversations set ai_paused_until = greatest(coalesce(ai_paused_until, now()), now() + make_interval(secs => $2))
		where id=$1`, convID, sellerPause.Seconds())
	return nil
}

// preview truncates by rune, not byte — DMs are Hinglish and Devanagari, and a
// byte slice through a multi-byte character produces invalid UTF-8 in the JSON.
func preview(s string) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) > 120 {
		return string(runes[:120]) + "…"
	}
	return s
}
