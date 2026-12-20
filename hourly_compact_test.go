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
	server := NewServer(Options{UserAgent: "test", DataDir: t.TempDir(), ApiKeys: []ApiKey{{Key: "watch", Type: apiKeyTypeFull, MaxCloudSyncHours: 16}}})
	if _, err := writeLocation(server.options.LocationPath(), Position{Lat: 59, Lon: 10}, ""); err != nil {
		t.Fatal(err)
	}
	var entries []string
	symbols := []string{"heavyrain", "rain", "lightrain", "heavyrainandthunder", "snow", "clearsky_day"}
	details := []string{`"probability_of_precipitation":0`, `"probability_of_precipitation":37.5`, ``, `"probability_of_precipitation":100`}
	for i := 0; i < 27; i++ {
		entries = append(entries, fmt.Sprintf(`{"time":%q,"data":{"instant":{"details":{}},"next_1_hours":{"summary":{"symbol_code":%q},"details":{%s}}}}`, now.Add(time.Duration(i)*time.Hour).Format(time.RFC3339), symbols[i%len(symbols)], details[i%len(details)]))
	}
	server.httpClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.Path, "locationforecast") {
			return testHTTPResponse(200, `{"properties":{"timeseries":[`+strings.Join(entries, ",")+`]}}`), nil
		}
		return testHTTPResponse(200, `{"properties":{"timeseries":[]}}`), nil
	})}
	request := func(body string) (int, [][]any) {
		req := httptest.NewRequest("POST", "/sync", strings.NewReader(body))
		req.Header.Set(apiKeyHeader, "watch")
		w := httptest.NewRecorder()
		server.handleSync(w, req)
		if w.Code != 200 {
			return w.Code, nil
		}
		var v struct{ Forecast [][]any }
		if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		return w.Code, v.Forecast
	}
	_, legacy := request(`{"format":"compact","hours":16,"cloudLayers":1}`)
	_, rows := request(`{"format":"compact","hours":16,"cloudLayers":1,"hourlyPrecipitation":1}`)
	if len(rows) != 16 || len(legacy) != 16 {
		t.Fatalf("rows %d legacy %d", len(rows), len(legacy))
	}
	legacyByTime := make(map[any][]any)
	for _, row := range legacy {
		legacyByTime[row[0]] = row
	}
	for i, row := range rows {
		index := int((int64(row[0].(float64)) - now.Unix()) / 3600)
		old := legacyByTime[row[0]]
		if len(row) != 12 {
			t.Fatalf("row size %d", len(row))
		}
		if old != nil {
			if len(old) != 11 {
				t.Fatalf("legacy row size %d", len(old))
			}
			for j := 0; j < 11; j++ {
				if j == 7 && index%6 == 0 {
					if row[j] != "heavy rain" || old[j] != "rain" {
						t.Fatalf("heavy row %v vs %v", row, old)
					}
					continue
				}
				if row[j] != old[j] {
					t.Fatalf("row %d field %d changed", i, j)
				}
			}
		}
		want := []any{float64(0), 37.5, nil, float64(100)}[index%4]
		if row[11] != want {
			t.Errorf("row %d probability %v want %v", i, row[11], want)
		}
	}
	_, withoutCloud := request(`{"format":"compact","hours":16,"hourlyPrecipitation":1}`)
	index := int((int64(withoutCloud[0][0].(float64)) - now.Unix()) / 3600)
	want := []any{float64(0), 37.5, nil, float64(100)}[index%4]
	if withoutCloud[0][10] != nil || withoutCloud[0][11] != want {
		t.Fatalf("without cloud: %v", withoutCloud[0])
	}
	_, wide := request(`{"format":"compact","hours":24,"cloudLayers":1,"hourlyPrecipitation":1}`)
	if len(wide) != 16 {
		t.Fatalf("watch cap: %d", len(wide))
	}
	for _, bad := range []string{"2", "-1", "true", "1.5"} {
		status, _ := request(`{"hourlyPrecipitation":` + bad + `}`)
		if status != 400 {
			t.Errorf("invalid %s: %d", bad, status)
		}
	}
}

func TestHeavyRainNowcastOptIn(t *testing.T) {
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
		rows := buildCompactResponse(ApiResponseJSON{Forecast: []Forecast{*f}}, compactForecastOptions{hourlyPrecipitation: true}, now).Forecast
		if got := rows[0][7]; got != tc.want {
			t.Errorf("%s got %v want %s", tc.symbol, got, tc.want)
		}
	}
}
