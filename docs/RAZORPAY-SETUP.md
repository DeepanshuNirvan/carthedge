# Razorpay go-live: the last piece

CartHedge's own Razorpay account bills sellers for plans (Starter / Growth / Pro, autopay).
Buyer money never touches it: each seller connects their **own** Razorpay or UPI ID.

Razorpay changes dashboard labels now and then. If a menu name below differs, use the
search box at the top of the Razorpay Dashboard with the same words.

---

## 0. Before you start (have these ready)

| Item | Notes |
|---|---|
| PAN (yours) | Must match the name on the bank account |
| Aadhaar-linked mobile | The one in your CKYC record avoids video KYC |
| Bank account + IFSC | **Savings account in your own name works** if you sign up as an individual / unregistered business ("I don't have GST"). A current account is only needed if you register as a company/partnership or later want one |
| Website live | `https://carthedge.in` with Privacy, Terms, **Refund & cancellation**, Contact (with a postal address) and Pricing pages. Razorpay checks these |
| GSTIN | Only if you are GST-registered. Without it, pick "I don't have GST" |

**Before KYC, fix the website gaps Razorpay looks for** (from GO-LIVE A2):
- [ ] Terms: add a *Refund & cancellation for CartHedge subscriptions* section (cancel = no renewal, access till period end; no pro-rata refund; overage billed at renewal; refund for duplicate/erroneous charges within 7 days).
- [ ] Admin → Site content → contact: add a postal address.

---

## 1. Create the account and finish KYC (≈15 min + 3–4 working days review)

1. Go to `https://dashboard.razorpay.com/signup` → sign up with **carthedgeofficial@gmail.com** (brand account, not personal Gmail) and your mobile.
2. Business type: **Individual / Unregistered** to go live fastest (PAN + Aadhaar + savings account). *Proprietorship* needs two business proofs (Udyam + Shop & Establishment, GST, IEC or a postpaid bill **in your name**). Individual → Proprietorship can be changed later by a support ticket because the PAN stays the same (Help & Support → raise a request; 2–3 working days); confirm with support before relying on it.
3. Business category: **Software / SaaS** (IT services). Sub-category closest to "SaaS".
4. Website: `https://carthedge.in`.
5. Business description, in plain words: *"Subscription software (SaaS) for Instagram/WhatsApp sellers: AI order desk, storefront and invoices. We charge monthly plans of ₹499–₹2,999."*
6. KYC: PAN → Razorpay fetches identity from CKYC. If it fails, upload PAN + do the video KYC it asks for.
7. Bank details: account number + IFSC of your savings account → Razorpay sends ₹1 (penny drop) to verify the name.
8. GST: choose **"I don't have GST"** unless you have one.
9. Submit. Watch your email for questions; reply fast (delays mostly come from unanswered emails).

While review runs, everything below can be prepared in **Test Mode** (top-right toggle).

---

## 2. Turn on what CartHedge uses (after activation)

1. **Payment capture → Automatic**: Account & Settings → *Payments and refunds* → **Capture and refund settings** → Payment Capture must read **AUTOMATIC CAPTURE** (it is the default; checked 21 Dec 2026: already on). Leave *Default Refund Speed* on **Normal** (Instant costs a fee).
   *Why:* CartHedge treats a verified checkout as paid; manual capture would refund money after 5 days.
2. **Subscriptions**: left menu → *Subscriptions*. If it says "request access" / "not enabled", click it, or raise a ticket: Dashboard → **Help & Support → Raise a request** → "Enable Subscriptions and UPI AutoPay / e-mandate (card recurring) for my account. Use case: monthly SaaS plans."
3. **UPI AutoPay**: Account & Settings → **UPI/QR** shows whether recurring is on. Card recurring (e-mandate) is enabled per method by Razorpay support in the same request.
4. Methods: Account & Settings → Payment methods: keep UPI, cards, netbanking on.

---

## 3. Live API keys → the server

1. Switch the dashboard to **Live Mode** (top-right toggle).
2. Account & Settings → **API Keys** → *Generate Live Key*. Copy **Key ID** (`rzp_live_…`) and **Key Secret** (shown once; save it in your password manager).
3. On the Lightsail box, edit `~/carthedge/deploy/.env`:
   ```
   RAZORPAY_KEY_ID=rzp_live_xxxxxxxxxxxx
   RAZORPAY_KEY_SECRET=xxxxxxxxxxxxxxxxxxxx
   RAZORPAY_WEBHOOK_SECRET=<new random value, step 4>
   ```
   Generate the webhook secret: `openssl rand -hex 24`.

---

## 4. Webhook (how autopay renewals and missed payments arrive)

1. Live Mode → Account & Settings → **Webhooks** → *Add new webhook*.
2. Webhook URL: `https://carthedge.in/webhooks/razorpay`
3. Secret: the same value as `RAZORPAY_WEBHOOK_SECRET`.
4. Alert email: carthedgeofficial@gmail.com.
5. Tick these events (search box helps):
   `payment.captured`, `subscription.authenticated`, `subscription.activated`, `subscription.charged`,
   `subscription.pending`, `subscription.halted`, `subscription.cancelled`, `subscription.completed`, `subscription.resumed`
6. Save. (Do the same in Test Mode with a test secret only if you test there.)

---

## 5. Deploy and clean the test leftovers

On the server:
```bash
cd ~/carthedge && git pull
sudo docker compose -f deploy/docker-compose.prod.yml --env-file deploy/.env up -d --build
sudo docker compose -f deploy/docker-compose.prod.yml logs app --tail 50
```
- The log must **not** show `RAZORPAY_KEY_ID is a test key`.
- Migrations 0022 (Shiprocket copy) runs by itself at boot.

Then, once, in the database:
```bash
sudo docker compose -f deploy/docker-compose.prod.yml exec postgres psql -U carthedge carthedge
```
```sql
delete from razorpay_plans;   -- plan ids cached from test keys; autopay fails without this
update subscriptions set autopay='', razorpay_subscription_id='', autopay_plan='' where razorpay_subscription_id <> '';
select code, name, email from businesses where razorpay_key_id like 'rzp_test_%';  -- ask these sellers for Live keys
\q
```

---

## 6. Billing identity (shows on every invoice you issue)

Admin (`/admin`) → Site content → **Billing identity**: legal name (your name or brand), address, state.
GSTIN only if registered. **If you are not GST-registered, set GST rate to 0**, otherwise invoices show 18% GST you are not allowed to collect.

---

## 7. Live money test (real money, ~20 min, refund afterwards)

1. Incognito → `https://carthedge.in` → Pricing → **Or buy Starter now** → sign up a fresh seller (a second mobile number).
2. Prompt shows ₹499 → **Pay** → pay with your own UPI.
3. Check: Billing shows **Starter · Active**, end date = the one the prompt showed; an invoice under "Payments and invoices"; Admin → Payments lists it; Razorpay Dashboard → Transactions → Payments shows it *captured*.
4. Billing → **Turn on autopay** → approve the UPI AutoPay mandate in your UPI app → Billing says "Autopay is on". Razorpay → Subscriptions shows it *active*.
5. Turn autopay off → Razorpay shows it *cancelled*.
6. Refund: Razorpay → Transactions → Payments → the payment → **Issue refund** (full).
7. Webhook check: Razorpay → Webhooks → your webhook → recent deliveries should be **200**.

Buyer side (on your own store, seller = you):
1. Settings → Payments: add your own **live** keys (or just a UPI ID).
2. Place a ₹1–10 order from your phone → pay → order shows *paid* → refund it from the order.

---

## 8. Money flow and fees (what to expect)

- Razorpay charges ~2% per domestic payment (+18% GST on the fee); UPI pricing can differ by plan — check *Account & Settings → Pricing*.
- Settlement: T+2 working days by default into the bank account from step 1 (Settlements tab).
- Taxes: income from plans is your business income; register for GST once turnover crosses the threshold (₹20 lakh for services), then add the GSTIN in step 6.

## 9. If something fails

| Symptom | Where to look |
|---|---|
| Seller pays, plan not extended | Razorpay → Webhooks → deliveries (non-200?); app log `subscription webhook failed` |
| "Could not start autopay" | Subscriptions not enabled (step 2), or `razorpay_plans` not cleared (step 5) |
| Seller can't save keys | They pasted Test keys; production refuses `rzp_test_` |
| Activation stuck | Reply to Razorpay's email; Help & Support → raise request |
