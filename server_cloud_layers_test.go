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

func TestSyncCompactCloudLayers(t *testing.T) {
	server := NewServer(Options{
		UserAgent: "Wake test",
		DataDir:   t.TempDir(),
		ApiKeys: []ApiKey{
			{Key: "test", Type: apiKeyTypeFull},
			{Key: "watch", Type: apiKeyTypeFull, MaxCloudSyncHours: 14},
		},
	})
	if _, err := writeLocation(server.options.LocationPath(), Position{Lat: 59, Lon: 10}, ""); err != nil {
		t.Fatal(err)
	}

	start := time.Now().Truncate(time.Hour).Add(-time.Hour)
	fields := []string{
		`,"cloud_area_fraction_high":37.6,"cloud_area_fraction_medium":64.5,"cloud_area_fraction_low":0.4`,
		`,"cloud_area_fraction_medium":100,"cloud_area_fraction_low":0`,
		`,"cloud_area_fraction_high":0,"cloud_area_fraction_medium":0,"cloud_area_fraction_low":0`,
		"",
	}
	entries := make([]string, 27)
	for i := range entries {
		hour := start.Add(time.Duration(i) * time.Hour)
		entries[i] = fmt.Sprintf(`{"time":%q,"data":{"instant":{"details":{"air_temperature":9,"cloud_area_fraction":80%s}}}}`,
			hour.Format(time.RFC3339), fields[i%len(fields)])
	}
	locationHits := 0
	server.httpClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/weatherapi/locationforecast/2.0/complete" {
			locationHits++
			return testHTTPResponse(http.StatusOK, `{"properties":{"timeseries":[`+strings.Join(entries, ",")+`]}}`), nil
		}
		return testHTTPResponse(http.StatusOK, `{"properties":{"timeseries":[]}}`), nil
	})}

	apiKey := "test"
	request := func(method, url, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, url, strings.NewReader(body))
		req.Header.Set(apiKeyHeader, apiKey)
		response := httptest.NewRecorder()
		if method == http.MethodPost {
			server.handleSync(response, req)
		} else {
			server.handleWeather(response, req)
		}
		return response
	}
	compact := func(method, url, body string) [][]json.RawMessage {
		t.Helper()
		response := request(method, url, body)
		var payload struct {
			Forecast [][]json.RawMessage
		}
		if err := json.Unmarshal(response.Body.Bytes(), &payload); response.Code != http.StatusOK || err != nil {
			t.Fatalf("compact response: HTTP %d %s (decode: %v)", response.Code, response.Body.String(), err)
		}
		return payload.Forecast
	}

	optIn := compact(http.MethodPost, "/sync", `{"format":"compact","cloudLayers":1}`)
	legacy := compact(http.MethodPost, "/sync", `{"format":"compact"}`)
	if len(optIn) != 12 || len(legacy) != 12 {
		t.Fatalf("forecast window: opt-in = %d, standard = %d; want 12 each", len(optIn), len(legacy))
	}
	packed := []string{"2507008", "16737280", "0", "null"}
	for i, row := range optIn {
		if len(row) != 11 || len(legacy[i]) != 10 || !reflect.DeepEqual(row[:10], legacy[i]) {
			t.Fatalf("row %d: opt-in %s does not extend standard row %s", i, row, legacy[i])
		}
		if got := string(row[10]); got != packed[i%len(packed)] {
			t.Errorf("row %d packed layers = %s; want %s", i, got, packed[i%len(packed)])
		}
		wantTime := start.Add(time.Duration(i) * time.Hour).Unix()
		if string(row[0]) != fmt.Sprint(wantTime) {
			t.Errorf("row %d time = %s; want %d", i, row[0], wantTime)
		}
	}

	for _, disabled := range []string{"0", "null"} {
		if got := compact(http.MethodPost, "/sync?cloudLayers=1", `{"format":"compact","cloudLayers":`+disabled+`}`); !reflect.DeepEqual(got, legacy) {
			t.Errorf("cloudLayers %s changed the standard rows", disabled)
		}
	}
	if got := compact(http.MethodGet, "/weather?format=compact&cloudLayers=1", ""); !reflect.DeepEqual(got, legacy) {
		t.Error("/weather returned different compact rows")
	}

	wide := compact(http.MethodPost, "/sync", `{"format":"compact","hours":24}`)
	wideWithLayers := compact(http.MethodPost, "/sync", `{"format":"compact","hours":24,"cloudLayers":1}`)
	if len(wide) != 24 || len(wideWithLayers) != 24 {
		t.Fatalf("24-hour window: got %d rows without cloud layers and %d with them", len(wide), len(wideWithLayers))
	}
	legacyByTime := make(map[string][]json.RawMessage)
	for _, row := range wide {
		if len(row) != 10 {
			t.Fatalf("24-hour row without layers = %s; want 10 fields", row)
		}
		legacyByTime[string(row[0])] = row
	}
	var firstUnix int64
	if err := json.Unmarshal(wideWithLayers[0][0], &firstUnix); err != nil {
		t.Fatal(err)
	}
	firstEntry := int((firstUnix - start.Unix()) / 3600)
	layersByTime := make(map[string][]json.RawMessage)
	for i, row := range wideWithLayers {
		if len(row) != 11 {
			t.Fatalf("24-hour row with layers = %s; want 11 fields", row)
		}
		layersByTime[string(row[0])] = row
		if base, ok := legacyByTime[string(row[0])]; ok && !reflect.DeepEqual(row[:10], base) {
			t.Errorf("24-hour row %d: opt-in %s does not extend row %s", i, row, base)
		}
		if got := string(row[10]); got != packed[(firstEntry+i)%len(packed)] {
			t.Errorf("24-hour row %d packed layers = %s", i, got)
		}
		if got, want := string(row[0]), fmt.Sprint(firstUnix+int64(i)*3600); got != want {
			t.Errorf("24-hour row %d timestamp = %s; want %s", i, got, want)
		}
	}

	for _, layers := range []string{"0", "1"} {
		body := `{"format":"compact","cloudLayers":` + layers
		standard := request(http.MethodPost, "/sync", body+"}")
		for _, value := range []string{"0", "null"} {
			explicit := request(http.MethodPost, "/sync", body+`,"hours":`+value+"}")
			if explicit.Code != http.StatusOK || explicit.Body.String() != standard.Body.String() {
				t.Errorf("cloudLayers %s hours %s changed the standard wire response", layers, value)
			}
		}
	}
	if got := compact(http.MethodGet, "/weather?format=compact&hours=24", ""); !reflect.DeepEqual(got, legacy) {
		t.Error("/weather returned different compact rows with hours=24")
	}

	standardJSON := request(http.MethodPost, "/sync", `{}`)
	optInJSON := request(http.MethodPost, "/sync", `{"format":"json","cloudLayers":1,"hours":24}`)
	if standardJSON.Code != http.StatusOK || optInJSON.Code != http.StatusOK || standardJSON.Body.String() != optInJSON.Body.String() {
		t.Fatalf("cloudLayers changed JSON output: %d / %d", standardJSON.Code, optInJSON.Code)
	}
	var payload ApiResponseJSON
	if err := json.Unmarshal(optInJSON.Body.Bytes(), &payload); err != nil || len(payload.Forecast) != len(entries) {
		t.Fatalf("JSON forecast: entries = %d, error = %v", len(payload.Forecast), err)
	}
	apiKey = "watch"
	limited := compact(http.MethodPost, "/sync", `{"format":"compact","hours":24,"cloudLayers":1}`)
	if len(limited) != 14 {
		t.Fatalf("watch key: want 14 rows, got %d", len(limited))
	}
	for i, row := range limited {
		if !reflect.DeepEqual(row, layersByTime[string(row[0])]) {
			t.Errorf("watch key changed row %d: %s", i, row)
		}
	}
	if got := compact(http.MethodPost, "/sync", `{"format":"compact","hours":24}`); len(got) != 24 || len(got[0]) != 10 {
		t.Error("watch key changed compact rows without cloud layers")
	}
	if got := compact(http.MethodPost, "/sync", `{"format":"compact","cloudLayers":1}`); !reflect.DeepEqual(got, optIn) {
		t.Error("watch key changed the standard cloud window")
	}
	if got := request(http.MethodPost, "/sync", `{"format":"json","hours":24,"cloudLayers":1}`); got.Body.String() != standardJSON.Body.String() {
		t.Error("watch key changed JSON output")
	}
	apiKey = "test"
	if locationHits != 1 {
		t.Errorf("Locationforecast fetched %d times; want 1 across formats", locationHits)
	}

	for _, invalid := range []string{"2", "-1", "1.5", "true", `"1"`} {
		response := request(http.MethodPost, "/sync", `{"format":"compact","cloudLayers":`+invalid+`}`)
		if response.Code != http.StatusBadRequest {
			t.Errorf("cloudLayers %s: got HTTP %d; want 400", invalid, response.Code)
		}
	}
	for _, invalid := range []string{"12", "25", "-1", "24.5", "true", `"24"`} {
		response := request(http.MethodPost, "/sync", `{"format":"compact","hours":`+invalid+`}`)
		if response.Code != http.StatusBadRequest {
			t.Errorf("hours %s: got HTTP %d; want 400", invalid, response.Code)
		}
	}
}

func TestCompactHourlyWindowsSkipGapsAcrossClockChange(t *testing.T) {
	stockholm, err := time.LoadLocation("Europe/Stockholm")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 10, 25, 0, 1, 0, 0, time.UTC).In(stockholm)
	start := now.Truncate(time.Hour)
	response := ApiResponseJSON{RequestTime: now.Add(-2 * time.Minute).Unix()}
	for _, minutes := range []int{-60, 0, 30, 60, 12 * 60, 13 * 60, 14 * 60, 23 * 60, 24 * 60, 29 * 60} {
		response.Forecast = append(response.Forecast, Forecast{TimeUnix: start.Add(time.Duration(minutes) * time.Minute).Unix()})
	}

	for _, tc := range []struct {
		hours int
		want  []int
	}{
		{14, []int{0, 1, 12, 13}},
		{24, []int{0, 1, 12, 13, 14, 23}},
	} {
		rows := buildCompactResponse(response, compactForecastOptions{hours: tc.hours, cloudLayers: true}, now).Forecast
		if len(rows) != len(tc.want) {
			t.Fatalf("%d-hour forecast has %d rows; want %d", tc.hours, len(rows), len(tc.want))
		}
		for i, hours := range tc.want {
			want := start.Add(time.Duration(hours) * time.Hour).Unix()
			if row := rows[i]; len(row) != 11 || row[0] != want || row[10] != nil {
				t.Errorf("%d-hour forecast: row %d = %v; want time %d and null layers", tc.hours, i, row, want)
			}
		}
	}
}
