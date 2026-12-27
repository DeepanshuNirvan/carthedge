-- Team logins: helpers with their own login and permissions, one device each,
-- and a record of who did what.
-- Design: docs/superpowers/specs/2026-12-27-team-logins-design.md

-- Everyone a shop gives a login to. The owner stays on the businesses row.
create table staff (
    id uuid primary key default gen_random_uuid(),
    business_id uuid not null references businesses(id) on delete cascade,
    name text not null,
    phone text not null, -- 10 digits, what they log in with
    role text not null check (role in ('admin', 'manager', 'packer', 'chat', 'accountant', 'custom')),
    -- which of the plan's logins this one uses up
    seat text not null generated always as (case role when 'admin' then 'admin' when 'accountant' then 'accountant' else 'helper' end) stored,
    perms text[] not null default '{}',
    hide_phones boolean not null default false,
    paused boolean not null default false,
    password_hash text not null default '', -- empty until they open their link
    invite_hash text not null default '',   -- sha256 of the link's token
    invite_expires_at timestamptz,
    rev int not null default 0, -- an edit names the one it started from
    created_at timestamptz not null default now(),
    updated_at timestamptz not null default now()
);
create unique index staff_business_phone_key on staff (business_id, phone);
create index idx_staff_phone on staff (phone);
create unique index staff_invite_key on staff (invite_hash) where invite_hash <> '';

-- One row per person and device slot. A new login replaces the row, which is
-- what signs the earlier device out.
create table login_sessions (
    person uuid not null, -- the staff row, or the business itself for its owner
    slot text not null,   -- owner and admins: phone | computer; everyone else: one
    id uuid not null,
    business_id uuid not null references businesses(id) on delete cascade,
    device text not null default '',
    ip text not null default '',
    created_at timestamptz not null default now(),
    last_seen_at timestamptz not null default now(),
    primary key (person, slot)
);
create index idx_login_sessions_business on login_sessions (business_id);

-- Who did what. Only ever added to; rows go after a year. staff_id has no
-- foreign key, so the record outlives the helper it names.
create table activity (
    id bigint generated always as identity primary key,
    business_id uuid not null references businesses(id) on delete cascade,
    staff_id uuid, -- null = the owner
    actor text not null,
    role text not null,
    action text not null, -- order.status, product.update, team.add ...
    target_id text not null default '',
    target text not null default '', -- CH-AB12, Red kurti
    detail jsonb not null default '{}',
    ip text not null default '',
    device text not null default '',
    created_at timestamptz not null default now()
);
create index idx_activity_business on activity (business_id, id desc);
create index idx_activity_staff on activity (business_id, staff_id, id desc);
create index idx_activity_target on activity (business_id, target_id, id desc) where target_id <> '';
create index idx_activity_age on activity using brin (created_at);

-- the order's own history and the chat say who, too ('' = buyer or CartHedge)
alter table order_events add column actor text not null default '';
alter table conversation_messages add column sent_by text not null default '';

-- phone alerts go to the person who turned them on, for as long as that login lives
alter table push_subscriptions
    add column person uuid,     -- null = the owner, from before team logins
    add column session_id uuid; -- null = a login from before team logins

-- an edit names the version it started from, so two people cannot overwrite each other
alter table products add column rev int not null default 0;
alter table offers add column rev int not null default 0;

-- logins a plan includes: admins count the owner. A CA login is free on every plan.
alter table plans
    add column admin_seats int not null default 1,
    add column staff_seats int not null default 0;
update plans set staff_seats = 2 where code = 'growth';
update plans set admin_seats = 2, staff_seats = 4 where code = 'scale';
update plans set admin_seats = 2, staff_seats = 8 where code = 'pro';

update plans set features = features || '["A free view-only login for your CA"]'::jsonb where code = 'starter';
update plans set features = features || '["2 helper logins: you choose what each one sees", "Activity log: who did what"]'::jsonb where code = 'growth';
update plans set features = features || '["A second admin and 4 helper logins"]'::jsonb where code = 'scale';
update plans set features = '["Everything in Scale", "800 buyer chats answered by AI", "1,500 orders a month", "A second admin and 8 helper logins", "Priority support"]'::jsonb where code = 'pro';

-- the site's FAQs (same words as guides.faqs in frontend/src/strings/marketing.ts); an empty list means the page shows those
update site_settings set updated_at = now(), value = value || '[{"q": "Can my staff have their own login?", "a": "Yes, from the Growth plan. You choose what each person sees: a packing helper can see orders and not your sales. Every change is saved with their name, and one tap takes a login away. Your CA gets a free login on every plan, to read invoices and sales."}]'::jsonb
where key = 'faqs' and jsonb_typeof(value) = 'array' and jsonb_array_length(value) > 0;
