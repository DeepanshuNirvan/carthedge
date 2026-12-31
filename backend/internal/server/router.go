package server

import (
	"log/slog"
	"net/http"
	"strings"
	"time"

	"carthedge/internal/admin"
	"carthedge/internal/aftersale"
	"carthedge/internal/ai"
	"carthedge/internal/alert"
	"carthedge/internal/analytics"
	"carthedge/internal/audit"
	"carthedge/internal/auth"
	"carthedge/internal/broadcast"
	"carthedge/internal/business"
	"carthedge/internal/config"
	"carthedge/internal/customer"
	"carthedge/internal/enquiry"
	"carthedge/internal/events"
	"carthedge/internal/export"
	"carthedge/internal/httpx"
	"carthedge/internal/invoice"
	"carthedge/internal/link"
	"carthedge/internal/messaging"
	"carthedge/internal/middleware"
	"carthedge/internal/order"
	"carthedge/internal/payment"
	"carthedge/internal/plan"
	"carthedge/internal/product"
	"carthedge/internal/publicapi"
	"carthedge/internal/storage"
	"carthedge/internal/team"
	"carthedge/internal/web"

	"github.com/redis/go-redis/v9"
)

type Deps struct {
	Cfg        *config.Config
	Log        *slog.Logger
	Rdb        *redis.Client
	Auth       *auth.Handler
	CheckLogin middleware.SessionCheck
	Team       *team.Handler
	Activity   *audit.Service
	Business   *business.Handler
	Plans      *plan.Handler
	PlanSvc    *plan.Service
	Products   *product.Handler
	Links      *link.Handler
	Orders     *order.Handler
	Customers  *customer.Handler
	Enquiries  *enquiry.Handler
	Export     *export.Handler
	Analytics  *analytics.Handler
	Broadcasts *broadcast.Handler
	Invoices   *invoice.Handler
	AI         *ai.Handler
	Uploads    *storage.Handler
	Public     *publicapi.Handler
	Admin      *admin.Handler
	Messaging  *messaging.Handler
	PaySvc     *payment.Service
	Alerts     *alert.Service
	AfterSale  *aftersale.Service
	Events     *events.Bus
	Web        *web.Handler // nil in dev, where Vite serves the SPA
}

func New(d Deps) http.Handler {
	mux := http.NewServeMux()

	// every seller route says who may use it. can names the switches that open
	// it, any one of them is enough; owner is for the three things nobody else
	// does (payment details, the full export, closing the account). What a
	// person changes goes to the shop's activity log on the way out.
	signedIn := middleware.Auth(d.Cfg.JWTSecret, d.Rdb, d.CheckLogin)
	record := d.Activity.Requests(actions, quiet)
	can := func(need ...string) middleware.Middleware {
		return func(next http.Handler) http.Handler {
			return middleware.Chain(next, signedIn, middleware.Allow(need...), record)
		}
	}
	owner, admin, anyone := can(), can(middleware.AdminOnly), can(middleware.Anyone)
	adminAuthed := middleware.AdminAuth(d.Cfg.JWTSecret, d.Rdb)
	active := middleware.Middleware(d.PlanSvc.RequireActive)
	byIP := func(name string, limit int, window time.Duration) middleware.Middleware {
		return middleware.RateLimit(d.Rdb, name, limit, window, middleware.ClientIP)
	}
	byPerson := func(name string, limit int, window time.Duration) middleware.Middleware {
		return middleware.RateLimit(d.Rdb, name, limit, window, middleware.PersonKey)
	}
	byBusiness := func(name string, limit int, window time.Duration) middleware.Middleware {
		return middleware.RateLimit(d.Rdb, name, limit, window, middleware.BusinessKey)
	}

	handle := func(pattern string, fn http.HandlerFunc, mws ...middleware.Middleware) {
		if strings.Contains(pattern, "{id}") {
			fn = requireID(fn)
		}
		mux.Handle(pattern, middleware.Chain(fn, mws...))
	}

	handle("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		httpx.OK(w, httpx.M{"status": "ok"})
	})

	// auth — signup mobile verification gates the free trial, so its OTP routes
	// are rate-limited at least as hard as the buyer's
	handle("GET /api/v1/auth/store-code", d.Auth.StoreCode, byIP("storeCode", 60, time.Minute))
	handle("POST /api/v1/auth/signup/otp", d.Auth.SignupOtp, byIP("signupOtp", 5, 10*time.Minute))
	handle("POST /api/v1/auth/signup/otp/verify", d.Auth.VerifySignupOtp, byIP("signupOtpVerify", 20, 10*time.Minute))
	handle("POST /api/v1/auth/register", d.Auth.Register, byIP("register", 10, time.Minute))
	handle("POST /api/v1/auth/login", d.Auth.Login, byIP("login", 20, time.Minute))
	handle("POST /api/v1/auth/refresh", d.Auth.Refresh)
	handle("POST /api/v1/auth/logout", d.Auth.Logout)
	handle("POST /api/v1/auth/forgot-password", d.Auth.ForgotPassword, byIP("forgot", 5, time.Minute))
	handle("POST /api/v1/auth/reset-password", d.Auth.ResetPassword, byIP("reset", 10, time.Minute))

	// a helper's login link: whose it is, then their password
	handle("GET /api/v1/join", d.Auth.Invite, byIP("invite", 30, time.Minute))
	handle("POST /api/v1/join", d.Auth.Join, byIP("join", 10, time.Minute))
	handle("GET /api/v1/me", d.Auth.Me, anyone)

	// account: reachable when the plan lapsed or the account awaits deletion
	handle("PUT /api/v1/auth/password", d.Auth.ChangePassword, anyone, byPerson("changePassword", 10, time.Hour))
	handle("POST /api/v1/auth/sessions/revoke", d.Auth.EndOtherSessions, anyone, byPerson("revokeSessions", 10, time.Hour))
	handle("GET /api/v1/account/export", d.Auth.Export, owner, byBusiness("export", 5, time.Hour))
	handle("POST /api/v1/account/delete", d.Auth.DeleteAccount, owner, byBusiness("deleteAccount", 5, time.Hour))
	handle("POST /api/v1/account/restore", d.Auth.RestoreAccount, owner)

	// the people with a login to this shop, and what each of them did
	handle("GET /api/v1/team", d.Team.List, admin, active)
	handle("POST /api/v1/team", d.Team.Add, admin, active, byBusiness("teamAdd", 60, time.Hour))
	handle("PUT /api/v1/team/{id}", d.Team.Update, admin, active)
	handle("POST /api/v1/team/{id}/pause", d.Team.Pause, admin, active)
	handle("POST /api/v1/team/{id}/link", d.Team.NewLink, admin, active, byBusiness("teamAdd", 60, time.Hour))
	handle("PUT /api/v1/team/{id}/password", d.Team.SetPassword, admin, active, byBusiness("teamAdd", 60, time.Hour))
	handle("DELETE /api/v1/team/{id}", d.Team.Remove, admin, active)
	handle("GET /api/v1/activity", d.Activity.List, admin, active)
	// alerts on this device (web push)
	handle("GET /api/v1/push/key", d.Alerts.PushKey, anyone)
	handle("POST /api/v1/push/subscriptions", d.Alerts.Subscribe, anyone, byPerson("pushSubscribe", 30, time.Hour))
	handle("DELETE /api/v1/push/subscriptions", d.Alerts.Unsubscribe, anyone)
	handle("POST /api/v1/push/test", d.Alerts.Test, anyone, byPerson("pushTest", 10, time.Hour))

	// business profile & settings
	handle("GET /api/v1/business", d.Business.Get, anyone)
	handle("PUT /api/v1/business", d.Business.Update, admin)
	handle("PUT /api/v1/business/payments", d.Business.UpdatePayments, owner)
	handle("PUT /api/v1/business/ai", d.Business.UpdateAI, admin)
	// policies | ai | checkout | gst | alerts
	handle("PUT /api/v1/business/settings/{section}", d.Business.UpdateSettings, admin)

	// plans & subscription (reachable when expired, so sellers can pay)
	handle("GET /api/v1/plans", d.Plans.List)
	handle("GET /api/v1/subscription", d.Plans.Current, anyone)
	handle("GET /api/v1/subscription/quote", d.Plans.Quote, admin)
	handle("POST /api/v1/subscription/checkout", d.Plans.Checkout, admin, byBusiness("checkout", 30, time.Hour))
	handle("POST /api/v1/subscription/topup", d.Plans.Topup, admin, byBusiness("checkout", 30, time.Hour))
	handle("POST /api/v1/subscription/verify", d.Plans.Verify, admin)
	handle("POST /api/v1/subscription/cancel", d.Plans.Cancel, admin)
	handle("POST /api/v1/plans/custom-request", d.Plans.CustomRequest, admin, byBusiness("customRequest", 5, time.Hour))
	handle("GET /api/v1/subscription/invoices", d.Invoices.PlatformInvoices, admin)
	handle("POST /api/v1/subscription/autopay", d.Plans.StartAutopay, admin, byBusiness("autopay", 10, time.Hour))
	handle("POST /api/v1/subscription/autopay/verify", d.Plans.VerifyAutopay, admin)
	handle("DELETE /api/v1/subscription/autopay", d.Plans.CancelAutopay, admin)

	// catalog
	handle("GET /api/v1/products", d.Products.List, can("catalog", "orders", "chats", "offers"), active)
	handle("POST /api/v1/products", d.Products.Create, can("catalog"), active)
	handle("POST /api/v1/products/bulk", d.Products.Bulk, can("catalog"), active)
	handle("POST /api/v1/products/import/preview", d.Products.ImportPreview, can("catalog"), active, byBusiness("importPreview", 120, time.Hour))
	handle("POST /api/v1/products/import", d.Products.ImportSheet, can("catalog"), active, byBusiness("import", 300, time.Hour))
	handle("GET /api/v1/products/import/template", d.Products.ImportTemplate, can("catalog"), active)
	handle("GET /api/v1/products/export", d.Products.ExportSheet, can("catalog"), active, byBusiness("export", 60, time.Hour))
	handle("GET /api/v1/products/{id}", d.Products.Get, can("catalog", "orders", "chats", "offers"), active)
	handle("PUT /api/v1/products/{id}", d.Products.Update, can("catalog"), active)
	handle("DELETE /api/v1/products/{id}", d.Products.Delete, can("catalog"), active)
	handle("PATCH /api/v1/products/{id}/stock", d.Products.SetStock, can("catalog"), active)
	handle("PATCH /api/v1/products/{id}/trending", d.Products.SetTrending, can("catalog"), active)
	handle("GET /api/v1/products/low-stock", d.Products.LowStock, can("catalog", "orders"), active)
	offers := middleware.RequireFeature("offers")
	handle("GET /api/v1/offers", d.Products.ListOffers, can("offers", "orders", "chats"), active, offers)
	handle("POST /api/v1/offers", d.Products.CreateOffer, can("offers"), active, offers)
	handle("PATCH /api/v1/offers/{id}", d.Products.SetOfferActive, can("offers"), active, offers)
	handle("PUT /api/v1/offers/{id}", d.Products.UpdateOffer, can("offers"), active, offers)
	handle("DELETE /api/v1/offers/{id}", d.Products.DeleteOffer, can("offers"), active, offers)

	// links
	handle("GET /api/v1/links", d.Links.List, can("orders", "chats", "catalog"), active)
	handle("POST /api/v1/links", d.Links.Create, can("orders", "chats", "catalog"), active)
	handle("PATCH /api/v1/links/{id}", d.Links.SetActive, can("orders", "chats", "catalog"), active)

	// orders
	handle("GET /api/v1/orders", d.Orders.List, can("orders", "payments"), active)
	handle("GET /api/v1/orders/board", d.Orders.Board, can("orders", "payments"), active)
	// every order messages a buyer from CartHedge's own WhatsApp number
	handle("POST /api/v1/orders", d.Orders.Create, can("orders"), active, byBusiness("orderCreate", 200, time.Hour))
	// an invoice from before GST snapshots is drawn from its order
	handle("GET /api/v1/orders/{id}", d.Orders.Get, can("orders", "payments", "invoices"), active)
	handle("PATCH /api/v1/orders/{id}/status", d.Orders.SetStatus, can("orders"), active)
	handle("POST /api/v1/orders/{id}/ship", d.Orders.Ship, can("orders"), active)
	handle("POST /api/v1/orders/{id}/resend-confirmation", d.Orders.ResendCodConfirmation, can("orders"), active)
	// seller's verdict on a UPI transfer a buyer says they made
	handle("POST /api/v1/orders/{id}/payment/confirm", d.PaySvc.ConfirmUpi, can("payments"), active)
	handle("POST /api/v1/orders/bulk-status", d.Orders.BulkStatus, can("orders"), active, byBusiness("bulkStatus", 30, time.Minute))
	handle("GET /api/v1/orders/abandoned", d.Orders.Abandoned, can("orders"), active)
	handle("PATCH /api/v1/orders/{id}/address", d.Orders.ChangeAddress, can("orders"), active)

	// after-sales: returns, exchanges, refunds
	handle("GET /api/v1/orders/{id}/aftersale", d.AfterSale.HandleOrderView, can("orders", "payments"), active)
	handle("POST /api/v1/orders/{id}/returns", d.AfterSale.HandleCreate, can("orders"), active)
	handle("POST /api/v1/orders/{id}/refunds", d.AfterSale.HandleRefund, can("payments"), active, byBusiness("refund", 30, time.Minute))
	handle("GET /api/v1/returns", d.AfterSale.HandleList, can("orders", "payments"), active)
	handle("GET /api/v1/returns/{id}", d.AfterSale.HandleGet, can("orders", "payments"), active)
	handle("POST /api/v1/returns/{id}/status", d.AfterSale.HandleStatus, can("orders"), active)
	handle("POST /api/v1/returns/{id}/replacement", d.AfterSale.HandleReplacement, can("orders"), active)
	handle("GET /api/v1/refunds/pending", d.AfterSale.HandlePendingRefunds, can("payments"), active)
	handle("POST /api/v1/refunds/{id}/process", d.AfterSale.HandleProcessRefund, can("payments"), active, byBusiness("refund", 30, time.Minute))
	handle("POST /api/v1/refunds/{id}/cancel", d.AfterSale.HandleCancelRefund, can("payments"), active)

	// live order board (SSE; EventSource passes the JWT as ?accessToken=)
	handle("GET "+middleware.SSEPath, func(w http.ResponseWriter, r *http.Request) {
		d.Events.Stream(w, r, middleware.BusinessID(r.Context()))
	}, anyone, active)

	// customers, leads and orders as one Excel file; each sheet asks for its own switches
	handle("GET /api/v1/export", d.Export.Download, can("customers", "orders", "payments"), active, byBusiness("exportSheets", 60, time.Hour))

	// customers
	handle("GET /api/v1/customers", d.Customers.List, can("customers"), active)
	handle("GET /api/v1/customers/{id}", d.Customers.Get, can("customers"), active)
	handle("PATCH /api/v1/customers/{id}", d.Customers.Patch, can("customers"), active)
	// a buyer's DPDP erasure request
	handle("POST /api/v1/customers/{id}/erase", d.Customers.Erase, admin, active)
	// WhatsApp offers: the buyer's yes/no record, and stopping them on request
	handle("GET /api/v1/customers/{id}/consents", d.Customers.Consents, can("customers"), active)
	handle("POST /api/v1/customers/{id}/marketing/stop", d.Customers.StopMarketing, can("customers"), active)

	// enquiries: what a chat about a service ends in, and the owner's pipeline
	handle("GET /api/v1/enquiries", d.Enquiries.List, can("chats"), active)
	handle("POST /api/v1/enquiries", d.Enquiries.Create, can("chats"), active, byBusiness("enquiryCreate", 60, time.Minute))
	handle("PATCH /api/v1/enquiries/{id}", d.Enquiries.Update, can("chats"), active)
	handle("DELETE /api/v1/enquiries/{id}", d.Enquiries.Delete, can("chats"), active)
	// sends a message to the buyer, so it is capped like the other sends
	handle("POST /api/v1/enquiries/{id}/quote", d.Enquiries.Quote, can("chats"), active, byBusiness("enquiryQuote", 30, time.Minute))

	// analytics & reports
	handle("GET /api/v1/dashboard", d.Analytics.Dashboard, anyone, active)
	handle("GET /api/v1/analytics/sales", d.Analytics.Sales, can("sales"), active)
	handle("GET /api/v1/analytics/products", d.Analytics.TopProducts, can("sales"), active)
	handle("GET /api/v1/insights", d.Analytics.Insights, can("sales"), active)
	handle("GET /api/v1/reports/monthly", d.Analytics.MonthlyReport, can("sales"), active)

	// broadcasts
	broadcasts := middleware.RequireFeature("broadcasts")
	handle("GET /api/v1/broadcasts", d.Broadcasts.List, can("offers"), active, broadcasts)
	handle("GET /api/v1/broadcasts/audience", d.Broadcasts.Audience, can("offers"), active, broadcasts)
	handle("POST /api/v1/broadcasts/terms", d.Broadcasts.AcceptTerms, admin, active, broadcasts)
	handle("POST /api/v1/broadcasts", d.Broadcasts.Create, can("offers"), active, broadcasts)
	handle("POST /api/v1/broadcasts/{id}/send", d.Broadcasts.Send, can("offers"), active, broadcasts)
	handle("DELETE /api/v1/broadcasts/{id}", d.Broadcasts.Delete, can("offers"), active, broadcasts)

	// invoices
	invoices := middleware.RequireFeature("invoices")
	handle("GET /api/v1/invoices", d.Invoices.List, can("invoices"), active, invoices)
	handle("POST /api/v1/invoices", d.Invoices.Create, can("invoices"), active, invoices)
	handle("GET /api/v1/invoices/{id}", d.Invoices.Get, can("invoices"), active, invoices)

	// AI order desk: gated by plan, and capped per seller because every call costs money
	aiFeature := middleware.RequireFeature("ai")
	handle("POST /api/v1/ai/parse", d.AI.Parse, can("chats"), active, aiFeature, byBusiness("aiParse", 60, time.Minute))
	handle("GET /api/v1/ai/drafts", d.AI.ListDrafts, can("chats"), active, aiFeature)
	handle("POST /api/v1/ai/drafts/{id}/confirm", d.AI.Confirm, can("chats"), active, aiFeature)
	handle("POST /api/v1/ai/drafts/{id}/discard", d.AI.Discard, can("chats"), active, aiFeature)
	handle("POST /api/v1/ai/reply", d.AI.Reply, can("chats"), active,
		middleware.RequireFeature("aiReply"), byBusiness("aiReply", 60, time.Minute))
	// the seller trying their own assistant: real model calls, so capped
	handle("POST /api/v1/ai/practice", d.AI.Practice, admin, active,
		middleware.RequireFeature("aiReply"), byBusiness("aiPractice", 20, time.Minute))

	// automated DM capture (Instagram + WhatsApp) — feeds the same AI draft pipeline as manual paste
	// seeing and disconnecting an account never needs a paid plan: the privacy policy promises "at any time"
	handle("GET /api/v1/channels", d.Messaging.ListChannels, can("chats"))
	handle("POST /api/v1/channels", d.Messaging.Connect, admin, active, aiFeature)
	handle("DELETE /api/v1/channels/{channel}", d.Messaging.Disconnect, admin)
	handle("GET /api/v1/channels/{channel}/connect-url", d.Messaging.ConnectURL, admin, active, aiFeature)
	handle("POST /api/v1/channels/whatsapp/embedded", d.Messaging.EmbeddedConnect, admin, active, aiFeature,
		byBusiness("waSignup", 10, time.Minute))
	handle("GET /api/v1/conversations", d.Messaging.ListConversations, can("chats"), active, aiFeature)
	handle("GET /api/v1/conversations/{id}", d.Messaging.Conversation, can("chats"), active, aiFeature)
	handle("POST /api/v1/conversations/{id}/reply", d.Messaging.Reply, can("chats"), active, aiFeature)
	handle("PUT /api/v1/conversations/{id}/ai", d.Messaging.SetAI, can("chats"), active, aiFeature)

	// uploads
	// a whole catalog can go in on one day: a few hundred products, several photos each
	handle("POST /api/v1/uploads", d.Uploads.Upload, can("catalog", "orders"), active, byBusiness("upload", 5000, 24*time.Hour))
	handle("POST /api/v1/uploads/fetch", d.Uploads.Fetch, can("catalog"), active, byBusiness("fetch", 5000, 24*time.Hour))
	if d.Cfg.StorageDriver == "local" {
		files := http.StripPrefix("/uploads/", http.FileServer(http.Dir(d.Cfg.UploadDir)))
		mux.HandleFunc("GET /uploads/", func(w http.ResponseWriter, r *http.Request) {
			// files only: a folder listing would enumerate every store and image
			if strings.HasSuffix(r.URL.Path, "/") {
				http.NotFound(w, r)
				return
			}
			files.ServeHTTP(w, r)
		})
	}

	// platform admin (CartHedge staff)
	handle("POST /api/v1/admin/login", d.Admin.Login, byIP("adminLogin", 10, time.Minute))
	handle("PUT /api/v1/admin/password", d.Admin.ChangePassword, adminAuthed)
	handle("GET /api/v1/admin/overview", d.Admin.Overview, adminAuthed)
	handle("GET /api/v1/admin/businesses", d.Admin.Businesses, adminAuthed)
	handle("GET /api/v1/admin/businesses/{id}", d.Admin.BusinessDetail, adminAuthed)
	handle("PATCH /api/v1/admin/businesses/{id}/status", d.Admin.SetBusinessStatus, adminAuthed)
	handle("POST /api/v1/admin/businesses/{id}/plan", d.Admin.AssignPlan, adminAuthed)
	handle("POST /api/v1/admin/businesses/{id}/impersonate", d.Admin.Impersonate, adminAuthed)
	handle("GET /api/v1/admin/ai-usage", d.Admin.AIUsage, adminAuthed)
	handle("GET /api/v1/admin/plans", d.Admin.Plans, adminAuthed)
	handle("POST /api/v1/admin/plans", d.Admin.CreatePlan, adminAuthed)
	handle("PUT /api/v1/admin/plans/{id}", d.Admin.UpdatePlan, adminAuthed)
	handle("GET /api/v1/admin/plan-requests", d.Admin.PlanRequests, adminAuthed)
	handle("PATCH /api/v1/admin/plan-requests/{id}", d.Admin.UpdatePlanRequest, adminAuthed)
	handle("GET /api/v1/admin/payments", d.Admin.Payments, adminAuthed)
	handle("GET /api/v1/admin/settings", d.Admin.Settings, adminAuthed)
	handle("PUT /api/v1/admin/settings", d.Admin.UpdateSettings, adminAuthed)
	handle("GET /api/v1/admin/enquiries", d.Admin.ContactMessages, adminAuthed)
	handle("PATCH /api/v1/admin/enquiries/{id}", d.Admin.UpdateContactMessage, adminAuthed)

	// CartHedge website content + enquiry form (public)
	handle("GET /api/v1/site", d.Admin.Site)
	handle("POST /api/v1/contact", d.Admin.Contact, byIP("contact", 5, 10*time.Minute))

	// public storefront (browse + direct buy, no login)
	handle("GET /p/{businessCode}/store", d.Public.Store)
	handle("GET /p/{businessCode}/store/products", d.Public.StoreProducts)
	handle("GET /p/{businessCode}/store/products/{id}", d.Public.StoreProduct)
	handle("GET /p/{businessCode}/serviceability", d.Public.Serviceability, byIP("serviceability", 60, time.Minute))
	handle("POST /p/{businessCode}/store/order", d.Public.StoreOrder, byIP("order", 10, time.Minute))
	handle("POST /p/{businessCode}/quote", d.Public.Quote, byIP("quote", 60, time.Minute))
	handle("GET /p/{businessCode}/policies", d.Public.Policies)

	// buyer-facing public API (link checkout, no login)
	handle("GET /p/{businessCode}/{token}", d.Public.ResolveLink)
	// roomy per address: buyers on one mobile network or a stall's wifi share it.
	// One phone's codes and guesses are capped in package otp
	handle("POST /p/{businessCode}/otp", d.Public.SendOtp, byIP("otp", 30, 10*time.Minute))
	handle("POST /p/{businessCode}/otp/verify", d.Public.VerifyOtp, byIP("otpVerify", 60, 10*time.Minute))
	handle("POST /p/{businessCode}/{token}/order", d.Public.CreateOrder, byIP("order", 10, time.Minute))
	handle("POST /p/{businessCode}/waitlist", d.Public.Waitlist, byIP("waitlist", 10, time.Minute))
	handle("GET /p/orders/{code}/track", d.Public.Track, byIP("track", 60, time.Minute)) // the costliest public read
	handle("POST /p/orders/{code}/pay", d.Public.Pay, byIP("pay", 20, time.Minute))
	handle("POST /p/orders/{code}/upi-claim", d.Public.ClaimUpi, byIP("upiClaim", 30, 10*time.Minute))
	handle("GET /p/orders/{code}/confirm", d.Public.CodSummary, byIP("codSummary", 60, time.Minute))
	handle("POST /p/orders/{code}/confirm", d.Public.ConfirmCod, byIP("codConfirm", 20, time.Minute))
	// buyer self-service from the tracking page (phone re-verified by OTP)
	buyerAction := byIP("buyerAction", 30, 10*time.Minute)
	handle("POST /p/orders/{code}/cancel", d.Public.BuyerCancel, buyerAction)
	handle("POST /p/orders/{code}/address", d.Public.BuyerAddress, buyerAction)
	handle("POST /p/orders/{code}/returns", d.Public.BuyerReturn, buyerAction)
	handle("POST /p/orders/{code}/returns/{id}/withdraw", d.Public.BuyerWithdrawReturn, buyerAction)
	handle("POST /p/orders/{code}/uploads", d.Public.BuyerUpload, byIP("buyerUpload", 20, 10*time.Minute))
	handle("POST /p/orders/{code}/marketing", d.Public.BuyerMarketing, buyerAction)
	// the stop link at the foot of every broadcast (signed token, no login)
	handle("GET /api/v1/marketing/{token}", d.Public.MarketingLink, byIP("marketingLink", 60, 10*time.Minute))
	handle("POST /api/v1/marketing/{token}", d.Public.SetMarketingLink, byIP("marketingLinkSet", 20, 10*time.Minute))
	handle("POST /p/payments/verify", d.Public.VerifyPayment, byIP("payVerify", 30, time.Minute))

	// razorpay webhook (platform account)
	handle("POST /webhooks/razorpay", d.PaySvc.Webhook)

	// meta webhook: inbound Instagram + WhatsApp DMs (signature-verified, no rate limit — Meta retries)
	// browser lands here after the seller authorises on Meta — identity comes
	// from the signed state, so it cannot be behind the JWT middleware
	handle("GET /oauth/meta/callback", d.Messaging.OAuthCallback, byIP("metaOauth", 20, time.Minute))

	handle("GET /webhooks/meta", d.Messaging.Verify)
	handle("POST /webhooks/meta", d.Messaging.Webhook)
	// YCloud's copy of partner sellers' buyer messages (signed, verified in-handler)
	// No rate limit, as on Meta's: every seller's buyers arrive from YCloud's
	// few addresses, and a dropped event is a lost order message.
	handle("POST /webhooks/ycloud", d.Messaging.YCloudWebhook)
	// Instagram Business Login callbacks (signed_request, verified in-handler)
	handle("POST /webhooks/meta/deauthorize", d.Messaging.Deauthorize, byIP("metaDeauth", 60, time.Minute))
	handle("POST /webhooks/meta/data-deletion", d.Messaging.DataDeletion, byIP("metaDeletion", 60, time.Minute))

	// SPA + per-route meta tags; registered last, its "/" pattern is the
	// lowest-precedence match so every API route above still wins
	d.Web.Mount(mux)

	return middleware.Chain(mux,
		middleware.Recover(d.Log),
		middleware.SecurityHeaders(d.Cfg.Env == "production"),
		middleware.CORS(d.Cfg.CORSOrigins),
		middleware.Logging(d.Log),
	)
}

// requireID answers a malformed {id} with a plain 404 before any handler runs,
// instead of Postgres' "invalid input syntax for type uuid" leaking out.
func requireID(fn http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !httpx.ValidID(r.PathValue("id")) {
			httpx.Err(w, http.StatusNotFound, "not found")
			return
		}
		fn(w, r)
	}
}
