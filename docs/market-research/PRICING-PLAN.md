# CartHedge pricing plan (v4, 26 Dec 2026)

Replaces v3 (22 Dec 2026, in git history). Built in migration `0028_plans_v4`. Why it changed:

- Sellers think in buyers, not in AI replies. The plan now counts **buyer chats**.
- v3's Starter gave about 30 chats for 150 orders, so the AI ran out long before the orders did. On `gpt-6-luna` a reply costs about ₹0.12, so the allowances could grow.
- The jump from Growth (₹1,399) to Pro (₹4,499) had nothing in between. **Scale** fills it.
- The extra-order cap made a busy Growth seller cheaper than Pro. It is gone: ₹2 an order, no cap.

## 1. Plans (before 18% GST, 30-day periods)

| | Starter | Growth (recommended) | Scale | Pro |
|---|---|---|---|---|
| Price | ₹799 | ₹1,499 | ₹2,999 | ₹4,499 |
| With GST | ₹943 | ₹1,769 | ₹3,539 | ₹5,309 |
| Buyer chats answered by AI | 100 | 300 | 500 | 800 |
| Orders | 150 | 400 | 800 | 1,500 |
| Own WhatsApp number | +₹699 | +₹699 | included | included |
| Coupons, AI shares live offers | no | yes | yes | yes |
| Can buy offer packs | no | with own number | yes | yes |
| Priority support | no | no | no | yes |

Every plan has Instagram replies, store page, COD confirmation, returns, GST invoices and WhatsApp order updates. Bigger than Pro: a custom plan.

**Extras**

| Extra | Price | Lasts |
|---|---|---|
| Own WhatsApp number, with 50 more chats | ₹699 a month | the period |
| 50 / 200 / 500 chats | ₹299 / ₹999 / ₹2,449 | 12 months |
| 500 / 1,000 offer messages (switched off, `OFFERS_ENABLED`) | ₹699 / ₹1,299 | 90 days |
| Extra order | ₹2 | added to the next renewal, no cap |

**Trial:** 14 days of Scale, no card, 40 chats, 50 orders, own WhatsApp number allowed, no offer packs.

## 2. What is counted, exactly

- **Order**: every order created in the period, from any source, except cancelled ones and exchange replacements. Each is billed once and only once. Trial orders above 50 are added, at ₹2 each, to the first plan bought.
- **Chat**: one buyer, up to 12 AI replies within 3 days, on Instagram or WhatsApp. The 13th reply, or a reply after 3 days, opens a second chat. Reading a chat into a draft or an enquiry is half a reply. Practice answers and the AI Desk tools share chats of their own, 12 answers each. Replies the seller types, failed model calls and quality retries cost nothing.
- **Order of use**: the plan's chats first, then packs, the one ending soonest first. Plan chats do not carry over.
- **When chats run out**: chats already open are finished, new ones get no reply, orders are still drafted for another 20% of the plan, then the assistant stops. Alerts at 80% and at the stop.
- **Offer message**: one for each broadcast message, cart reminder or back-in-stock alert WhatsApp accepts, only to buyers who opted in, given back if refused.
- **WhatsApp updates**: at most 5 for an order. COD reminders and "packed" stop at 3, so shipped and delivered always fit. Refund notices always go.

## 3. Worst case, everything used

Assumes ₹0.25 a reply (twice the measured cost of `gpt-6-luna`) and all 12 replies used in every chat.

| | Starter | Growth | Scale | Pro |
|---|---|---|---|---|
| Left after costs | ₹377 | ₹299 | ₹661 | ₹567 |

Fixed costs (server, support, about ₹4,500 a month) come out of this. Measure the real cost in Admin → AI usage after a month and adjust allowances, not prices, first.

## 4. Existing sellers

Running plans keep their order quota until renewal and get the larger chat allowance at once. Bought AI replies became chats at 8 replies a chat, rounded up, and never expire. Autopay set up at an old price keeps charging that price until the seller sets it up again (logged as "autopay charge below the current price").

## 5. Not built (decide later)

Yearly billing, a Free plan after the trial, staff logins, the agency partner plan.
