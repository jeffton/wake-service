package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func mockUpstream(t *testing.T, handler http.HandlerFunc) (*upstream, *time.Time) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client := server.Client()
	transport := client.Transport
	client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		req = req.Clone(req.Context())
		req.URL.Scheme = "http"
		req.URL.Host = server.Listener.Addr().String()
		return transport.RoundTrip(req)
	})
	now := time.Date(2026, 12, 29, 11, 0, 0, 0, time.UTC)
	u := newUpstream(client, "Wake test")
	u.now = func() time.Time { return now }
	return u, &now
}

func TestIndependentForecastExpiryAndCoordinateSharing(t *testing.T) {
	var location, ocean, nowcast atomic.Int32
	u, now := mockUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		if r.UserAgent() != "Wake test" || r.URL.RawQuery != "lat=55.6050&lon=13.0001" {
			t.Errorf("unexpected upstream request %s %s", r.UserAgent(), r.URL)
		}
		switch r.URL.Path {
		case "/weatherapi/locationforecast/2.0/complete":
			location.Add(1)
			w.Header().Set("Expires", "Tue, 29 Dec 2026 11:02:00 GMT")
			fmt.Fprint(w, `{"properties":{"meta":{"units":{"air_temperature_percentile_10":"celsius"}},"timeseries":[{"time":"2026-12-29T11:00:00Z"}]}}`)
		case "/weatherapi/oceanforecast/2.0/complete":
			ocean.Add(1)
			w.Header().Set("Expires", "Tue, 29 Dec 2026 12:00:00 GMT")
			fmt.Fprint(w, `{"properties":{"timeseries":[]}}`)
		case "/weatherapi/nowcast/2.0/complete":
			nowcast.Add(1)
			w.Header().Set("Expires", "Tue, 29 Dec 2026 11:03:00 GMT")
			fmt.Fprint(w, `{"properties":{"timeseries":[]}}`)
		default:
			t.Errorf("unexpected URL %s", r.URL)
		}
	})
	s := NewServer(Options{ApiKeys: []ApiKey{{Key: "test", Type: apiKeyTypeWeather}}})
	s.upstream = u
	check := func(query string, want [3]int32) {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/weather?"+query, nil)
		req.Header.Set(apiKeyHeader, "test")
		s.handleWeather(w, req)
		got := [3]int32{location.Load(), ocean.Load(), nowcast.Load()}
		if w.Code != 200 || got != want {
			t.Fatalf("status %d, requests (location, ocean, nowcast) = %v, want %v", w.Code, got, want)
		}
	}
	check("lat=55.605034&lon=13.000063", [3]int32{1, 1, 1})
	*now = now.Add(2 * time.Minute)
	check("lat=55.604996&lon=13.000109&format=compact", [3]int32{1, 1, 1})
	*now = now.Add(time.Minute)
	check("lat=55.6050&lon=13.0001", [3]int32{1, 1, 2})
	*now = now.Add(27 * time.Minute)
	check("lat=55.6050&lon=13.0001", [3]int32{2, 1, 3})
}

func TestGlobalLocationRevalidation(t *testing.T) {
	const modified = "Tue, 29 Dec 2026 10:34:12 GMT"
	const body = `{"properties":{"meta":{"units":{"air_temperature":"celsius"}}}}`
	var calls atomic.Int32
	u, now := mockUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 1 {
			if r.Header.Get("If-Modified-Since") != "" {
				t.Error("initial request must be unconditional")
			}
			w.Header().Set("Last-Modified", modified)
			w.Header().Set("Expires", "Tue, 29 Dec 2026 11:30:00 GMT")
			fmt.Fprint(w, body)
			return
		}
		if r.Header.Get("If-Modified-Since") != modified {
			t.Error("missing original validator")
		}
		if n == 2 {
			w.Header().Set("Expires", "Tue, 29 Dec 2026 18:00:00 GMT")
			w.WriteHeader(304)
			return
		}
		fmt.Fprint(w, "new")
	})
	url := forecastURL(weatherForecastURL, Position{48.8647, 2.349})
	for _, tc := range []struct {
		advance time.Duration
		calls   int32
		want    string
	}{
		{0, 1, body}, {179 * time.Minute, 1, body}, {time.Minute, 2, body},
		{239 * time.Minute, 2, body}, {time.Minute, 3, "new"},
	} {
		*now = now.Add(tc.advance)
		got, err := u.get(context.Background(), url)
		if err != nil || string(got) != tc.want || calls.Load() != tc.calls {
			t.Fatalf("%s: calls=%d, body=%s err=%v", now, calls.Load(), got, err)
		}
	}
}

func TestSharedMissAndThrottling(t *testing.T) {
	var calls atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	u, now := mockUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			close(started)
			<-release
			w.Header().Set("Expires", "Tue, 29 Dec 2026 11:15:00 GMT")
			w.WriteHeader(203)
			fmt.Fprint(w, "weather")
		case 2:
			w.Header().Set("Retry-After", "90")
			w.WriteHeader(429)
		default:
			fmt.Fprint(w, "recovered")
		}
	})
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			body, err := u.get(context.Background(), nowcastURL)
			if err != nil || string(body) != "weather" {
				t.Errorf("shared result: %s %v", body, err)
			}
		}()
	}
	<-started
	close(release)
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("parallel calls: %d", calls.Load())
	}
	if _, err := u.get(context.Background(), oceanForecastURL); err == nil {
		t.Fatal("expected 429 to reach caller")
	}
	*now = now.Add(89 * time.Second)
	if _, err := u.get(context.Background(), weatherForecastURL); err == nil || calls.Load() != 2 {
		t.Fatal("must not issue another MET call during Retry-After")
	}
	if b, err := u.get(context.Background(), nowcastURL); err != nil || string(b) != "weather" {
		t.Fatal("fresh cache should remain available")
	}
	*now = now.Add(time.Second)
	if b, err := u.get(context.Background(), weatherForecastURL); err != nil || string(b) != "recovered" {
		t.Fatal("expected recovery after Retry-After")
	}
}

func TestOutsideCoverageSkipsRepeatedMETCalls(t *testing.T) {
	var met, marine atomic.Int32
	u, now := mockUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/marine" {
			marine.Add(1)
			fmt.Fprint(w, `{"hourly":{"time":[1785801600],"wave_height":[0.42],"wave_direction":[315],"sea_surface_temperature":[24.8]}}`)
			return
		}
		met.Add(1)
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("X-ErrorClass", "Outsidegeographicarea")
		w.WriteHeader(422)
		fmt.Fprint(w, "outside coverage")
	})
	pos := Position{40.71, -74.01}
	for _, want := range []int32{1, 1, 2} {
		ocean, _, err := u.fetchOceanData(pos)
		if err != nil || ocean == nil || *ocean.Timeseries[0].WaveHeight != 0.42 {
			t.Fatalf("marine result %v: %v", ocean, err)
		}
		current, _, err := u.fetchNowcastData(pos)
		if err != nil || current != nil || met.Load() != 2*want || marine.Load() != want {
			t.Fatalf("nowcast %v, err %v, calls MET=%d marine=%d", current, err, met.Load(), marine.Load())
		}
		*now = now.Add(time.Minute)
	}
}

func TestRadarSharesMetadataAndReusesFixedSlices(t *testing.T) {
	var axis, catalog, slices atomic.Int32
	first := time.Date(2026, 12, 29, 10, 50, 0, 0, time.UTC)
	u, now := mockUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/catalog.xml"):
			catalog.Add(1)
			fmt.Fprintf(w, `<catalog><dataset><dataset urlPath="%s20261229T110000Z.nc"/></dataset></catalog>`, radarMETRun)
		case r.URL.RawQuery == "time":
			axis.Add(1)
			w.Write(radarMETFixtureTimes(first, 3))
		case strings.HasPrefix(r.URL.RawQuery, "lwe_precipitation_rate"):
			slices.Add(1)
			if strings.Contains(r.URL.Path, "/radarnowcasting/") {
				w.Write(radarMETFixtureFrames(first.Add(15*time.Minute), 6, true))
			} else {
				w.Write(radarMETFixtureFrames(first, 3, true))
			}
		default:
			t.Errorf("unexpected THREDDS URL: %s", r.URL)
		}
	})
	check := func(lon float64, want [3]int32) {
		t.Helper()
		d, err := u.fetchRadar(context.Background(), *now, 55.604, lon)
		got := [3]int32{axis.Load(), catalog.Load(), slices.Load()}
		if err != nil || d == nil || d.Times[0] != first || got != want {
			t.Fatalf("axis, catalog, slices: %v want %v, err=%v", got, want, err)
		}
	}
	check(13.0038, [3]int32{1, 1, 2})
	check(13.03, [3]int32{1, 1, 4})
	*now = now.Add(radarMETStep)
	check(13.0038, [3]int32{2, 2, 4})
}
