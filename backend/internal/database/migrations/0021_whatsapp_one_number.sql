-- One WhatsApp number belongs to one store. unique (channel, external_id)
-- already holds for Meta's phone_number_id, but the same number signed up
-- again gets a new id under a new WhatsApp account, so the number itself is
-- unique too. Numbers are stored in E.164; '' (old manual connections) is
-- exempt.
create unique index idx_channel_whatsapp_phone on channel_connections (phone)
    where channel = 'whatsapp' and phone <> '';

-- Sellers connect their own WhatsApp on every paid plan, and CartHedge pays
-- Meta for it (through YCloud): a small shop's messages cost about ₹15 a
-- month, inside every plan's price. Replies stay capped by ai_replies.
update plans set capabilities = capabilities || '["waManaged"]'::jsonb
    where code in ('starter', 'growth') and not capabilities ? 'waManaged';
