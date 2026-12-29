package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"time"
)

const (
	oceanForecastURL   = "https://api.met.no/weatherapi/oceanforecast/2.0/complete"
	weatherForecastURL = "https://api.met.no/weatherapi/locationforecast/2.0/complete"
	nowcastURL         = "https://api.met.no/weatherapi/nowcast/2.0/complete"
)

type OceanForecastData struct {
	Position   *Coordinates
	APIError   any
	Timeseries []OceanForecastEntry
}

type OceanForecastEntry struct {
	Time           int64
	SeaTemperature *float64
	WaveHeight     *float64
	WaveDirection  *float64
}

const oceanNoDataError = "no data at the given location"

type OceanYrResponse struct {
	Geometry struct {
		Coordinates []float64 `json:"coordinates"`
	} `json:"geometry"`
	Properties struct {
		Meta struct {
			Error any `json:"error"`
		} `json:"meta"`
		Timeseries []struct {
			Time string `json:"time"`
			Data struct {
				Instant struct {
					Details struct {
						SeaWaterTemperature         float64 `json:"sea_water_temperature"`
						SeaSurfaceWaveHeight        float64 `json:"sea_surface_wave_height"`
						SeaSurfaceWaveFromDirection float64 `json:"sea_surface_wave_from_direction"`
					} `json:"details"`
				} `json:"instant"`
			} `json:"data"`
		} `json:"timeseries"`
	} `json:"properties"`
}

type WeatherYrResponse struct {
	Geometry struct {
		Coordinates []float64 `json:"coordinates"`
	} `json:"geometry"`
	Properties struct {
		Meta struct {
			Error map[string]interface{} `json:"error"`
		} `json:"meta"`
		Timeseries []WeatherTimeseriesEntry `json:"timeseries"`
	} `json:"properties"`
}

type NowcastYrResponse struct {
	Geometry struct {
		Coordinates []float64 `json:"coordinates"`
	} `json:"geometry"`
	Properties struct {
		Meta struct {
			UpdatedAt     string `json:"updated_at"`
			RadarCoverage string `json:"radar_coverage"`
		} `json:"meta"`
		Timeseries []NowcastTimeseriesEntry `json:"timeseries"`
	} `json:"properties"`
}

type NowcastTimeseriesEntry struct {
	Time string `json:"time"`
	Data struct {
		Instant struct {
			Details struct {
				AirTemperature           *float64 `json:"air_temperature"`
				PrecipitationRate        *float64 `json:"precipitation_rate"`
				WindFromDirection        *float64 `json:"wind_from_direction"`
				WindSpeed                *float64 `json:"wind_speed"`
				WindSpeedOfGust          *float64 `json:"wind_speed_of_gust"`
				UltravioletIndexClearSky *float64 `json:"ultraviolet_index_clear_sky"`
			} `json:"details"`
		} `json:"instant"`
		Next1Hours struct {
			Summary struct {
				SymbolCode string `json:"symbol_code"`
			} `json:"summary"`
			Details struct {
				PrecipitationAmount *float64 `json:"precipitation_amount"`
			} `json:"details"`
		} `json:"next_1_hours"`
	} `json:"data"`
}

type WeatherTimeseriesEntry struct {
	Time string `json:"time"`
	Data struct {
		Instant struct {
			Details struct {
				AirTemperature           float64  `json:"air_temperature"`
				CloudAreaFraction        float64  `json:"cloud_area_fraction"`
				CloudAreaFractionLow     *float64 `json:"cloud_area_fraction_low"`
				CloudAreaFractionMedium  *float64 `json:"cloud_area_fraction_medium"`
				CloudAreaFractionHigh    *float64 `json:"cloud_area_fraction_high"`
				WindFromDirection        float64  `json:"wind_from_direction"`
				WindSpeed                float64  `json:"wind_speed"`
				WindSpeedOfGust          *float64 `json:"wind_speed_of_gust"`
				UltravioletIndexClearSky float64  `json:"ultraviolet_index_clear_sky"`
			} `json:"details"`
		} `json:"instant"`
		Next1Hours struct {
			Summary struct {
				SymbolCode string `json:"symbol_code"`
			} `json:"summary"`
			Details struct {
				ProbabilityOfPrecipitation *float64 `json:"probability_of_precipitation"`
				PrecipitationAmount        *float64 `json:"precipitation_amount"`
			} `json:"details"`
		} `json:"next_1_hours"`
	} `json:"data"`
}

func (u *upstream) fetchOceanData(pos Position) (*OceanForecastData, []byte, error) {
	apiURL := forecastURL(oceanForecastURL, pos)
	yrData, rawBody, err := fetchJSON[OceanYrResponse](u, apiURL)
	if err != nil {
		return nil, rawBody, err
	}
	if yrData != nil {
		// MET returns HTTP 200 with this message for inland points inside its model area.
		if message, ok := yrData.Properties.Meta.Error.(string); ok && message == oceanNoDataError && len(yrData.Properties.Timeseries) == 0 {
			return nil, nil, nil
		}
		return normalizeYrOceanData(yrData), nil, nil
	}

	fallbackData, fallbackBody, fallbackErr := u.fetchOpenMeteoMarineData(pos)
	if fallbackErr != nil {
		return nil, fallbackBody, fmt.Errorf("Yr ocean forecast outside coverage; Open-Meteo fallback failed: %w", fallbackErr)
	}
	return fallbackData, nil, nil
}

func normalizeYrOceanData(data *OceanYrResponse) *OceanForecastData {
	normalized := &OceanForecastData{APIError: data.Properties.Meta.Error}
	if len(data.Geometry.Coordinates) >= 2 {
		normalized.Position = &Coordinates{data.Geometry.Coordinates[1], data.Geometry.Coordinates[0]}
	}

	for _, entry := range data.Properties.Timeseries {
		parsedTime, err := time.Parse(time.RFC3339, entry.Time)
		if err != nil {
			log.Printf("Skipping ocean forecast due to invalid time format: %v", err)
			continue
		}
		details := entry.Data.Instant.Details
		normalized.Timeseries = append(normalized.Timeseries, OceanForecastEntry{
			Time:           parsedTime.Unix(),
			SeaTemperature: floatPtr(details.SeaWaterTemperature),
			WaveHeight:     floatPtr(details.SeaSurfaceWaveHeight),
			WaveDirection:  floatPtr(details.SeaSurfaceWaveFromDirection),
		})
	}
	return normalized
}

func (u *upstream) fetchWeatherData(pos Position) (*WeatherYrResponse, []byte, error) {
	apiURL := forecastURL(weatherForecastURL, pos)
	return fetchJSON[WeatherYrResponse](u, apiURL)
}

func (u *upstream) fetchNowcastData(pos Position) (*NowcastYrResponse, []byte, error) {
	apiURL := forecastURL(nowcastURL, pos)
	return fetchJSON[NowcastYrResponse](u, apiURL)
}

func forecastURL(endpoint string, pos Position) string {
	return fmt.Sprintf("%s?lat=%.4f&lon=%.4f", endpoint, pos.Lat, pos.Lon)
}

func fetchJSON[T any](u *upstream, apiURL string) (*T, []byte, error) {
	body, err := u.get(context.Background(), apiURL)
	if err != nil || body == nil {
		return nil, body, err
	}

	var payload T
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, body, fmt.Errorf("decode response: %w", err)
	}

	return &payload, nil, nil
}

type HTTPStatusError struct {
	StatusCode int
	Status     string
}

func (e *HTTPStatusError) Error() string {
	return fmt.Sprintf("unexpected HTTP status: %s", e.Status)
}
