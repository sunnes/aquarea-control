package prices

import (
	"context"

	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

// npServer answers each CET delivery date with 96 quarter-hours starting at
// 23:00Z the previous day (winter CET), price = minutes since that start.
func npServer(t *testing.T, dates *[]string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("deliveryArea") != "EE" || q.Get("currency") != "EUR" || q.Get("market") != "DayAhead" {
			t.Errorf("query %s", r.URL.RawQuery)
		}
		d := q.Get("date")
		*dates = append(*dates, d)
		day, _ := time.Parse(time.DateOnly, d)
		start := day.Add(-time.Hour)
		var es []string
		for i := 0; i < 96; i++ {
			s := start.Add(time.Duration(i) * 15 * time.Minute)
			es = append(es, fmt.Sprintf(`{"deliveryStart":%q,"deliveryEnd":%q,"entryPerArea":{"EE":%d}}`,
				s.Format(time.RFC3339), s.Add(15*time.Minute).Format(time.RFC3339), i))
		}
		fmt.Fprintf(w, `{"deliveryDateCET":%q,"multiAreaEntries":[%s]}`, d, strings.Join(es, ","))
	}))
}

func TestNordPoolFetchCoversTallinnDay(t *testing.T) {
	var dates []string
	srv := npServer(t, &dates)
	defer srv.Close()
	from := time.Date(2026, 11, 17, 0, 0, 0, 0, tallinn) // 2026-11-16T22:00Z
	ps, err := NewNordPool(srv.URL, nil).Fetch(context.Background(), from, from.AddDate(0, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(dates, []string{"2026-11-16", "2026-11-17"}) {
		t.Fatalf("dates = %v", dates)
	}
	if len(ps) != 96 || !ps[0].T.Equal(from) || !ps[95].T.Equal(from.Add(95*15*time.Minute)) {
		t.Fatalf("%d prices, first %v last %v", len(ps), ps[0].T, ps[len(ps)-1].T)
	}
	if ps[0].EURMWh != 92 { // 22:00Z is the 93rd slot of the 2026-11-16 CET day
		t.Fatalf("first price %v", ps[0].EURMWh)
	}
}

func TestNordPoolErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(401) }))
	defer srv.Close()
	if _, err := NewNordPool(srv.URL, nil).Fetch(context.Background(), time.Now(), time.Now().Add(time.Hour)); err == nil {
		t.Fatal("401 accepted")
	}
}
