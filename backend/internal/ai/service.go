package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"carthedge/internal/audit"
	"carthedge/internal/customer"
	"carthedge/internal/httpx"
	"carthedge/internal/order"
	"carthedge/internal/product"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const parsePrompt = `You are an order-entry assistant for Indian social-commerce sellers.
Extract order details from an Instagram/WhatsApp DM conversation. Conversations mix Hindi and English (Hinglish), e.g. "pink wali kurti M size bhejo COD se".

Seller catalog (one product per line: id | name | category | price | options | stock | about):
%s

Return STRICT JSON only:
{"items":[{"productId":"catalog id or empty if no match","name":"item name","variant":"variant name or empty","qty":1,"price":0}],
"customerName":"","phone":"","address":{"line":"","city":"","state":"","pincode":""},
"paymentMethod":"cod or prepaid","notes":"anything unclear or special requests","confidence":0}

Rules:
- Match items to the catalog by name, colour or description, and write variant exactly as in its options. An item that is not in the catalog has an empty productId and the buyer's words as name. Always leave price 0: the shop's system fills it in.
- paymentMethod is "cod" when the buyer says COD/cash/"paise baad me", else "prepaid".
- Extract the 10-digit phone and 6-digit pincode when present.
- confidence 0-100: how complete and unambiguous the order is.`

type DraftItem struct {
	ProductID string `json:"productId"`
	Name      string `json:"name"`
	Variant   string `json:"variant"`
	Qty       int    `json:"qty"`
	Price     int    `json:"price"`
}

type DraftData struct {
	Items         []DraftItem      `json:"items"`
	CustomerName  string           `json:"customerName"`
	Phone         string           `json:"phone"`
	Address       customer.Address `json:"address"`
	PaymentMethod string           `json:"paymentMethod"`
	Notes         string           `json:"notes"`
	Confidence    int              `json:"confidence"`
	// Total is what the buyer said yes to in the chat; confirming the draft
	// never bills more. Zero on a draft read from a chat nobody confirmed.
	Total int `json:"total,omitempty"`
}

type Draft struct {
	ID             string    `json:"id"`
	Conversation   string    `json:"conversation"`
	Data           DraftData `json:"draft"`
	Confidence     int       `json:"confidence"`
	Status         string    `json:"status"`
	Source         string    `json:"source"`
	ConversationID string    `json:"conversationId,omitempty"`
	OrderID        string    `json:"orderId,omitempty"`
	CreatedAt      string    `json:"createdAt"`
}

type Service struct {
	pool     *pgxpool.Pool
	client   *Client
	orders   *order.Service
	products *product.Service
	log      *slog.Logger
	baseURL  string // buyer links the DM assistant may share
}

func NewService(pool *pgxpool.Pool, client *Client, orders *order.Service, products *product.Service, log *slog.Logger, baseURL string) *Service {
	s := &Service{pool: pool, client: client, orders: orders, products: products, log: log, baseURL: baseURL}
	client.usage = s.recordUsage
	return s
}

// recordUsage books one model call against the seller, per IST day and model,
// for the admin's cost view. A failed write never fails the reply.
func (s *Service) recordUsage(ctx context.Context, model string, t tokens) {
	bizID := businessOf(ctx)
	if bizID == "" {
		return
	}
	if _, err := s.pool.Exec(context.WithoutCancel(ctx), `insert into ai_usage (business_id, day, model, calls, input_tokens, output_tokens, cached_tokens)
		values ($1, (now() at time zone 'Asia/Kolkata')::date, $2, 1, $3, $4, $5)
		on conflict (business_id, day, model) do update set calls = ai_usage.calls + 1,
		input_tokens = ai_usage.input_tokens + excluded.input_tokens,
		output_tokens = ai_usage.output_tokens + excluded.output_tokens,
		cached_tokens = ai_usage.cached_tokens + excluded.cached_tokens`, bizID, model, t.in, t.out, t.cached); err != nil {
		s.log.Warn("ai usage not recorded", "businessId", bizID, "err", err)
	}
}

// ParseOrder reads a pasted DM thread and drafts an order card for one-tap confirm.
func (s *Service) ParseOrder(ctx context.Context, bizID, conversation string) (*Draft, error) {
	return s.parse(ctx, bizID, conversation, "manual", "")
}

// ParseConversation is the automated path: same parse, but the draft is tagged
// with its channel and linked to the conversation it came from.
func (s *Service) ParseConversation(ctx context.Context, bizID, conversation, source, conversationID string) (*Draft, error) {
	return s.parse(ctx, bizID, conversation, source, conversationID)
}

func (s *Service) parse(ctx context.Context, bizID, conversation, source, conversationID string) (*Draft, error) {
	ctx = forBusiness(ctx, bizID)
	if conversation == "" {
		return nil, errors.New("conversation is required")
	}
	products, err := s.products.List(ctx, bizID, product.Filter{InStockOnly: true})
	if err != nil {
		return nil, err
	}
	// only what can be ordered: a service never becomes an order
	st := Store{Products: slices.DeleteFunc(products, product.Product.IsService)}
	catalog := st.nearest(nil, []ChatLine{{Text: conversation}}).catalogLines()
	raw, err := s.client.Complete(ctx, fmt.Sprintf(parsePrompt, catalog), strings.Map(asciiDigit, conversation), true)
	if err != nil {
		return nil, err
	}
	var data DraftData
	err = json.Unmarshal([]byte(stripFences(raw)), &data)
	data.Total = 0 // only a buyer's yes sets it, never the model
	if err != nil {
		s.log.Error("ai parse: bad json from model", "err", err)
		return nil, errors.New("could not parse the conversation, try again")
	}
	if data.PaymentMethod != "prepaid" {
		data.PaymentMethod = "cod"
	}
	st.price(data.Items)
	draftJSON, _ := json.Marshal(data)

	d := &Draft{Conversation: conversation, Data: data, Confidence: data.Confidence, Status: "pending", Source: source, ConversationID: conversationID}
	s.DiscardChatDrafts(ctx, bizID, conversationID)
	err = s.pool.QueryRow(ctx, `insert into ai_drafts (business_id, conversation, draft, confidence, source, conversation_id)
		values ($1,$2,$3::jsonb,$4,$5,nullif($6,'')::uuid) returning id, to_char(created_at, 'YYYY-MM-DD"T"HH24:MI:SS"Z"')`,
		bizID, conversation, string(draftJSON), data.Confidence, source, conversationID).Scan(&d.ID, &d.CreatedAt)
	if err != nil {
		return nil, err
	}
	return d, nil
}

// price fills in the price of every item the shop sells. The order itself is
// always priced from the catalog at confirm time, so without this the review
// card quotes ₹0 for a line that will bill in full. Anything else, an id the
// model made up included, is a custom line: the seller prices it on the card.
func (st Store) price(items []DraftItem) {
	for i, it := range items {
		at := slices.IndexFunc(st.Products, func(p product.Product) bool { return p.ID == it.ProductID })
		if at < 0 {
			at = slices.IndexFunc(st.Products, func(p product.Product) bool { return strings.EqualFold(p.Name, strings.TrimSpace(it.Name)) })
		}
		if at < 0 {
			items[i].ProductID, items[i].Price = "", 0
			continue
		}
		p := st.Products[at]
		items[i].ProductID, items[i].Price = p.ID, p.Price
		if ch := p.Choose(it.Variant); ch.Found && ch.Variant.Price > 0 {
			items[i].Price = ch.Variant.Price
		}
	}
}

// ConfirmDraft turns a draft into a real order. The seller can override any
// field from the review card before confirming.
func (s *Service) ConfirmDraft(ctx context.Context, bizID, draftID string, overrides *DraftData) (*order.Order, error) {
	var draftJSON []byte
	var status, convID string
	err := s.pool.QueryRow(ctx, `select draft, status, coalesce(conversation_id::text, '') from ai_drafts
		where id=$1 and business_id=$2`, draftID, bizID).Scan(&draftJSON, &status, &convID)
	if err != nil {
		return nil, errors.New("draft not found")
	}
	if status != "pending" {
		return nil, errors.New("draft was already " + status)
	}
	var data DraftData
	json.Unmarshal(draftJSON, &data)
	if overrides != nil {
		stored := data.Phone
		data = *overrides
		// a login that may not see numbers sends back the hidden one it was shown
		if strings.Contains(data.Phone, "•") {
			data.Phone = stored
		}
	}
	// the model (or a quick edit) wrote these; the ledger keys buyers on the
	// normalised mobile, and a bad pincode is a failed delivery
	phone, ok := httpx.NormalizePhone(data.Phone)
	if !ok {
		return nil, errors.New("add the buyer's 10-digit mobile number before confirming")
	}
	if !httpx.ValidPincode(data.Address.Pincode) {
		return nil, errors.New("add a valid 6-digit pincode before confirming")
	}
	data.Phone = phone

	params := order.CreateParams{
		BusinessID: bizID, Source: "ai", AiDraftID: draftID, ConversationID: convID,
		Name: data.CustomerName, Phone: data.Phone, Email: "",
		Address: data.Address, PaymentMethod: data.PaymentMethod, Notes: data.Notes, MaxTotal: data.Total,
	}
	for _, item := range data.Items {
		if item.ProductID != "" {
			variantID, err := s.variantID(ctx, bizID, item.ProductID, item.Variant)
			if err != nil {
				return nil, err
			}
			params.Refs = append(params.Refs, order.Ref{ProductID: item.ProductID, VariantID: variantID, Qty: item.Qty})
		} else {
			params.CustomLines = append(params.CustomLines, product.Line{Name: item.Name, Variant: item.Variant, Qty: item.Qty, Price: item.Price})
		}
	}
	return s.orders.Create(ctx, params)
}

// variantID finds the variant a draft line names ("pink M" or "M / Pink"). One
// the product no longer comes in is refused: ordered as the base product, the
// seller would pack an order with no size on it.
func (s *Service) variantID(ctx context.Context, bizID, productID, said string) (string, error) {
	if said == "" {
		return "", nil
	}
	p, err := s.products.Get(ctx, bizID, productID)
	if err != nil || len(p.Variants) == 0 {
		return "", nil // a removed product is refused when the order is placed
	}
	if ch := p.Choose(said); ch.Found {
		return ch.Variant.ID, nil
	}
	return "", fmt.Errorf("%s does not come in %q now (available: %s). Discard this draft and ask the buyer which one they want", p.Name, said, p.ChoiceText(nil))
}

func (s *Service) DiscardDraft(ctx context.Context, bizID, draftID string) error {
	var convID *string
	err := s.pool.QueryRow(ctx, `update ai_drafts set status='discarded' where id=$1 and business_id=$2 and status='pending'
		returning conversation_id::text`, draftID, bizID).Scan(&convID)
	if errors.Is(err, pgx.ErrNoRows) {
		return errors.New("draft not found or already handled")
	}
	if err != nil {
		return err
	}
	audit.Target(ctx, draftID, "")
	if convID != nil {
		// the chat is no longer waiting on the seller; the assistant takes it
		// from where the buyer is
		s.pool.Exec(ctx, `update conversations set stage='open' where id=$1 and stage='awaiting_seller'`, *convID)
	}
	return nil
}

// ListDrafts is the drafts still waiting for the seller. Handled ones are left
// out here: counted into the page, they pushed older waiting ones off it.
func (s *Service) ListDrafts(ctx context.Context, bizID string, limit, offset int) ([]Draft, error) {
	rows, err := s.pool.Query(ctx, `select id, conversation, draft, confidence, status, coalesce(order_id::text, ''),
		source, coalesce(conversation_id::text, ''), to_char(created_at, 'YYYY-MM-DD"T"HH24:MI:SS"Z"')
		from ai_drafts where business_id=$1 and status='pending' order by created_at desc, id limit $2 offset $3`, bizID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Draft
	for rows.Next() {
		var d Draft
		var draftJSON []byte
		if err := rows.Scan(&d.ID, &d.Conversation, &draftJSON, &d.Confidence, &d.Status, &d.OrderID, &d.Source, &d.ConversationID, &d.CreatedAt); err != nil {
			return nil, err
		}
		json.Unmarshal(draftJSON, &d.Data)
		out = append(out, d)
	}
	return out, rows.Err()
}

// Reply drafts an answer to a buyer's question, with the voice, the facts and
// the guards a DM gets.
func (s *Service) Reply(ctx context.Context, bizID, question string) (string, error) {
	st, err := s.LoadStore(ctx, bizID)
	if err != nil {
		return "", err
	}
	ctx = forBusiness(ctx, bizID)
	in := TurnInput{Store: st, Transcript: []ChatLine{{Who: "buyer", Text: question}}, Stage: "open"}
	if len(st.Products) > factProducts {
		// the writer sees part of a shop this big: read first which part it is
		u, err := s.understand(ctx, in)
		if err != nil {
			return "", err
		}
		in.asked = u.Questions
	}
	task := replyTask(Understanding{Intent: "browse", Questions: []string{"what they asked"}}, in, Cart{}, nil, nil, nil)
	msgs, _, err := s.write(ctx, in, languageFor(in, ""), s.facts(in, Cart{}, Quote{}, nil, nil), task, "")
	return strings.Join(msgs, "\n"), err
}
