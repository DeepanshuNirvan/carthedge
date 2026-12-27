//go:build integration

package product

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"

	"carthedge/internal/config"
	"carthedge/internal/database"
	"carthedge/internal/notify"
	"carthedge/internal/sheet"
)

// The import against a real Postgres. TEST_DATABASE_URL must be a throwaway database.
func TestImportSheetEndToEnd(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("needs a throwaway TEST_DATABASE_URL")
	}
	ctx := context.Background()
	pool, err := database.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := database.Migrate(ctx, pool, log); err != nil {
		t.Fatal(err)
	}
	svc := NewService(pool, notify.New(&config.Config{}, log), nil, log)
	svc.SetFileURL(func(key string) string { return "https://shop.test/uploads/" + key })
	shopFor := func(t *testing.T, sells string) string {
		t.Helper()
		var id string
		if err := pool.QueryRow(ctx, `insert into businesses (name, owner_name, email, email_normalized, phone, password_hash, code, sells)
			select 'Import test', 'Test', x || '@test.invalid', x || '@test.invalid', x, 'x', 'imp' || x, $1 from substr(md5(random()::text), 1, 9) x returning id`, sells).Scan(&id); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { pool.Exec(ctx, `delete from businesses where id=$1`, id) })
		return id
	}
	load := func(t *testing.T, biz, csv string, opt ImportOptions, want ImportResult) *ImportResult {
		t.Helper()
		res, err := svc.ImportSheet(ctx, biz, []byte(csv), opt)
		if err != nil {
			t.Fatal(err)
		}
		if res.Created != want.Created || res.Updated != want.Updated || res.Same != want.Same || res.Skipped != want.Skipped || len(res.Failed) != len(want.Failed) || res.Next != res.Total {
			t.Fatalf("got %+v, want %+v", res, want)
		}
		return res
	}
	byName := func(t *testing.T, biz, name string) Product {
		t.Helper()
		list, err := svc.List(ctx, biz, Filter{})
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range list {
			if p.Name == name {
				return p
			}
		}
		t.Fatalf("no %q among %d products", name, len(list))
		return Product{}
	}
	stockOfAll := func(p Product) string {
		out := []string{fmt.Sprintf("%d %v", p.StockQty, p.InStock)}
		for _, v := range p.Variants {
			out = append(out, fmt.Sprintf("%s %d %d %v", v.Name, v.Price, v.Qty(), v.Stocked()))
		}
		return strings.Join(out, "; ")
	}

	csv := "Product name,Item code,Category,Price,Old price,Size,Colour,Stock,Description,Reseller price\n" +
		"Kurti,K1,Kurtis,899,1299,S,Pink,5,Soft,749\nKurti,K1,Kurtis,949,1299,M,Pink,0,,749\n" +
		"Jhumka,J1,Jewellery,349,,,,25,Light,\nCandle,,Home,299,,,,yes,,\nBad one,,Home,lots,,,,1,,\n"

	t.Run("a sheet twice adds nothing twice", func(t *testing.T) {
		biz := shopFor(t, "products")
		load(t, biz, csv, ImportOptions{}, ImportResult{Created: 3, Skipped: 1})
		k := byName(t, biz, "Kurti")
		if got := stockOfAll(k); got != "-1 true; S / Pink 0 5 true; M / Pink 94900 0 false" || k.Price != 89900 || k.ComparePrice != 129900 || k.ResellerPrice != 74900 || k.Description != "Soft" {
			t.Errorf("kurti: %s %+v", got, k)
		}
		if got := stockOfAll(byName(t, biz, "Jhumka")); got != "25 true" {
			t.Errorf("jhumka: %s", got)
		}
		if got := stockOfAll(byName(t, biz, "Candle")); got != "-1 true" {
			t.Errorf("candle: %s", got)
		}
		load(t, biz, csv, ImportOptions{}, ImportResult{Same: 3, Skipped: 1})
	})

	t.Run("a second sheet changes only what it says", func(t *testing.T) {
		biz := shopFor(t, "products")
		load(t, biz, csv, ImportOptions{Photos: map[string][]ImportPhoto{"code:k1": {{URL: "https://shop.test/uploads/x/1.jpg", Choice: "Pink"}}}}, ImportResult{Created: 3, Skipped: 1})
		before := byName(t, biz, "Kurti")
		if len(before.Images) != 1 || len(before.Options[1].Values[0].Images) != 1 {
			t.Fatalf("photo: %+v %+v", before.Images, before.Options)
		}
		// orders took stock since the sheet was made
		if _, err := pool.Exec(ctx, `update product_variants set stock_qty=2 where id=$1`, before.Variants[0].ID); err != nil {
			t.Fatal(err)
		}
		load(t, biz, "Item code,Size,Colour,Price,Stock\nK1,S,Pink,799,5\nK1,L,Pink,999,1\n", ImportOptions{KeepStock: true}, ImportResult{Updated: 1})
		k := byName(t, biz, "Kurti")
		if got := stockOfAll(k); got != "-1 true; S / Pink 0 2 true; M / Pink 94900 0 false; L / Pink 99900 1 true" && got != "-1 true; S / Pink 79900 2 true; M / Pink 94900 0 false; L / Pink 99900 1 true" {
			t.Errorf("kept stock: %s, price %d", got, k.Price)
		}
		if k.Variants[0].ID != before.Variants[0].ID || len(k.Images) != 1 || len(k.Options[1].Values[0].Images) != 1 || k.Description != "Soft" || k.ComparePrice != 129900 {
			t.Errorf("lost something: %+v", k)
		}
		load(t, biz, "Item code,Size,Colour,Stock\nK1,M,Pink,4\n", ImportOptions{}, ImportResult{Updated: 1})
		if v := byName(t, biz, "Kurti").Variants[1]; v.Qty() != 4 || !v.Stocked() {
			t.Errorf("restocked size: %+v", v)
		}
		load(t, biz, "Item code,Stock\nJ1,0\n", ImportOptions{}, ImportResult{Updated: 1})
		load(t, biz, "Item code,Stock\nJ1,7\n", ImportOptions{}, ImportResult{Updated: 1})
		if got := stockOfAll(byName(t, biz, "Jhumka")); got != "7 true" {
			t.Errorf("sold out and back: %s", got)
		}
		// photos alone are a change; the same photos again are not
		photo := map[string][]ImportPhoto{"code:j1": {{URL: "https://shop.test/uploads/x/9.jpg"}}}
		load(t, biz, "Item code,Stock\nJ1,7\n", ImportOptions{Photos: photo}, ImportResult{Updated: 1})
		load(t, biz, "Item code,Stock\nJ1,7\n", ImportOptions{Photos: photo}, ImportResult{Same: 1})
		// a product without sizes gets them
		load(t, biz, "Name,Size,Stock\nCandle,Small,3\nCandle,Large,2\n", ImportOptions{}, ImportResult{Updated: 1})
		if got := stockOfAll(byName(t, biz, "Candle")); got != "-1 true; Small 0 3 true; Large 0 2 true" {
			t.Errorf("new sizes: %s", got)
		}
	})

	t.Run("services", func(t *testing.T) {
		biz := shopFor(t, "services")
		csv := "Name,Price type,Price,Per,Questions to ask,Available\nMakeup,Fixed price,15000,person,Date*; Venue,yes\nPhotos,On request,,,City*,no\n"
		load(t, biz, csv, ImportOptions{}, ImportResult{Created: 2})
		m, p := byName(t, biz, "Makeup"), byName(t, biz, "Photos")
		if m.Kind != KindService || m.PriceLabel() != "₹15,000 per person" || len(m.Ask) != 2 || !m.Ask[0].Required || m.Ask[1].Required || !m.InStock {
			t.Errorf("makeup: %+v", m)
		}
		if p.PriceKind != PriceQuote || p.Price != 0 || p.InStock {
			t.Errorf("photos: %+v", p)
		}
		load(t, biz, csv, ImportOptions{}, ImportResult{Same: 2})
	})

	t.Run("the export changes nothing", func(t *testing.T) {
		biz := shopFor(t, "both")
		load(t, biz, csv, ImportOptions{Photos: map[string][]ImportPhoto{"code:k1": {{URL: "https://shop.test/uploads/x/1.jpg", Choice: "Pink"}}}}, ImportResult{Created: 3, Skipped: 1})
		load(t, biz, "Service name,Price type,Price,Option: Look\nMakeup,Starting from,5000,Party\nMakeup,,15000,Bridal\n", ImportOptions{}, ImportResult{Created: 1})
		off := byName(t, biz, "Kurti")
		no := false
		if err := svc.SetStock(ctx, biz, off.ID, &no, nil, nil); err != nil {
			t.Fatal(err)
		}
		before, _ := svc.List(ctx, biz, Filter{Sort: "name"})
		for kind, n := range map[string]int{KindProduct: 3, KindService: 1} {
			data, err := svc.ExportSheet(ctx, biz, kind)
			if err != nil {
				t.Fatal(err)
			}
			if tabs, err := sheet.Read(data); err != nil || len(tabs) != 1 {
				t.Fatal(err)
			}
			p, err := svc.PreviewImport(ctx, biz, data)
			if err != nil {
				t.Fatal(err)
			}
			for _, it := range p.Items {
				if it.Action != ActionSame || len(it.Links) > 0 {
					t.Errorf("%s: %s %+v %+v %v", it.Name, it.Action, it.Changes, it.Issues, it.Links)
				}
			}
			load(t, biz, string(data), ImportOptions{}, ImportResult{Same: n})
		}
		after, _ := svc.List(ctx, biz, Filter{Sort: "name"})
		a, _ := json.Marshal(before)
		b, _ := json.Marshal(after)
		if string(a) != string(b) {
			t.Errorf("the catalog moved:\n%s\n%s", a, b)
		}
	})

	t.Run("previewing writes nothing, another store is not touched", func(t *testing.T) {
		mine, theirs := shopFor(t, "products"), shopFor(t, "products")
		load(t, theirs, csv, ImportOptions{}, ImportResult{Created: 3, Skipped: 1})
		p, err := svc.PreviewImport(ctx, mine, []byte(csv))
		if err != nil || len(p.Items) != 4 {
			t.Fatal(err, p)
		}
		for _, it := range p.Items {
			if it.Action == ActionUpdate || it.Action == ActionSame {
				t.Errorf("found %q in another store", it.Name)
			}
		}
		if n, _ := svc.Count(ctx, mine, Filter{}); n != 0 {
			t.Errorf("the preview saved %d products", n)
		}
	})

	t.Run("pressed twice at once", func(t *testing.T) {
		biz := shopFor(t, "products")
		var big strings.Builder
		big.WriteString("Name,Price\n")
		for i := range 60 {
			fmt.Fprintf(&big, "Mug %d,%d\n", i, i+100)
		}
		var wg sync.WaitGroup
		var mu sync.Mutex
		created, refused := 0, 0
		for range 6 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				res, err := svc.ImportSheet(ctx, biz, []byte(big.String()), ImportOptions{})
				mu.Lock()
				defer mu.Unlock()
				if errors.Is(err, ErrImportRunning) {
					refused++
				} else if err != nil {
					t.Error(err)
				} else {
					created += res.Created
				}
			}()
		}
		wg.Wait()
		if n, _ := svc.Count(ctx, biz, Filter{}); n != 60 || created != 60 {
			t.Errorf("%d products, %d created, %d refused", n, created, refused)
		}
		// carrying on from the middle does only the rest
		res, err := svc.ImportSheet(ctx, biz, []byte(strings.ReplaceAll(big.String(), ",1", ",2")), ImportOptions{From: 50})
		if err != nil || res.Updated+res.Same != 10 || res.Next != 60 {
			t.Errorf("from 50: %+v %v", res, err)
		}
		if res, err := svc.ImportSheet(ctx, biz, []byte(big.String()), ImportOptions{From: 10, To: 30}); err != nil || res.Updated+res.Same != 20 || res.Next != 30 || res.Total != 60 {
			t.Errorf("10 to 30: %+v %v", res, err)
		}
		if res, err := svc.ImportSheet(ctx, biz, []byte(big.String()), ImportOptions{From: 9999}); err != nil || res.Next != 60 {
			t.Errorf("past the end: %+v %v", res, err)
		}
	})

	t.Run("the seller goes away half way", func(t *testing.T) {
		biz := shopFor(t, "products")
		gone, cancel := context.WithCancel(ctx)
		cancel()
		if res, err := svc.ImportSheet(gone, biz, []byte(csv), ImportOptions{}); err != nil || res.Created != 3 {
			t.Errorf("%+v %v", res, err)
		}
	})
}
