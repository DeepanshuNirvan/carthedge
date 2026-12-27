package storage

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"syscall"
	"time"

	"carthedge/internal/httpx"
)

// maxFetch is the largest photo read from a link. The app makes it light
// before it is stored, so this is larger than what an upload may be.
const maxFetch = 15 << 20

// Fetch reads the photo behind a link from a seller's sheet and hands it to
// the app, which cannot read other sites' files itself. The address is
// whatever the seller typed, so it only ever reaches the public internet.
func (h *Handler) Fetch(w http.ResponseWriter, r *http.Request) {
	var in struct {
		URL string `json:"url"`
	}
	if !httpx.Bind(w, r, &in) {
		return
	}
	select { // each holds a whole photo in memory
	case fetching <- struct{}{}:
		defer func() { <-fetching }()
	case <-r.Context().Done():
		return
	}
	data, contentType, err := fetchPhoto(r.Context(), publicOnly, in.URL)
	if err != nil {
		httpx.Err(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(data)
}

var fetching = make(chan struct{}, 6)

var publicOnly = photoClient(func(_, address string, _ syscall.RawConn) error {
	at, err := netip.ParseAddrPort(address)
	if err != nil || !public(at.Addr()) || at.Port() != 80 && at.Port() != 443 {
		return errPrivate
	}
	return nil
})

var errPrivate = errors.New("not a public address")

// photoClient checks each address as it connects to it: after the name is
// looked up and on every redirect, so neither can lead inside our network.
func photoClient(check func(network, address string, c syscall.RawConn) error) *http.Client {
	return &http.Client{
		Timeout: 20 * time.Second,
		Transport: &http.Transport{
			DialContext:           (&net.Dialer{Timeout: 5 * time.Second, Control: check}).DialContext,
			TLSHandshakeTimeout:   5 * time.Second,
			ResponseHeaderTimeout: 10 * time.Second,
			MaxIdleConnsPerHost:   4,
			IdleConnTimeout:       30 * time.Second,
		},
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) > 5 {
				return errors.New("too many redirects")
			}
			return nil
		},
	}
}

// reserved are the blocks netip has no word for that are not the public internet.
var reserved = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"), netip.MustParsePrefix("64:ff9b:1::/48"), netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("2001::/32"),
}

func public(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, p := range reserved {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

var driveFileRe = regexp.MustCompile(`^/(?:a/[^/]+/)?file/d/([\w-]{10,})`)

// direct turns the share links sellers copy into links to the photo itself.
func direct(u *url.URL) {
	switch host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www."); {
	case host == "drive.google.com":
		id := u.Query().Get("id")
		if m := driveFileRe.FindStringSubmatch(u.Path); m != nil {
			id = m[1]
		}
		if id != "" {
			u.Path, u.RawQuery = "/thumbnail", url.Values{"id": {id}, "sz": {"w1600"}}.Encode()
		}
	case host == "dropbox.com":
		q := u.Query()
		q.Del("dl")
		q.Set("raw", "1")
		u.RawQuery = q.Encode()
	}
}

// fetchPhoto reads one photo. Errors are worded for the seller.
func fetchPhoto(ctx context.Context, client *http.Client, link string) ([]byte, string, error) {
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return nil, "", errors.New("this is not a photo link")
	}
	direct(u)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", errors.New("this is not a photo link")
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; photo import)")
	req.Header.Set("Accept", "image/jpeg,image/png,image/webp,image/gif;q=0.9,*/*;q=0.1")
	res, err := client.Do(req)
	if err != nil {
		return nil, "", errors.New("this link did not open")
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
		return nil, "", errors.New("this photo is private. Share it with anyone who has the link")
	case res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusGone:
		return nil, "", errors.New("there is no photo at this link")
	case res.StatusCode != http.StatusOK:
		return nil, "", errors.New("this link did not open")
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxFetch+1))
	if err != nil {
		return nil, "", errors.New("this photo did not load fully")
	}
	if len(data) > maxFetch {
		return nil, "", errors.New("this photo is over 15 MB")
	}
	contentType := http.DetectContentType(data)
	if !allowedTypes[contentType] {
		if strings.HasPrefix(contentType, "text/html") {
			return nil, "", errors.New("this link opens a page, not a photo. If it is your own photo, share it with anyone who has the link")
		}
		return nil, "", errors.New("this link is not a jpg, png, webp or gif photo")
	}
	return data, contentType, nil
}
