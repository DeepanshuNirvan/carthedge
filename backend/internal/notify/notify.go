package notify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"net/smtp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"carthedge/internal/config"
)

// Notifier delivers CartHedge's own messages: WhatsApp templates from
// CartHedge's number (one-time codes, order updates, seller alerts) and email.
// Unconfigured outside production, messages are logged so dev flows work.
type Notifier struct {
	cfg   *config.Config
	log   *slog.Logger
	hc    *http.Client
	graph string // Graph API origin (META_GRAPH_URL)
	// offers sends marketing from a seller's own WhatsApp; nil until wired
	// (SetOffers). offersReady says whether one seller can send right now.
	offers      OfferFunc
	offersReady func(ctx context.Context, bizID string) error
	// sending counts background sends still on their way
	sending atomic.Int64
}

func New(cfg *config.Config, log *slog.Logger) *Notifier {
	return &Notifier{cfg: cfg, log: log, hc: &http.Client{Timeout: 10 * time.Second}, graph: cfg.MetaGraphURL}
}

// EmailOn says whether an email can go anywhere: SMTP is configured, or this
// is not production and it is logged instead.
func (n *Notifier) EmailOn() bool { return n.cfg.SMTPHost != "" || n.cfg.Env != "production" }

// ErrEmailOff: production has no SMTP server configured.
var ErrEmailOff = errors.New("email is not set up yet")

func (n *Notifier) Email(to, subject, body string) error {
	if n.cfg.SMTPHost == "" {
		if n.cfg.Env == "production" {
			// bodies carry password-reset links: never into production logs
			return ErrEmailOff
		}
		n.log.Info("email (dev log)", "to", to, "subject", subject, "body", body)
		return nil
	}
	auth := smtp.PlainAuth("", n.cfg.SMTPUser, n.cfg.SMTPPass, n.cfg.SMTPHost)
	return smtp.SendMail(n.cfg.SMTPHost+":"+n.cfg.SMTPPort, auth, n.cfg.SMTPFrom, []string{to}, []byte(mailText(n.cfg.SMTPFrom, to, subject, body)))
}

// mailText is the message as it goes out. Headers must be plain ASCII: the
// encoding keeps "·" and "₹" readable everywhere, and a line break in a
// seller-typed name cannot add a header.
func mailText(from, to, subject, body string) string {
	return fmt.Sprintf("From: CartHedge <%s>\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n%s",
		from, to, mime.QEncoding.Encode("utf-8", subject), time.Now().Format(time.RFC1123Z), body)
}

// Async runs a send in the background; delivery failures are logged, never fatal.
func (n *Notifier) Async(name string, fn func() error) {
	n.sending.Add(1)
	go func() {
		defer n.sending.Add(-1)
		defer func() {
			if rec := recover(); rec != nil {
				n.log.Error("notify panic", "name", name, "err", rec)
			}
		}()
		if err := fn(); err != nil {
			n.log.Error("notify failed", "name", name, "err", err)
		}
	}()
}

// Idle says nothing is being sent right now, so stopping loses no message.
func (n *Notifier) Idle() bool { return n.sending.Load() == 0 }

// Rupees formats paise the way an Indian shop writes it: ₹1,499 or ₹1,49,999.50.
func Rupees(paise int) string {
	neg := paise < 0
	if neg {
		paise = -paise
	}
	rupees, rest := paise/100, paise%100
	s := strconv.Itoa(rupees)
	if len(s) > 3 {
		head, tail := s[:len(s)-3], s[len(s)-3:]
		var groups []string
		for len(head) > 2 {
			groups = append([]string{head[len(head)-2:]}, groups...)
			head = head[:len(head)-2]
		}
		if head != "" {
			groups = append([]string{head}, groups...)
		}
		s = strings.Join(groups, ",") + "," + tail
	}
	if rest > 0 {
		s += fmt.Sprintf(".%02d", rest)
	}
	if neg {
		return "-₹" + s
	}
	return "₹" + s
}
