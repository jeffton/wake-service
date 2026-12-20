package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestHourlyPrecipitationCompactContract(t *testing.T) {
	now := time.Now().Truncate(time.Hour).Add(-time.Hour)
	server := NewServer(Options{
		UserAgent: "test",
		DataDir:   t.TempDir(),
		ApiKeys:   []ApiKey{{Key: "watch", Type: apiKeyTypeFull, MaxCloudSyncHours: 16}},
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
	details := []string{`"probability_of_precipitation":0`, `"probability_of_precipitation":37.5`, ``, `"probability_of_precipitation":100`}
	for i := 0; i < 27; i++ {
		entries = append(entries, fmt.Sprintf(`{"time":%q,"data":{"instant":{"details":{"cloud_area_fraction_high":30,"cloud_area_fraction_medium":20,"cloud_area_fraction_low":10}},"next_1_hours":{"summary":{"symbol_code":%q},"details":{%s}}}}`, now.Add(time.Duration(i)*time.Hour).Format(time.RFC3339), symbols[i%len(symbols)], details[i%len(details)]))
	}
	server.httpClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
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
	// The installed Undertow e051f63 request still sends both removed fields.
	installed := request(`{"format":"compact","cloudLayers":1,"hourlyPrecipitation":1,"hours":16,"awake":1,"lastWorkout":1797759936}`)
	rows := request(`{"format":"compact","hours":16,"awake":1,"lastWorkout":1797759936}`)
	if len(rows) != 16 || len(installed) != 16 {
		t.Fatalf("wanted 16 rows, got %d from current request and %d from installed watch", len(rows), len(installed))
	}
	installedByTime := make(map[any][]any)
	for _, row := range installed {
		installedByTime[row[0]] = row
	}
	conditions := []string{"heavy rain", "rain", "light rain", "thunder", "snow", "clear"}
	for i, row := range rows {
		index := int((int64(row[0].(float64)) - now.Unix()) / 3600)
		if len(row) != 12 || row[7] != conditions[index%len(symbols)] || row[10] != float64(30<<16|20<<8|10) {
			t.Fatalf("row %d layout or values: %v", i, row)
		}
		want := []any{float64(0), 37.5, nil, float64(100)}[index%4]
		if row[11] != want {
			t.Errorf("row %d probability %v want %v", i, row[11], want)
		}
	}
	for i, row := range rows {
		if fromInstalled, ok := installedByTime[row[0]]; ok && !reflect.DeepEqual(row, fromInstalled) {
			t.Errorf("row %d: installed watch received %v, want %v", i, fromInstalled, row)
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
		n.Properties.Timeseries = append(n.Properties.Timeseries, e)
		applyNowcast(forecasts, map[int64]bool{now.Unix(): true}, n, now)
		rows := buildCompactResponse(ApiResponseJSON{Forecast: []Forecast{*f}}, 0, now).Forecast
		if got := rows[0][7]; got != tc.want {
			t.Errorf("%s got %v want %s", tc.symbol, got, tc.want)
		}
	}
}
