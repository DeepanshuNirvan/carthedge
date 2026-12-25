-- The home page showed content nobody measured or said: 0009 seeded three stats,
-- three testimonials and six FAQs as examples, and the page used to filter the
-- first two out by comparing their text, which broke when the wording changed.
-- Drop the seeded entries themselves; anything the owner added in admin stays.
update site_settings set updated_at = now(), value = coalesce((
    select jsonb_agg(s order by n) from jsonb_array_elements(value) with ordinality as t(s, n)
    where s->>'label' not in (
      'of COD orders refused at the door — pure RTO loss',
      'a week chasing "payment kar diya?" screenshots',
      'of orders living in chat scrolls and notebooks')), '[]')
where key = 'stats' and jsonb_typeof(value) = 'array';

update site_settings set updated_at = now(), value = coalesce((
    select jsonb_agg(s order by n) from jsonb_array_elements(value) with ordinality as t(s, n)
    where s->>'quote' not in (
      'RTO went from 27% to 9% in the first month. The COD confirm flow alone pays for the year.',
      'I used to screenshot orders into a notebook. Now the DM becomes an order in one tap.',
      'My resellers get their prices automatically. No more two price lists on WhatsApp.')), '[]')
where key = 'testimonials' and jsonb_typeof(value) = 'array';

-- The FAQs, only while they are still the seeded six (after 0022): the plan has
-- quotas and extra-order fees now, and the page asks better questions. Same
-- words as guides.faqs in frontend/src/strings/marketing.ts.
update site_settings set updated_at = now(), value = '[
  {"q": "Do my buyers need to install anything?", "a": "No. The store and checkout open in any browser, including the Instagram and WhatsApp in-app browsers. Buyers verify with a phone OTP and pay by UPI, card or COD."},
  {"q": "Will the assistant make things up?", "a": "No. Prices, sizes, stock and delivery come from your catalog and your notes. Anything it cannot answer, it checks with you, and complaints or bargaining are handed over to you."},
  {"q": "Can I stop it replying?", "a": "Yes. Auto-reply is a switch, and replying to a chat yourself (from CartHedge or the Instagram app) pauses the assistant on that chat."},
  {"q": "Where does the payment go?", "a": "Straight to your own Razorpay account or UPI. CartHedge charges a monthly plan and never takes a cut of your sales."},
  {"q": "How does it cut COD refusals?", "a": "Before a COD order ships, the buyer re-confirms the exact order, optionally with a small UPI token. Buyers who refuse often are marked in your customer list."},
  {"q": "What happens after the trial?", "a": "Pick a plan inside the app. Until then your data stays safe and the store simply pauses."},
  {"q": "What counts as an order or an AI reply?", "a": "Every order your store takes counts, from chats, links or the storefront, except cancelled ones. An AI reply is one answer the assistant sends a buyer; reading a chat into an order draft counts half. Billing shows both, live."},
  {"q": "What if I go over my plan?", "a": "Orders keep coming in. Each extra order costs ₹2, added to your next renewal, and on Starter and Growth never more in total than moving up a plan. When AI replies run out, the assistant keeps drafting orders for a while, then waits until you top up or renew."}
]'
where key = 'faqs' and value = '[
  {"q": "Do my buyers need to install anything?", "a": "No. The storefront and checkout open in any browser — including the Instagram and WhatsApp in-app browsers. Buyers verify with a phone OTP and pay by UPI, card or COD."},
  {"q": "How does CartHedge cut RTO?", "a": "Before a COD order ships, the buyer confirms intent on WhatsApp — optionally with a small token payment. Serial refusers get flagged in your ledger, so you decide who still gets COD."},
  {"q": "Does it work with my courier?", "a": "Yes, any courier you already use. Add the courier name and tracking id when an order ships: the buyer gets both on WhatsApp and sees them on the order page."},
  {"q": "Where does the payment go?", "a": "Straight to your Razorpay account or UPI. CartHedge charges a flat monthly plan — we never take a cut of your sales."},
  {"q": "Can I import my existing catalog?", "a": "Yes — bulk CSV or JSON import with a mapping preview, including variants and reseller prices."},
  {"q": "What happens after the trial?", "a": "Pick a plan inside the app. If you wait, your data stays safe — the store just pauses until you subscribe."}
]'::jsonb;
