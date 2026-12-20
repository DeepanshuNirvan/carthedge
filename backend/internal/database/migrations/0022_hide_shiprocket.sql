-- Shiprocket handoff is off until CartHedge runs a Shiprocket account: the
-- public copy stops promising it. The courier capability, the Ship endpoint
-- and internal/courier stay as they are, so turning it back on is copy only.
-- Manual courier + tracking id (every plan) is what the copy describes now.

update plans set features = features - 'Courier handoff through Shiprocket' where code = 'pro';

-- the courier FAQ, only while it still says Shiprocket (an admin edit wins)
update site_settings set value = (
    select jsonb_agg(case when f->>'a' like '%Shiprocket%'
        then jsonb_set(f, '{a}', to_jsonb('Yes, any courier you already use. Add the courier name and tracking id when an order ships: the buyer gets both on WhatsApp and sees them on the order page.'::text))
        else f end order by n)
    from jsonb_array_elements(value) with ordinality as t(f, n)),
    updated_at = now()
where key = 'faqs' and value::text like '%Shiprocket%';
