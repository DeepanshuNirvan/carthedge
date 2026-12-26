-- Plans v4 (docs/market-research/PRICING-PLAN.md, 26 Dec 2026).
--
-- The AI allowance is counted in buyer chats now, not in replies: one chat is
-- one buyer, up to 12 AI replies within 3 days. Its window sits on the
-- conversation (ai_chat_at, ai_steps in half-replies, 24 = 12 replies), so only
-- opening a chat touches the seller's allowance.

alter table conversations
    add column ai_chat_at timestamptz,
    add column ai_steps int not null default 0;

-- Packs bought on top of the plan, each with its own end date (null = until used).
create table credit_lots (
    id uuid primary key default gen_random_uuid(),
    business_id uuid not null references businesses(id) on delete cascade,
    kind text not null check (kind in ('chats', 'offers')),
    qty int not null check (qty > 0),
    left_qty int not null check (left_qty between 0 and qty),
    expires_at timestamptz,
    payment_id uuid references payments(id) on delete set null,
    created_at timestamptz not null default now()
);
create index idx_credit_lots_open on credit_lots (business_id, kind) where left_qty > 0;
create index idx_credit_lots_payment on credit_lots (payment_id) where payment_id is not null;

-- what sellers bought already was sold as "never expires" and keeps that:
-- 8 AI replies (16 halves) become one chat, rounded up
insert into credit_lots (business_id, kind, qty, left_qty)
    select business_id, 'chats', ceil(ai_extra / 16.0)::int, ceil(ai_extra / 16.0)::int from subscriptions where ai_extra > 0;
insert into credit_lots (business_id, kind, qty, left_qty)
    select business_id, 'offers', wa_credits, wa_credits from subscriptions where wa_credits > 0;

-- a refused message gives its credit back to the pack it came from
alter table offer_messages add column lot_id uuid references credit_lots(id) on delete set null;
update offer_messages m set lot_id = (select l.id from credit_lots l where l.business_id = m.business_id and l.kind = 'offers' limit 1);

alter table subscriptions rename column ai_used to chats_used;
alter table subscriptions rename column ai_over to chats_over;
alter table subscriptions
    drop column ai_extra,
    drop column wa_credits,
    -- half-replies of desk tools and practice chats in the open "desk" chat
    add column desk_steps int not null default 0,
    -- this seller's own limits until their next payment; null = the plan's.
    -- A trial's caps, and what running plans had before this change
    add column order_quota int,
    add column ai_chats int;
update subscriptions set chats_used = ceil(chats_used / 16.0)::int, chats_over = ceil(chats_over / 16.0)::int;

-- a running plan keeps the orders it was sold with until it renews; the new
-- chat allowances are larger than the old ones on every plan
update subscriptions s set order_quota = p.order_quota from plans p
    where p.id = s.plan_id and p.code in ('growth', 'pro') and s.status in ('trial', 'active', 'cancelled');
update subscriptions set ai_chats = 40 where status = 'trial';

alter table plans rename column ai_replies to ai_chats;
update plans set ai_chats = ceil(ai_chats / 8.0)::int; -- custom plans; ours are set below

-- a WhatsApp update costs CartHedge money: at most five an order
alter table orders add column wa_updates int not null default 0;

update plans set price_monthly = 79900, order_quota = 150, per_order_fee = 200, ai_chats = 100,
    capabilities = '["ai","aiReply","invoices"]',
    features = '["100 buyer chats answered by AI","150 orders a month","Instagram DMs in Hindi, Hinglish and English","Store page, share links and order board","COD confirmation and order updates on WhatsApp","GST invoices, returns and customer list"]'
    where code = 'starter';

update plans set price_monthly = 149900, order_quota = 400, per_order_fee = 200, ai_chats = 300,
    capabilities = '["ai","aiReply","invoices","offers","broadcasts","recovery","waitlist"]',
    features = '["Everything in Starter","300 buyer chats answered by AI","400 orders a month","Coupon codes with limits","AI tells buyers about your live offers","Lists of buyers who left at checkout or want a restock"]'
    where code = 'growth';

insert into plans (code, name, price_monthly, order_quota, per_order_fee, ai_chats, capabilities, features)
    values ('scale', 'Scale', 299900, 800, 200, 500,
        '["ai","aiReply","invoices","offers","broadcasts","recovery","waitlist","waManaged"]',
        '["Everything in Growth","500 buyer chats answered by AI","800 orders a month","Your own WhatsApp number included"]')
    on conflict (code) do update set name = excluded.name, price_monthly = excluded.price_monthly, order_quota = excluded.order_quota,
        per_order_fee = excluded.per_order_fee, ai_chats = excluded.ai_chats, capabilities = excluded.capabilities,
        features = excluded.features, is_custom = false, active = true;

update plans set price_monthly = 449900, order_quota = 1500, per_order_fee = 200, ai_chats = 800,
    capabilities = '["ai","aiReply","invoices","offers","broadcasts","recovery","waitlist","courier","waManaged"]',
    features = '["Everything in Scale","800 buyer chats answered by AI","1,500 orders a month","Priority support"]'
    where code = 'pro';

-- the two site FAQs about limits, only while they still say what 0026 wrote.
-- Same words as guides.faqs in frontend/src/strings/marketing.ts.
update site_settings set updated_at = now(), value = (
    select jsonb_agg(case
        when f->>'q' = 'What counts as an order or an AI reply?' and f->>'a' like '%counts half. Billing shows both, live.' then
            '{"q": "What counts as an order or a chat?", "a": "Every order your store takes counts, from chats, links or the storefront, except cancelled ones. A chat is one buyer: up to 12 AI replies within 3 days. A longer chat counts as two. Replies you type yourself are free. Billing shows both, live."}'::jsonb
        when f->>'q' = 'What if I go over my plan?' and f->>'a' like '%never more in total than moving up a plan%' then
            '{"q": "What if I go over my plan?", "a": "Orders keep coming in. Each extra order costs ₹2, added to your next renewal. When your chats run out, the assistant stops replying but keeps drafting orders for a while, then waits until you add a chat pack or renew."}'::jsonb
        else f end order by n)
    from jsonb_array_elements(value) with ordinality as t(f, n))
where key = 'faqs' and jsonb_typeof(value) = 'array' and jsonb_array_length(value) > 0;

-- autopay plans were made for the old amounts
delete from razorpay_plans;
