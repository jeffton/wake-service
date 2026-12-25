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
	entries := make([]string, 51)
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

	standard := compact(http.MethodPost, "/sync", `{"format":"compact"}`)
	if len(standard) != 12 {
		t.Fatalf("default window: got %d rows, want 12", len(standard))
	}
	packed := []string{"2507008", "16737280", "0", "null"}
	checkRows := func(rows [][]json.RawMessage) {
		t.Helper()
		for i, row := range rows {
			if len(row) != 12 || string(row[11]) != "null" {
				t.Fatalf("row %d: want 12 fields and null hourly probability, got %s", i, row)
			}
			var rowTime int64
			if err := json.Unmarshal(row[0], &rowTime); err != nil {
				t.Fatal(err)
			}
			entry := int((rowTime - start.Unix()) / 3600)
			if got, want := string(row[10]), packed[entry%len(packed)]; got != want {
				t.Errorf("row %d cloud layers = %s; want %s", i, got, want)
			}
		}
	}
	checkRows(standard)
	if got := compact(http.MethodGet, "/weather?format=compact&hours=24", ""); !reflect.DeepEqual(got, standard) {
		t.Error("/weather did not use the same compact layout and default window")
	}
	for _, value := range []string{"0", "null"} {
		if got := compact(http.MethodPost, "/sync", `{"format":"compact","hours":`+value+"}"); !reflect.DeepEqual(got, standard) {
			t.Errorf("hours %s changed the default window", value)
		}
	}

	wide := compact(http.MethodPost, "/sync", `{"format":"compact","hours":24}`)
	if len(wide) != 24 {
		t.Fatalf("24-hour window: got %d rows, want 24", len(wide))
	}
	checkRows(wide)
	wideByTime := make(map[string][]json.RawMessage)
	for _, row := range wide {
		wideByTime[string(row[0])] = row
	}

	twoDay := compact(http.MethodPost, "/sync", `{"format":"compact","hours":48}`)
	if len(twoDay) != 48 {
		t.Fatalf("48-hour window: got %d rows, want 48", len(twoDay))
	}
	checkRows(twoDay)
	for i, row := range wide {
		if !reflect.DeepEqual(twoDay[i], row) {
			t.Errorf("48-hour row %d differed from 24-hour window: %s vs %s", i, twoDay[i], row)
		}
	}

	standardJSON := request(http.MethodPost, "/sync", `{}`)
	if got := request(http.MethodGet, "/weather?format=json", ""); got.Code != http.StatusOK || got.Body.String() != standardJSON.Body.String() {
		t.Fatalf("/weather JSON did not match /sync JSON: %d / %d", got.Code, standardJSON.Code)
	}
	var payload ApiResponseJSON
	if err := json.Unmarshal(standardJSON.Body.Bytes(), &payload); standardJSON.Code != http.StatusOK || err != nil || len(payload.Forecast) != len(entries) {
		t.Fatalf("JSON forecast: HTTP %d, entries = %d, error = %v", standardJSON.Code, len(payload.Forecast), err)
	}

	apiKey = "watch"
	for _, reqHours := range []int{24, 48} {
		limited := compact(http.MethodPost, "/sync", fmt.Sprintf(`{"format":"compact","hours":%d}`, reqHours))
		if len(limited) != 14 {
			t.Fatalf("watch key (%dh): want 14 rows, got %d", reqHours, len(limited))
		}
		for i, row := range limited {
			if base, ok := wideByTime[string(row[0])]; ok && !reflect.DeepEqual(row, base) {
				t.Errorf("watch key (%dh) changed row %d: %s", reqHours, i, row)
			}
		}
	}
	if got := compact(http.MethodPost, "/sync", `{"format":"compact"}`); !reflect.DeepEqual(got, standard) {
		t.Error("watch key changed the default window")
	}
	if got := request(http.MethodPost, "/sync", `{"format":"json","hours":24}`); got.Code != http.StatusOK || got.Body.String() != standardJSON.Body.String() {
		t.Error("watch key changed JSON output")
	}
	if locationHits != 1 {
		t.Errorf("Locationforecast fetched %d times; want 1 across formats", locationHits)
	}

	for _, invalid := range []string{"12", "25", "49", "-1", "24.5", "true", `"24"`} {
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
	for _, minutes := range []int{-60, 0, 30, 60, 12 * 60, 13 * 60, 14 * 60, 23 * 60, 24 * 60, 29 * 60, 47 * 60, 48 * 60, 50 * 60} {
		response.Forecast = append(response.Forecast, Forecast{TimeUnix: start.Add(time.Duration(minutes) * time.Minute).Unix()})
	}

	for _, tc := range []struct {
		hours int
		want  []int
	}{
		{14, []int{0, 1, 12, 13}},
		{24, []int{0, 1, 12, 13, 14, 23}},
		{48, []int{0, 1, 12, 13, 14, 23, 24, 29, 47}},
	} {
		rows := buildCompactResponse(response, tc.hours, now).Forecast
		if len(rows) != len(tc.want) {
			t.Fatalf("%d-hour forecast has %d rows; want %d", tc.hours, len(rows), len(tc.want))
		}
		for i, hours := range tc.want {
			want := start.Add(time.Duration(hours) * time.Hour).Unix()
			if row := rows[i]; len(row) != 12 || row[0] != want || row[10] != nil || row[11] != nil {
				t.Errorf("%d-hour forecast: row %d = %v; want time %d and null layers", tc.hours, i, row, want)
			}
		}
	}
}
