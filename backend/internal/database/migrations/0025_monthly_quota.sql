-- Quotas are monthly, but a seller can be paid up for longer: a plan bought
-- during the trial, or renewed weeks early. Such a period is closed every 30
-- days and a new one starts (plan.RollPeriods); what the closed months owe for
-- orders above the quota waits here for the next renewal.
alter table subscriptions
    add column past_over_orders int not null default 0,
    add column past_over_fee int not null default 0; -- paise, before GST
