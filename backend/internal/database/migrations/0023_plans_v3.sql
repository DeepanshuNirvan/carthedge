-- Plans v3 (docs/market-research/PRICING-PLAN.md, 22 Dec 2026).
--
-- Prices are now before GST, the way every Indian SaaS quotes them: checkout
-- adds GST at the billing profile's rate when CartHedge is GST-registered.
-- Allowances are sized for a premium model (gpt-4.1 / gpt-5.1) at about ₹1.30
-- an AI reply, so every plan still covers its costs at full use.
--
-- Usage moves onto the subscription row and runs per billing period, like
-- the order quota, instead of per calendar month:
--   ai_used   half-replies this period (an answered turn is 2, a draft 1)
--   ai_extra  half-replies bought as top-ups and not used yet; they never expire
--   ai_over   half-replies used past the plan and top-ups (the draft grace)
--   wa_addon  the seller's own WhatsApp number, billed with the plan
--   wa_credits WhatsApp marketing messages bought and not sent yet

alter table subscriptions
    add column ai_used int not null default 0,
    add column ai_extra int not null default 0,
    add column ai_over int not null default 0,
    add column wa_addon boolean not null default false,
    add column wa_credits int not null default 0;

-- cached prompt tokens bill at a fraction of fresh ones; without them the
-- admin cost view overstates a cached model several times over
alter table ai_usage add column cached_tokens bigint not null default 0;

-- the seller's WhatsApp account and the state of its offer template
-- ('' none yet | PENDING | APPROVED | REJECTED | PAUSED | DISABLED ...)
alter table channel_connections add column waba_id text not null default '';
alter table channel_connections add column offer_template text not null default '';

-- this period's AI use so far, from the per-day cost log (calls ≈ half-replies)
update subscriptions s set ai_used = coalesce((select sum(u.calls) from ai_usage u
    where u.business_id = s.business_id and u.day >= (s.starts_at at time zone 'Asia/Kolkata')::date), 0);

-- every price set so far included GST; keep what those sellers pay the same
-- by storing the part before GST (rounded down: never a paisa more)
with g as (
    select coalesce((select value->>'gstin' from site_settings where key = 'billing'), '') <> '' as registered,
           coalesce(nullif((select value->>'rate' from site_settings where key = 'billing'), '')::int, 18) as rate
)
update subscriptions set custom_price = case when g.registered
        then floor(custom_price * 100.0 / (100 + g.rate))::int else custom_price end
    from g where custom_price is not null;

with g as (
    select coalesce((select value->>'gstin' from site_settings where key = 'billing'), '') <> '' as registered,
           coalesce(nullif((select value->>'rate' from site_settings where key = 'billing'), '')::int, 18) as rate
)
update plans set price_monthly = floor(price_monthly * 100.0 / (100 + g.rate))::int,
        per_order_fee = floor(per_order_fee * 100.0 / (100 + g.rate))::int
    from g where g.registered and is_custom;

-- Starter: Instagram + storefront. Own WhatsApp number is an add-on.
update plans set price_monthly = 79900, order_quota = 150, per_order_fee = 200, ai_replies = 250,
    capabilities = '["ai","aiReply","invoices"]',
    features = '["150 orders a month","250 AI replies a month, about 30 buyer chats","Instagram DMs answered in Hindi, Hinglish and English","Storefront, share links and order board","COD confirmation and order updates on WhatsApp","GST invoices, returns and customer list"]'
    where code = 'starter';

update plans set price_monthly = 139900, order_quota = 600, per_order_fee = 200, ai_replies = 400,
    capabilities = '["ai","aiReply","invoices","offers","broadcasts","recovery","waitlist"]',
    features = '["Everything in Starter","600 orders a month","400 AI replies a month, about 50 buyer chats","Coupon codes with limits","Broadcasts to buyers who opted in","Abandoned cart reminders and back-in-stock alerts"]'
    where code = 'growth';

-- Pro: own WhatsApp number included.
update plans set price_monthly = 449900, order_quota = 2000, per_order_fee = 200, ai_replies = 1000,
    capabilities = '["ai","aiReply","invoices","offers","broadcasts","recovery","waitlist","courier","waManaged"]',
    features = '["Everything in Growth","2,000 orders a month","1,000 AI replies a month, about 125 buyer chats","Your own WhatsApp number included","Priority support"]'
    where code = 'pro';

-- a seller already on their own WhatsApp number keeps it, now as the add-on
update subscriptions s set wa_addon = true
    from plans p where p.id = s.plan_id and p.code in ('starter', 'growth')
    and exists (select 1 from channel_connections c where c.business_id = s.business_id
        and c.channel = 'whatsapp' and c.billing = 'partner' and c.status = 'connected');

-- autopay plans were made for the old GST-inclusive amounts
delete from razorpay_plans;
