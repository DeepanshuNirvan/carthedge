package server

// actions names each changing route for the activity log. The app words them
// (frontend/src/strings/activity.ts), so a new name needs a line there too;
// TestEveryRouteIsGuarded fails when a changing route is in neither list.
var actions = map[string]string{
	"PUT /api/v1/auth/password":         "login.password",
	"POST /api/v1/auth/sessions/revoke": "login.endOthers",
	"GET /api/v1/account/export":        "account.export",
	"POST /api/v1/account/delete":       "account.delete",
	"POST /api/v1/account/restore":      "account.restore",

	"POST /api/v1/team":              "team.add",
	"PUT /api/v1/team/{id}":          "team.update",
	"POST /api/v1/team/{id}/pause":   "team.pause",
	"POST /api/v1/team/{id}/link":    "team.link",
	"PUT /api/v1/team/{id}/password": "team.password",
	"DELETE /api/v1/team/{id}":       "team.remove",

	"PUT /api/v1/business":                    "settings.profile",
	"PUT /api/v1/business/payments":           "settings.payments",
	"PUT /api/v1/business/ai":                 "settings.assistant",
	"PUT /api/v1/business/settings/{section}": "settings.section",

	"POST /api/v1/subscription/checkout":       "billing.checkout",
	"POST /api/v1/subscription/topup":          "billing.topup",
	"POST /api/v1/subscription/verify":         "billing.paid",
	"POST /api/v1/subscription/cancel":         "billing.cancel",
	"POST /api/v1/plans/custom-request":        "billing.customRequest",
	"POST /api/v1/subscription/autopay":        "billing.autopay",
	"POST /api/v1/subscription/autopay/verify": "billing.autopayOn",
	"DELETE /api/v1/subscription/autopay":      "billing.autopayOff",

	"POST /api/v1/products":                "product.create",
	"POST /api/v1/products/bulk":           "product.bulk",
	"POST /api/v1/products/import":         "product.import",
	"GET /api/v1/products/export":          "product.export",
	"GET /api/v1/export":                   "data.export",
	"PUT /api/v1/products/{id}":            "product.update",
	"DELETE /api/v1/products/{id}":         "product.delete",
	"PATCH /api/v1/products/{id}/stock":    "product.stock",
	"PATCH /api/v1/products/{id}/trending": "product.trending",

	"POST /api/v1/offers":        "offer.create",
	"PATCH /api/v1/offers/{id}":  "offer.switch",
	"PUT /api/v1/offers/{id}":    "offer.update",
	"DELETE /api/v1/offers/{id}": "offer.delete",

	"POST /api/v1/links":       "link.create",
	"PATCH /api/v1/links/{id}": "link.switch",

	"POST /api/v1/orders":                          "order.create",
	"PATCH /api/v1/orders/{id}/status":             "order.status",
	"POST /api/v1/orders/bulk-status":              "order.bulkStatus",
	"POST /api/v1/orders/{id}/ship":                "order.ship",
	"POST /api/v1/orders/{id}/resend-confirmation": "order.askAgain",
	"PATCH /api/v1/orders/{id}/address":            "order.address",
	"POST /api/v1/orders/{id}/payment/confirm":     "payment.confirm",
	"POST /api/v1/orders/{id}/returns":             "return.create",
	"POST /api/v1/returns/{id}/status":             "return.status",
	"POST /api/v1/returns/{id}/replacement":        "return.replacement",
	"POST /api/v1/orders/{id}/refunds":             "refund.create",
	"POST /api/v1/refunds/{id}/process":            "refund.process",
	"POST /api/v1/refunds/{id}/cancel":             "refund.cancel",

	"PATCH /api/v1/customers/{id}":               "customer.update",
	"POST /api/v1/customers/{id}/erase":          "customer.erase",
	"POST /api/v1/customers/{id}/marketing/stop": "customer.stopOffers",

	"POST /api/v1/enquiries":            "enquiry.create",
	"PATCH /api/v1/enquiries/{id}":      "enquiry.update",
	"DELETE /api/v1/enquiries/{id}":     "enquiry.delete",
	"POST /api/v1/enquiries/{id}/quote": "enquiry.quote",

	"POST /api/v1/broadcasts/terms":     "broadcast.terms",
	"POST /api/v1/broadcasts":           "broadcast.create",
	"POST /api/v1/broadcasts/{id}/send": "broadcast.send",
	"DELETE /api/v1/broadcasts/{id}":    "broadcast.delete",

	"POST /api/v1/invoices": "invoice.create",

	"POST /api/v1/ai/drafts/{id}/confirm":   "draft.confirm",
	"POST /api/v1/ai/drafts/{id}/discard":   "draft.discard",
	"POST /api/v1/conversations/{id}/reply": "chat.reply",
	"PUT /api/v1/conversations/{id}/ai":     "chat.assistant",

	"POST /api/v1/channels":                   "channel.connect",
	"POST /api/v1/channels/whatsapp/embedded": "channel.connect",
	"DELETE /api/v1/channels/{channel}":       "channel.disconnect",
}

// quiet routes use a changing method but change nothing a shop would ask about.
var quiet = map[string]bool{
	"POST /api/v1/push/subscriptions":      true,
	"DELETE /api/v1/push/subscriptions":    true,
	"POST /api/v1/push/test":               true,
	"POST /api/v1/products/import/preview": true,
	"POST /api/v1/ai/parse":                true,
	"POST /api/v1/ai/reply":                true, // words a reply, sends nothing
	"POST /api/v1/ai/practice":             true,
	"POST /api/v1/uploads":                 true,
	"POST /api/v1/uploads/fetch":           true,
}
