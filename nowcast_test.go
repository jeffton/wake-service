package main

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

func TestFetchNowcastDataIgnoresPositionsOutsideCoverage(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		response := testHTTPResponse(http.StatusUnprocessableEntity, "outside coverage")
		response.Header.Set("X-ErrorClass", "Outsidegeographicarea")
		return response, nil
	})}

	data, rawBody, err := fetchNowcastData(client, "Wake test", Position{Lat: 37.754, Lon: 26.978})
	if err != nil {
		t.Fatalf("fetch nowcast data: %v", err)
	}
	if data != nil || rawBody != nil {
		t.Fatalf("data = %v, body = %q; want no nowcast outside coverage", data, rawBody)
	}
}

func TestNowcastKeepsHourlyPrecipitationSeparate(t *testing.T) {
	now := time.Date(2026, 8, 5, 5, 58, 0, 0, time.UTC)
	currentHour := now.Truncate(time.Hour).Unix()
	condition := "partly cloudy 40"
	temperature := 20.7
	windSpeed := 3.6
	windGust := 8.9
	windDirection := 140.0
	precipitationProbability := 12.3
	precipitationAmount := 0.0
	precipitation12Hours := 44.4
	forecasts := map[int64]*Forecast{
		currentHour: {
			TimeUnix:                 currentHour,
			Temperature:              &temperature,
			WindSpeed:                &windSpeed,
			WindGust:                 &windGust,
			WindDirection:            &windDirection,
			Condition:                &condition,
			Precipitation1Hour:       &precipitationProbability,
			PrecipitationAmount1Hour: &precipitationAmount,
			Precipitation12Hours:     &precipitation12Hours,
		},
	}
	weatherTimes := map[int64]bool{currentHour: true}

	var nowcast NowcastYrResponse
	if err := json.Unmarshal([]byte(`{
		"properties": {
			"meta": {"radar_coverage": "ok"},
			"timeseries": [{
				"time": "2026-08-05T06:00:00Z",
				"data": {
					"instant": {"details": {
						"air_temperature": 20.4,
						"precipitation_rate": 9.4,
						"wind_from_direction": 138.3,
						"wind_speed": 3.6,
						"wind_speed_of_gust": 12.4
					}},
					"next_1_hours": {
						"summary": {"symbol_code": "heavyrainshowersandthunder_day"},
						"details": {"precipitation_amount": 6.1}
					}
				}
			}]
		}
	}`), &nowcast); err != nil {
		t.Fatalf("unmarshal nowcast: %v", err)
	}

	current := applyNowcast(forecasts, weatherTimes, &nowcast, now)
	if current == nil || current.Time != currentHour+3600 || *current.PrecipitationAmount1Hour != 6.1 || *current.PrecipitationRate != 9.4 {
		t.Fatalf("expected 06:00 nowcast with rate 9.4 and 6.1 mm, got %+v", current)
	}
	got := forecasts[currentHour]
	if got.Condition == nil || *got.Condition != "thunder" {
		t.Fatalf("condition = %v, want thunder", got.Condition)
	}
	if got.Precipitation1Hour == nil || *got.Precipitation1Hour != 12.3 {
		t.Fatalf("precipitation probability = %v, want unchanged Locationforecast value 12.3", got.Precipitation1Hour)
	}
	if got.PrecipitationAmount1Hour == nil || *got.PrecipitationAmount1Hour != 0 {
		t.Fatalf("05–06 precipitation = %v, want 0", got.PrecipitationAmount1Hour)
	}
	if got.Precipitation12Hours == nil || *got.Precipitation12Hours != 44.4 {
		t.Fatalf("12-hour precipitation probability = %v, want 44.4", got.Precipitation12Hours)
	}
	if got.Temperature == nil || *got.Temperature != 20.4 {
		t.Fatalf("temperature = %v, want 20.4", got.Temperature)
	}
	if got.WindGust == nil || *got.WindGust != 12.4 {
		t.Fatalf("wind gust = %v, want 12.4", got.WindGust)
	}
}

func TestDryNowcastPreservesLocationForecastPrecipitationAndCondition(t *testing.T) {
	now := time.Date(2026, 8, 5, 5, 58, 0, 0, time.UTC)
	currentHour := now.Truncate(time.Hour).Unix()
	probability := 44.4
	condition := "partly cloudy 80"
	gust := 9.5
	forecasts := map[int64]*Forecast{currentHour: {
		TimeUnix:             currentHour,
		WindGust:             &gust,
		Precipitation12Hours: &probability,
		Condition:            &condition,
	}}
	nowcast := &NowcastYrResponse{}
	nowcast.Properties.Meta.RadarCoverage = "ok"
	entry := NowcastTimeseriesEntry{Time: "2026-08-05T06:00:00Z"}
	rate := 0.0
	amount := 0.0
	entry.Data.Instant.Details.PrecipitationRate = &rate
	entry.Data.Next1Hours.Details.PrecipitationAmount = &amount
	entry.Data.Next1Hours.Summary.SymbolCode = "clearsky_day"
	nowcast.Properties.Timeseries = append(nowcast.Properties.Timeseries, entry)

	current := applyNowcast(forecasts, map[int64]bool{currentHour: true}, nowcast, now)
	if current == nil || *current.PrecipitationAmount1Hour != 0 || *current.PrecipitationRate != 0 {
		t.Fatal("explicit dry nowcast missing")
	}
	if got := forecasts[currentHour].Precipitation12Hours; got == nil || *got != 44.4 {
		t.Fatalf("12-hour precipitation probability = %v, want preserved value 44.4", got)
	}
	if got := forecasts[currentHour].Condition; got == nil || *got != "partly cloudy 80" {
		t.Fatalf("condition = %v, want preserved Locationforecast condition", got)
	}
	if got := forecasts[currentHour].WindGust; got == nil || *got != 9.5 {
		t.Fatalf("wind gust = %v, want preserved Locationforecast value 9.5", got)
	}
}

func TestRollingRainDoesNotChangeHourlyTotals(t *testing.T) {
	start := time.Date(2026, 8, 5, 5, 0, 0, 0, time.UTC)
	for _, minute := range []int{15, 58} {
		now := start.Add(time.Duration(minute) * time.Minute)
		location := &WeatherYrResponse{}
		for i := 0; i < 48; i++ {
			e := WeatherTimeseriesEntry{Time: start.Add(time.Duration(i) * time.Hour).Format(time.RFC3339)}
			amount := 0.0
			if i == 1 || i == 24 {
				amount = 6.1
			}
			e.Data.Next1Hours.Details.PrecipitationAmount = &amount
			location.Properties.Timeseries = append(location.Properties.Timeseries, e)
		}
		response := ApiResponseJSON{}
		forecasts := make(map[int64]*Forecast)
		times := addWeatherForecast(&response, forecasts, location)
		n := &NowcastYrResponse{}
		n.Properties.Meta.RadarCoverage = "ok"
		sample := now.Round(5 * time.Minute)
		entry := NowcastTimeseriesEntry{Time: sample.Format(time.RFC3339)}
		entry.Data.Next1Hours.Details.PrecipitationAmount = floatPtr(6.1)
		n.Properties.Timeseries = []NowcastTimeseriesEntry{entry}
		response.Nowcast = applyNowcast(forecasts, times, n, now)
		response.Forecast = sortedWeatherForecasts(forecasts, times)
		for _, hours := range []int{24, 48} {
			compact := buildCompactResponse(response, hours, now)
			if compact.Nowcast == nil || compact.Nowcast.Time != sample.Unix() || compact.Nowcast.PrecipitationRate != nil {
				t.Fatalf("incorrect radar timestamp or invented rate: %+v", compact.Nowcast)
			}
			var total float64
			for _, row := range compact.Forecast {
				if row[9] != nil || row[11] != nil {
					t.Fatalf("invented rain probability: %v", row)
				}
				total += row[12].(float64)
			}
			if want := 6.1 * float64(hours/24); total != want {
				t.Errorf("%v: %dh total %v, want %v", now, hours, total, want)
			}
		}
	}
}

func TestDryNowcastClearsRainIconOnly(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 15, 0, 0, time.UTC)
	hour := now.Truncate(time.Hour).Unix()
	condition := "rain"
	forecast := &Forecast{Condition: &condition, HeavyRain: true, PrecipitationAmount1Hour: floatPtr(0.2)}
	n := &NowcastYrResponse{}
	n.Properties.Meta.RadarCoverage = "ok"
	e := NowcastTimeseriesEntry{Time: now.Format(time.RFC3339)}
	e.Data.Next1Hours.Summary.SymbolCode = "cloudy"
	e.Data.Next1Hours.Details.PrecipitationAmount = floatPtr(0)
	n.Properties.Timeseries = []NowcastTimeseriesEntry{e}
	applyNowcast(map[int64]*Forecast{hour: forecast}, map[int64]bool{hour: true}, n, now)
	row := forecastToCompactArray(*forecast)
	if row[7] != "cloudy" || row[12] != 0.2 {
		t.Fatalf("expected a dry icon and 0.2 mm for 12–13, got %v", row)
	}
}

func TestStaleNowcastDoesNotOverrideForecast(t *testing.T) {
	now := time.Date(2026, 8, 5, 5, 58, 0, 0, time.UTC)
	currentHour := now.Truncate(time.Hour).Unix()
	condition := "clear"
	forecasts := map[int64]*Forecast{currentHour: {TimeUnix: currentHour, Condition: &condition}}
	nowcast := &NowcastYrResponse{}
	nowcast.Properties.Meta.RadarCoverage = "ok"
	entry := NowcastTimeseriesEntry{Time: "2026-08-05T05:30:00Z"}
	entry.Data.Next1Hours.Summary.SymbolCode = "rain"
	nowcast.Properties.Timeseries = append(nowcast.Properties.Timeseries, entry)

	applyNowcast(forecasts, map[int64]bool{currentHour: true}, nowcast, now)
	if got := *forecasts[currentHour].Condition; got != "clear" {
		t.Fatalf("condition = %q, want clear", got)
	}
}

func TestNowcastWithoutRadarCoverageDoesNotOverrideForecast(t *testing.T) {
	now := time.Date(2026, 8, 5, 5, 58, 0, 0, time.UTC)
	currentHour := now.Truncate(time.Hour).Unix()
	condition := "clear"
	forecasts := map[int64]*Forecast{currentHour: {TimeUnix: currentHour, Condition: &condition}}
	nowcast := &NowcastYrResponse{}
	nowcast.Properties.Meta.RadarCoverage = "no coverage"
	nowcast.Properties.Timeseries = append(nowcast.Properties.Timeseries, NowcastTimeseriesEntry{Time: "2026-08-05T06:00:00Z"})

	applyNowcast(forecasts, map[int64]bool{currentHour: true}, nowcast, now)
	if got := *forecasts[currentHour].Condition; got != "clear" {
		t.Fatalf("condition = %q, want clear", got)
	}
}
