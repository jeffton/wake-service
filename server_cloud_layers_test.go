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
		ApiKeys:   []ApiKey{{Key: "test", Type: apiKeyTypeFull}},
	})
	if _, err := writeLocation(server.options.LocationPath(), Position{Lat: 59, Lon: 10}, ""); err != nil {
		t.Fatal(err)
	}

	start := time.Date(2026, 12, 7, 6, 0, 0, 0, time.UTC)
	fields := []string{
		`,"cloud_area_fraction_high":37.6,"cloud_area_fraction_medium":64.5,"cloud_area_fraction_low":0.4`,
		`,"cloud_area_fraction_medium":100,"cloud_area_fraction_low":0`,
		`,"cloud_area_fraction_high":0,"cloud_area_fraction_medium":0,"cloud_area_fraction_low":0`,
		"",
	}
	entries := make([]string, 14)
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

	request := func(method, url, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, url, strings.NewReader(body))
		req.Header.Set("X-Api-Key", "test")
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

	standardJSON := request(http.MethodPost, "/sync", `{}`)
	optInJSON := request(http.MethodPost, "/sync", `{"format":"json","cloudLayers":1}`)
	if standardJSON.Code != http.StatusOK || optInJSON.Code != http.StatusOK || standardJSON.Body.String() != optInJSON.Body.String() {
		t.Fatalf("cloudLayers changed JSON output: %d / %d", standardJSON.Code, optInJSON.Code)
	}
	var payload ApiResponseJSON
	if err := json.Unmarshal(optInJSON.Body.Bytes(), &payload); err != nil || len(payload.Forecast) != len(entries) {
		t.Fatalf("JSON forecast: entries = %d, error = %v", len(payload.Forecast), err)
	}
	if locationHits != 1 {
		t.Errorf("Locationforecast fetched %d times; want 1 across formats", locationHits)
	}

	for _, invalid := range []string{"2", "-1", "1.5", "true", `"1"`} {
		response := request(http.MethodPost, "/sync", `{"format":"compact","cloudLayers":`+invalid+`}`)
		if response.Code != http.StatusBadRequest {
			t.Errorf("cloudLayers %s: got HTTP %d; want 400", invalid, response.Code)
		}
	}
}
