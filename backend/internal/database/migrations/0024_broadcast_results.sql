-- What became of every message in a broadcast, so the seller sees who it
-- reached and why the rest failed, a restart picks up where it stopped, and
-- no buyer ever gets the same drop twice.
create table broadcast_recipients (
    broadcast_id uuid not null references broadcasts(id) on delete cascade,
    customer_id uuid not null references customers(id) on delete cascade,
    status text not null default 'queued', -- queued | sending | sent | delivered | failed | skipped
    reason text not null default '',       -- why it failed or was skipped, in the seller's words
    primary key (broadcast_id, customer_id)
);
create index idx_broadcast_queue on broadcast_recipients (broadcast_id) where status = 'queued';
create index idx_broadcast_recipients_customer on broadcast_recipients (customer_id);

-- why the whole drop stopped early ('' = it ran to the end)
alter table broadcasts add column stop_reason text not null default '';
create index idx_broadcasts_due on broadcasts (scheduled_at) where status = 'scheduled';
create index idx_broadcasts_sending on broadcasts (updated_at) where status = 'sending';

-- Paid offer messages WhatsApp has accepted but not yet reported on. The row
-- goes when it is delivered, or when it fails and its credit is given back,
-- so one failure can never be refunded twice.
create table offer_messages (
    wamid text primary key,
    business_id uuid not null references businesses(id) on delete cascade,
    phone text not null,
    broadcast_id uuid references broadcasts(id) on delete cascade,
    customer_id uuid references customers(id) on delete cascade,
    created_at timestamptz not null default now()
);
create index idx_offer_messages_business on offer_messages (business_id);
create index idx_offer_messages_broadcast on offer_messages (broadcast_id) where broadcast_id is not null;
create index idx_offer_messages_customer on offer_messages (customer_id) where customer_id is not null;
create index idx_offer_messages_age on offer_messages (created_at);

-- the order list, sales charts, monthly report and plan usage all read a
-- shop's orders by date; without this they walked every order it ever had
create index idx_orders_recent on orders (business_id, created_at desc, id);
create index idx_customers_recent on customers (business_id, last_order_at desc nulls last, id);
