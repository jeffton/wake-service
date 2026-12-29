package main

import "time"

type Position struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}

type Coordinates [2]float64

type Forecast struct {
	Time                     string      `json:"time"`
	TimeUnix                 int64       `json:"-"`
	SeaTemperature           *float64    `json:"seaTemperature,omitempty"`
	WaveHeight               *float64    `json:"waveHeight,omitempty"`
	WaveDirection            *float64    `json:"waveDirection,omitempty"`
	Temperature              *float64    `json:"temperature,omitempty"`
	WindSpeed                *float64    `json:"windSpeed,omitempty"`
	WindGust                 *float64    `json:"windGust,omitempty"`
	WindDirection            *float64    `json:"windDirection,omitempty"`
	CloudCover               *CloudCover `json:"cloudCover,omitempty"`
	Condition                *string     `json:"condition,omitempty"`
	HeavyRain                bool        `json:"-"`
	UvIndex                  *float64    `json:"uvIndex,omitempty"`
	Precipitation1Hour       *float64    `json:"precipitation1hour,omitempty"`
	PrecipitationAmount1Hour *float64    `json:"precipitationAmount1hour,omitempty"`
	Precipitation12Hours     *float64    `json:"precipitation12hours,omitempty"`
}

type CloudCover struct {
	Total  float64  `json:"total"`
	Low    *float64 `json:"low,omitempty"`
	Medium *float64 `json:"medium,omitempty"`
	High   *float64 `json:"high,omitempty"`
}

type Nowcast struct {
	Time                     int64    `json:"time"`
	PrecipitationRate        *float64 `json:"precipitationRate,omitempty"`
	PrecipitationAmount1Hour *float64 `json:"precipitationAmount1hour,omitempty"`
}

type ApiResponseJSON struct {
	Nowcast               *Nowcast      `json:"nowcast,omitempty"`
	Meta                  *ResponseMeta `json:"meta,omitempty"`
	RequestPosition       Coordinates   `json:"requestPosition"`
	ForecastPosition      *Coordinates  `json:"forecastPosition,omitempty"`
	OceanForecastPosition *Coordinates  `json:"oceanForecastPosition,omitempty"`
	RequestTime           int64         `json:"requestTime"`
	Forecast              []Forecast    `json:"forecast,omitempty"`
	Error                 interface{}   `json:"error,omitempty"`
}

type ResponseMeta struct {
	Units ForecastUnits `json:"units"`
}

type ForecastUnits struct {
	Time                     string `json:"time"`
	SeaTemperature           string `json:"seaTemperature"`
	WaveHeight               string `json:"waveHeight"`
	WaveDirection            string `json:"waveDirection"`
	Temperature              string `json:"temperature"`
	WindSpeed                string `json:"windSpeed"`
	WindGust                 string `json:"windGust"`
	WindDirection            string `json:"windDirection"`
	CloudCover               string `json:"cloudCover"`
	Condition                string `json:"condition"`
	UvIndex                  string `json:"uvIndex"`
	Precipitation1Hour       string `json:"precipitation1hour"`
	PrecipitationAmount1Hour string `json:"precipitationAmount1hour"`
	Precipitation12Hours     string `json:"precipitation12hours"`
}

type ApiResponseCompact struct {
	Nowcast               *Nowcast     `json:"nowcast,omitempty"`
	RequestPosition       Coordinates  `json:"requestPosition"`
	ForecastPosition      *Coordinates `json:"forecastPosition,omitempty"`
	OceanForecastPosition *Coordinates `json:"oceanForecastPosition,omitempty"`
	RequestTime           int64        `json:"requestTime"`
	Forecast              [][]any      `json:"forecast,omitempty"`
	Error                 interface{}  `json:"error,omitempty"`
}

type CacheEntry struct {
	Created time.Time
	Data    ApiResponseJSON
}
