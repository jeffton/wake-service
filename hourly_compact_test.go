package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHourlyPrecipitationCompactContract(t *testing.T) {
	now := time.Now().Truncate(time.Hour).Add(-time.Hour)
	server := NewServer(Options{
		UserAgent: "test",
		DataDir:   t.TempDir(),
		ApiKeys:   []ApiKey{{Key: "watch", Type: apiKeyTypeFull}},
		Cron: CronOptions{
			Workout: CronJobOptions{Command: "true"},
			Wakeup:  WakeupCronOptions{Command: "true"},
		},
	})
	if _, err := writeLocation(server.options.LocationPath(), Position{Lat: 59, Lon: 10}, ""); err != nil {
		t.Fatal(err)
	}
	var entries []string
	symbols := []string{"heavyrain", "rain", "lightrain", "heavyrainandthunder", "snow", "clearsky_day"}
	details := []string{`"probability_of_precipitation":0,"precipitation_amount":0`, `"probability_of_precipitation":37.5,"precipitation_amount":0.3`, ``, `"probability_of_precipitation":100,"precipitation_amount":2.8`, `"precipitation_amount":0.9`, `"probability_of_precipitation":0,"precipitation_amount":0.2`, `"precipitation_amount":0`}
	gusts := []string{`,"wind_speed_of_gust":0`, `,"wind_speed_of_gust":13.4`, ``, `,"wind_speed_of_gust":19.8`}
	for i := 0; i < 51; i++ {
		entries = append(entries, fmt.Sprintf(`{"time":%q,"data":{"instant":{"details":{"wind_speed":7.2,"cloud_area_fraction_high":30,"cloud_area_fraction_medium":20,"cloud_area_fraction_low":10%s}},"next_1_hours":{"summary":{"symbol_code":%q},"details":{%s}}}}`, now.Add(time.Duration(i)*time.Hour).Format(time.RFC3339), gusts[i%len(gusts)], symbols[i%len(symbols)], details[i%len(details)]))
	}
	server.upstream.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.Path, "locationforecast") {
			return testHTTPResponse(200, `{"properties":{"timeseries":[`+strings.Join(entries, ",")+`]}}`), nil
		}
		return testHTTPResponse(200, `{"properties":{"timeseries":[]}}`), nil
	})}
	request := func(body string) [][]any {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/sync", strings.NewReader(body))
		req.Header.Set(apiKeyHeader, "watch")
		w := httptest.NewRecorder()
		server.handleSync(w, req)
		var payload struct {
			Forecast [][]any
			Error    any
		}
		if err := json.Unmarshal(w.Body.Bytes(), &payload); w.Code != http.StatusOK || err != nil || payload.Error != nil {
			t.Fatalf("sync: HTTP %d %s (decode: %v)", w.Code, w.Body.String(), err)
		}
		return payload.Forecast
	}
	rows := request(`{"format":"compact","hours":48,"awake":1,"lastWorkout":1797759936}`)
	if len(rows) != 48 {
		t.Fatalf("wanted 48 rows, got %d", len(rows))
	}
	conditions := []string{"heavy rain", "rain", "light rain", "thunder", "snow", "clear"}
	for i, row := range rows {
		index := int((int64(row[0].(float64)) - now.Unix()) / 3600)
		if len(row) != 13 || row[5] != 7.2 || row[7] != conditions[index%len(symbols)] || row[9] != float64(30<<16|20<<8|10) {
			t.Fatalf("row %d layout or values: %v", i, row)
		}
		want := []any{float64(0), 37.5, nil, float64(100), float64(100), float64(100), nil}[index%len(details)]
		if row[10] != want {
			t.Errorf("row %d probability %v want %v", i, row[10], want)
		}
		wantAmount := []any{float64(0), 0.3, nil, 2.8, 0.9, 0.2, float64(0)}[index%len(details)]
		if row[11] != wantAmount {
			t.Errorf("row %d amount %v want %v", i, row[11], wantAmount)
		}
		wantGust := []any{float64(0), 13.4, nil, 19.8}[index%4]
		if row[12] != wantGust {
			t.Errorf("row %d wind gust %v want %v", i, row[12], wantGust)
		}
	}
}

func TestCompactHeavyRainNowcast(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct{ symbol, want string }{{"heavyrainshowers_day", "heavy rain"}, {"rain", "rain"}, {"heavyrainandthunder", "thunder"}, {"heavysnow", "snow"}} {
		f := &Forecast{TimeUnix: now.Unix()}
		forecasts := map[int64]*Forecast{now.Unix(): f}
		n := &NowcastYrResponse{}
		n.Properties.Meta.RadarCoverage = "ok"
		e := NowcastTimeseriesEntry{Time: now.Format(time.RFC3339)}
		e.Data.Next1Hours.Summary.SymbolCode = tc.symbol
		amount := 2.4
		gust := 15.6
		e.Data.Instant.Details.WindSpeedOfGust = &gust
		e.Data.Next1Hours.Details.PrecipitationAmount = &amount
		n.Properties.Timeseries = append(n.Properties.Timeseries, e)
		current := applyNowcast(forecasts, map[int64]bool{now.Unix(): true}, n, now)
		compact := buildCompactResponse(ApiResponseJSON{Forecast: []Forecast{*f}, Nowcast: current}, 0, now)
		rows := compact.Forecast
		if len(rows[0]) != 13 {
			t.Fatalf("%s got %d fields want 13", tc.symbol, len(rows[0]))
		}
		if got := rows[0][7]; got != tc.want {
			t.Errorf("%s got %v want %s", tc.symbol, got, tc.want)
		}
		if rows[0][11] != nil || compact.Nowcast == nil || *compact.Nowcast.PrecipitationAmount1Hour != amount {
			t.Errorf("%s: expected rain amount only in nowcast, got %v, %v", tc.symbol, rows[0], compact.Nowcast)
		}
		if got := rows[0][12]; got != gust {
			t.Errorf("%s gust got %v want %v", tc.symbol, got, gust)
		}
	}
}
