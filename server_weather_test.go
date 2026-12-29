package main

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWeatherEndpointsRejectMissingWeatherAndRecover(t *testing.T) {
	for _, endpoint := range []string{"weather", "sync"} {
		for _, format := range []string{formatJSON, formatCompact} {
			for _, failure := range []struct {
				name   string
				status int
				body   string
			}{
				{"upstream", http.StatusServiceUnavailable, "YR temporarily unavailable"},
				{"empty", http.StatusOK, `{"properties":{"timeseries":[]}}`},
				{"api-error", http.StatusOK, `{"properties":{"meta":{"error":{"reason":"unavailable"}}}}`},
				{"invalid-time", http.StatusOK, `{"properties":{"timeseries":[{"time":"invalid"}]}}`},
				{"invalid-json", http.StatusOK, `invalid JSON`},
			} {
				t.Run(endpoint+"/"+format+"/"+failure.name, func(t *testing.T) {
					server := NewServer(Options{
						UserAgent: "Wake test",
						DataDir:   t.TempDir(),
						ApiKeys:   []ApiKey{{Key: "test", Type: apiKeyTypeFull}},
					})
					if _, err := writeLocation(server.options.LocationPath(), Position{Lat: 59, Lon: 10}, ""); err != nil {
						t.Fatal(err)
					}
					now := time.Date(2026, 12, 29, 11, 0, 0, 0, time.UTC)
					server.upstream.now = func() time.Time { return now }
					failed := true
					server.upstream.client = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
						switch req.URL.Path {
						case "/weatherapi/locationforecast/2.0/complete":
							if failed {
								r := testHTTPResponse(failure.status, failure.body)
								if failure.status == http.StatusOK {
									r.Header.Set("Expires", now.Add(4*time.Hour).Format(http.TimeFormat))
								}
								return r, nil
							}
							return testHTTPResponse(http.StatusOK, `{"properties":{"timeseries":[{"time":"2026-10-12T06:00:00Z","data":{"instant":{"details":{"air_temperature":9,"wind_speed":5}},"next_1_hours":{"summary":{"symbol_code":"fair_day"}}}}]}}`), nil
						case "/weatherapi/oceanforecast/2.0/complete":
							return testHTTPResponse(http.StatusOK, `{"properties":{"timeseries":[{"time":"2026-10-12T06:00:00Z","data":{"instant":{"details":{"sea_water_temperature":14.6}}}}]}}`), nil
						default:
							return testHTTPResponse(http.StatusOK, `{"properties":{"timeseries":[]}}`), nil
						}
					})}
					request := func() *httptest.ResponseRecorder {
						var req *http.Request
						if endpoint == "sync" {
							req = httptest.NewRequest(http.MethodPost, "/sync", strings.NewReader(`{"format":"`+format+`"}`))
						} else {
							req = httptest.NewRequest(http.MethodGet, "/weather?format="+format, nil)
						}
						req.Header.Set("X-Api-Key", "test")
						response := httptest.NewRecorder()
						if endpoint == "sync" {
							server.handleSync(response, req)
						} else {
							server.handleWeather(response, req)
						}
						return response
					}

					var logs bytes.Buffer
					originalOutput := log.Writer()
					log.SetOutput(&logs)
					defer log.SetOutput(originalOutput)
					response := request()
					var payload map[string]json.RawMessage
					if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
						t.Fatal(err)
					}
					if response.Code != http.StatusBadGateway || payload["error"] == nil || payload["forecast"] != nil {
						t.Fatalf("expected 502 error without forecast, got %d %s", response.Code, response.Body.String())
					}
					if !strings.Contains(logs.String(), "lat=59.0000 lon=10.0000") || !strings.Contains(logs.String(), "Weather unavailable") {
						t.Fatalf("missing failure context: %s", logs.String())
					}
					if failure.name == "upstream" && (!strings.Contains(logs.String(), "Locationforecast failed") || !strings.Contains(logs.String(), failure.body)) {
						t.Fatalf("upstream error not logged: %s", logs.String())
					}

					failed = false
					if failure.status == http.StatusOK {
						now = now.Add(4*time.Hour - time.Second)
						if w := request(); w.Code != http.StatusBadGateway {
							t.Fatal("unusable 200 must remain an error without refetching before Expires")
						}
						now = now.Add(time.Second)
					}
					response = request()
					if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "forecast") || strings.Contains(response.Body.String(), `"error"`) {
						t.Fatalf("expected recovery at the first permitted request, got %d %s", response.Code, response.Body.String())
					}
				})
			}
		}
	}
}
