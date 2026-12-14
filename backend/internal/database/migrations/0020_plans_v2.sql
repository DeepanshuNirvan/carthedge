-- Plans v2 (docs/market-research/PRICING-PLAN.md, applied 22 Nov 2026).
-- The assistant is in every paid plan, so each plan carries a monthly AI
-- allowance: past it the assistant stops replying on its own and drafts orders
-- for the seller instead, which keeps the AI bill inside the plan's price.
-- Overage is a flat ₹2 an order. Prices include GST, as checkout charges them.
-- Test plans come off the public list (their subscribers keep their rows).

alter table plans add column ai_replies int not null default 0; -- per IST month; 0 = no cap

update plans set price_monthly = 49900, order_quota = 150, per_order_fee = 200, ai_replies = 300,
    capabilities = '["ai","aiReply","invoices"]',
    features = '["150 orders a month, then ₹2 an order","AI replies to 300 DMs a month","Storefront, share links and order board","COD confirmation and WhatsApp updates","GST invoices, returns and customer ledger"]'
    where code = 'starter';

update plans set price_monthly = 129900, order_quota = 600, per_order_fee = 200, ai_replies = 2000,
    capabilities = '["ai","aiReply","invoices","offers","broadcasts","recovery","waitlist"]',
    features = '["Everything in Starter","600 orders a month, then ₹2 an order","AI replies to 2,000 DMs a month","Coupon codes with limits","Broadcast drops to buyers who opted in","Abandoned cart reminders and back-in-stock lists"]'
    where code = 'growth';

update plans set price_monthly = 299900, order_quota = 2500, per_order_fee = 200, ai_replies = 6000,
    capabilities = '["ai","aiReply","invoices","offers","broadcasts","recovery","waitlist","courier","waManaged"]',
    features = '["Everything in Growth","2,500 orders a month, then ₹2 an order","AI replies to 6,000 DMs a month","Courier handoff through Shiprocket","Priority support"]'
    where code = 'pro';

update plans set active = false where code like 'qa%';
