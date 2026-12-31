# Product

<!-- impeccable:product-schema 1 -->

> Source: `product.txt` plus the owner's revamp brief (2 Oct 2026). The owner asked to skip the interview and build straight away, so every line below is drawn from those two sources. Lines marked *(inferred)* are my reading, not something the owner confirmed.

## Platform

web

## Users

- **Sellers** — Instagram/WhatsApp-first D2C sellers in India (fashion, jewellery, home decor, boutiques, reseller hubs). They run the business from a phone, often late at night, between DMs. The seller app is their daily tool. Since 21 Nov 2026 this also covers businesses that sell a **service** rather than a parcel (trips, events, transport, classes, repairs, bookings), or both: each business says what it sells, and the app and the assistant word themselves to match.
- **Buyers** — anyone who taps a seller's link inside the Instagram or WhatsApp in-app browser. They don't sign up; phone OTP is their only identity. Most are on mid-range Android phones over 4G *(inferred)*.
- **CartHedge staff** — support, sales and ops, working in the platform admin console on a laptop *(inferred)*.
- **Visitors** — prospective sellers on the marketing site who are deciding whether to start the 14-day trial.

## Product Purpose

CartHedge is an AI sales assistant, an order desk and an instant storefront for sellers who sell in the chat. It replies to every buyer DM within seconds, in the buyer's own language, using the seller's real catalog. It collects the order and confirms it inside the chat, then keeps the buyer updated on that same chat. One branded link handles browsing, checkout, payment and tracking. Success means the seller stops living in the inbox and loses fewer sales and COD refusals.

## Positioning

The DM stays the shop. Competitors move the buyer off to a website; CartHedge works on the conversation itself. It answers, sells and closes inside the chat, and the storefront supports that conversation. Marketing must not sell the AI alone (owner, 26 Dec 2026): the online store, order board, returns, GST invoices and reports are shown with equal weight next to it. Money settles in the seller's own Razorpay account and never passes through CartHedge.

## Operating Context

- The core loop: DM → AI reply → order summary in the chat → buyer says "haan" → order placed or drafted → prepaid link or COD confirmation → kanban board (new → confirmed → packed → shipped → delivered / rto / cancelled) → automatic status updates on the same chat.
- Three alternative entry points that end on the same order board: AI desk, share link (product / cart / custom), and storefront.
- Chats are in Hinglish, Hindi, English and regional scripts.
- Buyer pages open inside the IG/WA in-app browsers, where `backdrop-filter` is expensive and the viewport is a phone.

## Capabilities and Constraints

- Works on Instagram DMs and on the seller's own WhatsApp number (live 31 Dec 2026; the seller keeps the WhatsApp Business app, CartHedge pays Meta through YCloud). AI auto-reply, chat parsing into orders, auto-confirm (optional, off by default), handover to the seller, and pause/resume per chat. Seller-set voice (tone, reply language, emoji, aap/tum), store policies and word-for-word FAQ answers, business hours with an away message, seller-chosen handoff topics and amount, per-product details and size charts, and a practice chat.
- Order board with list-view bulk actions (status, packing slips, pick list, cancel), returns tab and dropped checkouts; products with up to three option groups of any kind (size × colour, storage, finish…), each combination with its own price, SKU and stock and photos per choice, plus details, size chart, label details (MRP, country of origin, maker/packer/importer), HSN and GST rate; bulk import from an Excel or CSV sheet for products and services (sizes, colours, stock, photos matched by file name, a preview before saving, safe to upload again), offers with usage limits, reseller pricing, waitlists, links (with QR codes), customer ledger (with DPDP erase and each buyer's WhatsApp-offers consent record), broadcasts that reach only buyers who said yes (unticked checkout box, order page, START/STOP on WhatsApp, a stop link in every offer), insights and analytics, billing.
- After-sales: return and exchange requests (reason, photos), approve → pick up → receive (stock back on receipt) → complete, replacement orders linked to the original, refunds (Razorpay through the seller's keys, or UPI/bank/cash), credit notes.
- Money: GST invoices (tax invoice / bill of supply / invoice, CGST+SGST or IGST by place of supply, HSN, financial-year numbering, buyer GSTIN, per-invoice overrides); checkout charges (COD charge, online-payment discount, free delivery above, COD ceiling) priced by one server function.
- Seller alerts for new orders, returns, cancellations and chats needing them — WhatsApp, email and device push, plus a live in-app toast.
- Team logins (27 Dec 2026): the owner gives each helper their own login, by a link they share or a password they set; a role (packing, chat helper, manager, admin, CA) or eight switches decide what it opens, enforced by the API. Buyers' numbers can be hidden from a helper. Helpers use one device, the owner and admins one phone and one computer. An activity log keeps who did what for a year. Two people changing the same thing are told about each other instead of overwriting. Logins per plan: Starter owner only, Growth 2 helpers, Scale 2 admins and 4 helpers, Pro 2 admins and 8 helpers, a view-only CA login free on each.
- Account: change password (signs out other devices), data export, deletion with a 30-day restore window.
- Services (enquiry mode, 21 Nov 2026): a catalog item is a product or a service. A service has a fixed price, a starting price or "price on request", a unit ("per person"), details, options, and up to 8 questions the seller writes ("Event date", "Number of guests"). The assistant answers from those, asks the questions, and hands the owner an enquiry with a recap card in the chat; it never confirms a date or a booking and never states a price that is on request. Enquiries page: new → contacted → quoted → won → lost, quote sent on the buyer's chat, call/WhatsApp, notes, add by hand, delete on request. A service can never enter an order, a checkout link or a cart; its store page offers "Ask on WhatsApp / Message on Instagram". Marketing has a `/services` page. Design and as-built notes: `docs/superpowers/specs/2026-11-16-services-support-design.md`.
- Buyer storefront, link checkout with a coupon box and server-quoted totals, phone OTP, UPI intent / card / COD with an optional token payment, COD confirmation page, store policies page, and an order page with tracking and self-service (cancel, change address, return or exchange, refunds) behind a one-time code.
- Subscription autopay (Razorpay) and a CartHedge GST invoice for every subscription payment.
- Admin: MRR/GMV overview, AI spend per seller, businesses (with a read-only, audited "view as seller" support session and account restore), plans (capabilities), plan requests, payments with invoice numbers, site content and CartHedge's invoice identity.
- The 2 Oct 2026 revamp was UI only. The 3 Oct feature build added the backend and one migration (`0015`); its rules and progress are in `docs/FEATURE-BUILD.md`.
- All money is in paise and always renders through `MoneyText` / `formatPaise`.

## Brand Commitments

- Name: CartHedge. Logo: an open jade ring cradling a cart with two gold coin-wheels (`LogoMark`), coloured by tokens.
- The owner's brief makes these binding:
  - iOS-style glassmorphism as the primary material (blur, thin translucent borders, layered depth). Light mode is frosted white glass; dark mode is smoked obsidian glass.
  - Neo-grotesque or geometric sans type with tight tracking.
  - No neon accents, no floating gradient orbs, and no rows of three symmetric icon cards.
  - The site must not lead with RTO. RTO is one feature; auto-reply, auto-parsing and auto-confirm carry equal weight.
  - App-like on mobile across every surface.
  - Micro-parallax, 3D hover tilt on the main CTAs, typing indicators, strikethrough status transitions, and custom skeleton and vector loaders instead of spinners.

## Evidence on Hand

- Product photography: `frontend/public/demo/*.webp` (kurti, jhumka, juttis, cushion, chikankari, auth-seller).
- Marketing stats, testimonials and FAQs come from `site_settings` via `/api/v1/site`. The fallback copy lives in `frontend/src/strings/marketing.ts`; those testimonials are seed content, not verified customer quotes.
- Plan prices are live from `/api/v1/plans`.
- No real customer logos, press, or measured benchmarks exist. Don't invent any.

## Product Principles

1. **The chat is the shop.** Show the conversation doing the work before showing any dashboard.
2. **Seller in control.** The AI answers, but the seller approves, pauses and takes over. Every automation is visible and reversible.
3. **Zero buyer friction.** No signup, no app. Phone OTP only, inside the in-app browser.
4. **Rupees, not features.** Value is stated in money kept and orders closed.
5. **Phone first.** Every surface has to work one-handed on a phone before it works on a desktop.

## Accessibility & Inclusion

- WCAG AA contrast in both themes. Respect `prefers-reduced-motion` and `prefers-reduced-transparency`.
- Touch targets of 44px or more, and inputs at 16px or larger on mobile so iOS doesn't zoom.
- Buyer pages must stay fast on mid-range Android phones inside in-app browsers *(inferred from the existing performance notes in the code)*.
