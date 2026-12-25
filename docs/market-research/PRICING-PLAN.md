# CartHedge pricing plan (v3, 22 Dec 2026)

Replaces v2 (5 Oct 2026). Built in migration `0023_plans_v3`. Why it changed:

- The owner moved the assistant to a premium model (gpt-4.1, or gpt-5.1 with reasoning off). That costs about **₹1.30 an AI reply** (two model calls, ≈6,200 input and 380 output tokens, some of it cached, ₹96 to the dollar plus card markup), against ≈₹0.25 on gpt-4.1-mini. v2's allowances (300 / 2,000 / 6,000 replies) lost money at full use on the premium model.
- v2 prices included GST, so ₹499 earned ₹423. Every Indian competitor quotes before GST.
- "AI replies to 300 DMs" was wrong: the meter counts answers, not chats.
- Each order sends up to 8 WhatsApp messages (OTP, placed, COD confirm, confirmed, packed, shipped, delivered, seller alert) at ₹0.115 each: about ₹0.60 an order across chat and storefront orders.

## 1. Plans (prices before GST, 30-day periods)

| Plan | ₹/month | ≈ per day | Orders | AI replies | Own WhatsApp number | Extras |
|---|---|---|---|---|---|---|
| **Starter** | 799 | 27 | 150 | 250 (≈30 chats) | add-on ₹599 | storefront, links, order board, COD confirm, GST invoices, returns, customer list |
| **Growth** (recommended) | 1,399 | 47 | 600 | 400 (≈50 chats) | add-on ₹599 | + coupons, broadcasts, cart reminders, back-in-stock |
| **Pro** | 4,499 | 150 | 2,000 | 1,000 (≈125 chats) | included | + priority support |

- Extra orders: **₹2 each + GST**, billed at renewal, **capped at the price gap to the next plan** (Starter at most ₹600, Growth at most ₹3,100; Pro uncapped).
- Trial: 30 days on Pro, no card, **AI capped at 200 replies** (`TRIAL_AI_REPLIES`).
- Top-ups (one-time, + GST): **500 AI replies ₹899** (never expire, spent after the plan's), **1,000 WhatsApp offer messages ₹1,199** (Growth and Pro; one per offer, cart reminder or back-in-stock note).
- GST is added at checkout only once CartHedge's GSTIN is saved in admin; until then prices are charged as listed and the invoice carries no tax.

## 2. What is counted, exactly

- **Order**: every order created in the period, from any source (chat, link, storefront, AI desk, by hand), except cancelled ones and exchange replacements. Unpaid online orders cancel after 48 h and stop counting. A period starts where the last payment's overage count stopped, so every order is billed once and only once.
- **AI reply**: an answer the assistant sends a buyer = 1. Reading a chat into an order draft or an enquiry, the seller's own AI desk tools (paste a chat, draft a reply) = ½. A practice-chat answer = 1. A failed model call or a quality retry costs the seller nothing. Counted per billing period on the subscription row (`ai_used`, half-replies), not per calendar month.
- **When AI replies run out**: auto-replies stop, chats still become drafts for another 20% of the plan (the grace), then the assistant stops reading chats too. Alerts go out at 80% and at the stop; a top-up turns it back on at once.
- **Live**: Billing and the Dashboard widget show orders, AI replies, bought replies and offer messages left; they update on every order and AI reply (server event `usageChanged`) and every minute.

## 3. Unit economics at full use (the worst case)

Costs: AI ₹1.30 a reply; ₹0.60 of WhatsApp an order; gateway 2.36% of the GST-inclusive charge; ₹70 support/infra a seller (₹150 on Pro); YCloud $300/month spread at ≈₹300 a WhatsApp seller once there are more than 20 (free below that); service replies on the seller's own number ₹0.12 each with no free tier assumed.

| | Revenue | Cost at full use | Margin |
|---|---|---|---|
| Starter | ₹799 | 22 + 70 + 90 + 325 = ₹507 | 37% |
| Growth | ₹1,399 | 39 + 70 + 360 + 520 = ₹989 | 29% |
| Pro (WhatsApp included) | ₹4,499 | 125 + 150 + 1,200 + 1,300 + 300 + 240 = ₹3,315 | 26% |
| WhatsApp add-on | ₹599 | 300 + ≈110 + 17 = ₹427 | 29% |
| 500 AI replies | ₹899 | 650 + 25 = ₹675 | 25% |
| 1,000 offer messages | ₹1,199 | ≈894 (Meta ₹0.8631 + forex) + 33 = ₹927 | 23% |

**Measured on 25 Dec 2026** (25 real calls, a shop of 93 products, so prompts near their largest: 5,500 tokens in and 60 to 75 out a call, two calls a reply, ₹99.5 to the dollar):

| Model | ₹ an AI reply | Starter | Growth | Pro | 500 replies |
|---|---|---|---|---|---|
| planned above | 1.30 | 37% | 29% | 26% | 25% |
| `gpt-4.1` (off on 14 Jan 2027) | 2.28 | 6% | 1% | 4% | loses money |
| `gpt-4.1-mini` (live today, off on 14 Jan 2027) | 0.44 | 64% | 54% | 46% | 73% |
| `gpt-6-luna`, reasoning off (OpenAI's replacement) | 0.12 | 74% | 63% | 53% | 91% |

So the prices hold with room to spare, and the AI allowance is now the tight part, not the cost: Starter's 250 replies are about 30 chats for 150 orders. On `gpt-6-luna` every plan could give 1,500 replies and still clear 50% at full use.

At typical use (about 40% of each allowance) every plan clears 60%. On gpt-5.1 with good prompt caching a reply costs ≈₹0.80 and the margins above rise by 10 to 25 points. Measure the real figure in Admin → AI usage (now prices cached tokens) after a month and adjust allowances, not prices, first.

## 4. Against the market (Dec 2026, list prices before GST)

- WhatsApp platforms without an order desk: AiSensy ₹1,500, Gallabox ₹2,399, Interakt ₹2,799 (+ ₹3,000 for its AI agent), WATI ₹2,999, DoubleTick ₹3,000+, all plus a per-message markup (₹0.96 to ₹1.09 a marketing message).
- Instagram DM bots (keyword replies, not AI selling): ₹99 to ₹1,199.
- Storefronts: Dukaan ₹299 to ₹999 + 1 to 4% an order; Instamojo ₹6,999/yr + 2% + ₹3; Shopify ≈₹1,994 + 2%.
- COD confirmation: Shiprocket Engage ₹2.49 to ₹4.99 an order.
- Meta's own Business Agent: free in the app, or ≈₹4 a conversation on the API.

The same job assembled from those (WhatsApp platform + AI add-on + storefront + COD tool) costs ₹6,800+ a month. Growth at ₹1,399 + GST is the pitch.

## 5. The pitch to a seller

- "Your DMs answered in Hindi, Hinglish and English while you sleep, orders written down, COD re-confirmed, GST invoices done: ₹47 a day."
- "No cut of your sales, ever. Money goes straight to your Razorpay."
- "Extra orders never cost more than the next plan. You see every count live in Billing."
- "30 days free on Pro, no card."

## 6. Not built (decide later)

Yearly billing (2 months free), a Free plan after the trial, staff logins, the agency partner plan, a seller-set overage ceiling below the plan gap. Overage owed by a seller who never renews is not collected (bounded by the cap on Starter and Growth).

Sources: `reports/CartHedge pricing market research.md`, `research_notes/…/cost_to_serve_model.md`, and the 22 Dec web pass (WhatsApp India rates, competitor price pages, OpenAI pricing for gpt-4.1 and gpt-5.1).
