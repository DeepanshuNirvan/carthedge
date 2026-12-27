package storage

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fullStore struct{ Store }

func (fullStore) Save(context.Context, string, string, io.Reader) (string, error) { return "", ErrFull }

// A full disk is said in words a seller understands, not as "upload failed".
func TestUploadSaysTheDiskIsFull(t *testing.T) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, _ := form.CreateFormFile("file", "a.png")
	part.Write([]byte(png))
	form.Close()
	r := httptest.NewRequest(http.MethodPost, "/", &body)
	r.Header.Set("Content-Type", form.FormDataContentType())
	w := httptest.NewRecorder()
	NewHandler(fullStore{}).Upload(w, r)
	if w.Code != http.StatusInsufficientStorage || !strings.Contains(w.Body.String(), "try again later") {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	if free, known := freeBytes(t.TempDir()); known && free == 0 {
		t.Error("a disk that can be written to has no room")
	}
}

const png = "\x89PNG\x0D\x0A\x1A\x0A rest of a photo"

func TestFetchPhoto(t *testing.T) {
	mux := http.NewServeMux()
	serve := func(path string, code int, body string) {
		mux.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "image/png") // whatever a site claims
			w.WriteHeader(code)
			w.Write([]byte(body))
		})
	}
	serve("/ok.png", 200, png)
	serve("/page", 200, "<!DOCTYPE html><html>sign in</html>")
	serve("/private", 403, "")
	serve("/gone", 404, "")
	serve("/broken", 500, "")
	serve("/pdf", 200, "%PDF-1.7")
	serve("/svg", 200, `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
	serve("/big", 200, png+strings.Repeat("x", maxFetch))
	mux.HandleFunc("/moved", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/ok.png", 302) })
	mux.HandleFunc("/round", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/round", 302) })
	srv := httptest.NewServer(mux)
	defer srv.Close()

	client := photoClient(nil)
	for path, want := range map[string]string{
		"/ok.png": "", "/moved": "", "/page": "a page, not a photo", "/private": "private", "/gone": "no photo", "/broken": "did not open",
		"/pdf": "not a jpg", "/svg": "not a", "/big": "over 15 MB", "/round": "did not open",
	} {
		data, contentType, err := fetchPhoto(context.Background(), client, srv.URL+path)
		if want == "" {
			if err != nil || string(data) != png || contentType != "image/png" {
				t.Errorf("%s: %v %q %s", path, err, data, contentType)
			}
		} else if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", path, err, want)
		}
	}
	for _, link := range []string{"", "ftp://a/b.png", "file:///etc/passwd", "http://", "http://user:pass@a.test/b.png", "javascript:alert(1)", "::"} {
		if _, _, err := fetchPhoto(context.Background(), client, link); err == nil {
			t.Errorf("%q was opened", link)
		}
	}
	// this very server is inside: the client the app uses must not reach it, by any road
	if _, _, err := fetchPhoto(context.Background(), publicOnly, srv.URL+"/ok.png"); err == nil {
		t.Error("read a photo from inside the network")
	}
	if _, _, err := fetchPhoto(context.Background(), publicOnly, strings.Replace(srv.URL, "127.0.0.1", "localhost", 1)+"/ok.png"); err == nil {
		t.Error("read a photo from inside the network by name")
	}
}

func TestPublicAddresses(t *testing.T) {
	for ip, want := range map[string]bool{
		"8.8.8.8": true, "142.250.77.46": true, "2606:4700::1111": true,
		"127.0.0.1": false, "10.0.0.5": false, "172.17.0.1": false, "192.168.1.1": false, "169.254.169.254": false, "100.64.0.1": false,
		"0.0.0.0": false, "255.255.255.255": false, "224.0.0.1": false, "::1": false, "::": false, "fe80::1": false, "fd00:ec2::254": false,
		"::ffff:127.0.0.1": false, "::ffff:169.254.169.254": false, "64:ff9b::a9fe:a9fe": false, "2002:7f00:1::": false,
	} {
		if got := public(netip.MustParseAddr(ip)); got != want {
			t.Errorf("%s: public = %v", ip, got)
		}
	}
}

func TestDirectLinks(t *testing.T) {
	for in, want := range map[string]string{
		"https://drive.google.com/file/d/1AbCdEfGhIjKl/view?usp=sharing": "https://drive.google.com/thumbnail?id=1AbCdEfGhIjKl&sz=w1600",
		"https://drive.google.com/open?id=1AbCdEfGhIjKl":                 "https://drive.google.com/thumbnail?id=1AbCdEfGhIjKl&sz=w1600",
		"https://www.dropbox.com/scl/fi/x/a.jpg?rlkey=k&dl=0":            "https://www.dropbox.com/scl/fi/x/a.jpg?raw=1&rlkey=k",
		"https://cdn.shop.test/a.jpg?w=1":                                "https://cdn.shop.test/a.jpg?w=1",
		"https://drive.google.com/drive/folders/abc":                     "https://drive.google.com/drive/folders/abc",
	} {
		u, err := url.Parse(in)
		if err != nil {
			t.Fatal(err)
		}
		if direct(u); u.String() != want {
			t.Errorf("%s\n got %s\nwant %s", in, u, want)
		}
	}
}

// The same photo sent again replaces itself, and leaves nothing half written.
func TestLocalSaveTwice(t *testing.T) {
	s := &localStore{dir: t.TempDir(), baseURL: "http://x"}
	for _, body := range []string{"one", "two"} {
		if u, err := s.Save(context.Background(), "abc/1.jpg", "", strings.NewReader(body)); err != nil || u != "http://x/uploads/abc/1.jpg" {
			t.Fatal(u, err)
		}
	}
	got, _ := os.ReadFile(filepath.Join(s.dir, "abc", "1.jpg"))
	files, _ := os.ReadDir(filepath.Join(s.dir, "abc"))
	if string(got) != "two" || len(files) != 1 {
		t.Errorf("got %q in %d files", got, len(files))
	}
}
