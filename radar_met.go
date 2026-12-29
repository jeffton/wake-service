package main

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"
)

const (
	radarMETBaseURL   = "https://thredds.met.no/thredds/"
	radarMETCommon    = ".noclass-clfilter-novpr-clcorr-block.nordiclcc-1000."
	radarMETObs       = "yrwms-nordic.mos.pcappi-0-dbz" + radarMETCommon
	radarMETRun       = "radarnowcasting/yrwms-nordic.mos.pcappi-0-rr" + radarMETCommon
	radarMETWidth     = 1694
	radarMETHeight    = 2134
	radarMETObsN      = 3
	radarMETForecastN = 6
	radarFrames       = radarMETObsN + radarMETForecastN
	radarMETRunN      = 24
	radarMETStep      = 5 * time.Minute
)

type radarData struct {
	Times [radarFrames]time.Time
	Rain  [radarFrames][]float32
}

// radarGrid returns MET Nordic Lambert cell indices, measured east and south
// from the centre of the northwestern cell (-796000 m, 1125000 m).
func radarGrid(lat, lon float64) (x, y int) {
	const radius = 6371000.0
	const origin = 63 * math.Pi / 180
	const radians = math.Pi / 180

	n := math.Sin(origin)
	rho0 := radius * math.Cos(origin) / n
	rho := rho0 * math.Pow(math.Tan(math.Pi/4+origin/2)/math.Tan(math.Pi/4+lat*radians/2), n)
	angle := n * (lon - 15) * radians
	east := rho * math.Sin(angle)
	north := rho0 - rho*math.Cos(angle)

	return int(math.Round(796 + east/1000)), int(math.Round(1125 - north/1000))
}

func fetchRadar(ctx context.Context, client *http.Client, userAgent string, lat, lon float64) (*radarData, error) {
	return metRadar{client, userAgent}.fetch(ctx, time.Now().UTC(), lat, lon)
}

type metRadar struct {
	client    *http.Client
	userAgent string
}

type radarMETWindow struct {
	path  string
	first int
	times []time.Time
}

func (met metRadar) fetch(ctx context.Context, now time.Time, lat, lon float64) (*radarData, error) {
	x, y := radarGrid(lat, lon)
	if x < 0 || x >= radarMETWidth || y < 0 || y >= radarMETHeight {
		return nil, nil
	}

	observations, err := met.observations(ctx, now)
	if err != nil {
		return nil, err
	}

	tail := observations[len(observations)-1].times
	newest := tail[len(tail)-1]
	if !newest.Add(radarMETForecastN * radarMETStep).After(now) {
		return nil, fmt.Errorf("MET radar observations end at %s; animation would end in the past", newest)
	}
	runs, err := met.catalog(ctx)
	if err != nil {
		return nil, err
	}
	forecast, err := radarMETForecast(runs, newest)
	if err != nil {
		return nil, err
	}

	result := &radarData{}
	crop := radarMETCropAt(x, y)
	i := 0
	for _, window := range append(observations, forecast) {
		frames := result.Rain[i : i+len(window.times)]
		if err := met.load(ctx, window, crop, frames); err != nil {
			return nil, err
		}
		i += copy(result.Times[i:], window.times)
	}
	const center = radarSize/2*radarSize + radarSize/2
	for _, frame := range result.Rain {
		if frame[center] >= 0 {
			return result, nil
		}
	}
	return nil, nil
}

func (met metRadar) observations(ctx context.Context, now time.Time) ([]radarMETWindow, error) {
	today, err := met.observationDay(ctx, now)
	if err != nil {
		var status *HTTPStatusError
		if !errors.As(err, &status) || status.StatusCode != http.StatusNotFound {
			return nil, err
		}
	}
	if len(today.times) >= radarMETObsN {
		today.first = len(today.times) - radarMETObsN
		today.times = today.times[today.first:]
		return []radarMETWindow{today}, radarMETCheckCadence(today.times)
	}

	previous, err := met.observationDay(ctx, now.AddDate(0, 0, -1))
	if err != nil {
		return nil, err
	}
	needed := radarMETObsN - len(today.times)
	if len(previous.times) < needed {
		return nil, errors.New("MET radar has fewer than three observations")
	}
	previous.first = len(previous.times) - needed
	previous.times = previous.times[previous.first:]
	if len(today.times) == 0 {
		return []radarMETWindow{previous}, radarMETCheckCadence(previous.times)
	}
	times := append(append([]time.Time(nil), previous.times...), today.times...)
	return []radarMETWindow{previous, today}, radarMETCheckCadence(times)
}

func radarMETCheckCadence(times []time.Time) error {
	for i := 1; i < len(times); i++ {
		if times[i].Sub(times[i-1]) != radarMETStep {
			return fmt.Errorf("MET radar observation gap: %s to %s", times[i-1], times[i])
		}
	}
	return nil
}

func (met metRadar) observationDay(ctx context.Context, day time.Time) (radarMETWindow, error) {
	path := "remotesensing/reflectivity-nordic/" + day.Format("2006/01") + "/" + radarMETObs + day.Format("20060102") + ".nc"
	payload, err := met.dap(ctx, path, "time")
	if err != nil {
		return radarMETWindow{}, err
	}
	values, _, err := radarMETArray(payload)
	if err != nil {
		return radarMETWindow{}, fmt.Errorf("decode MET radar time axis: %w", err)
	}
	return radarMETWindow{path: path, times: radarMETTimes(values)}, nil
}

func (met metRadar) catalog(ctx context.Context) ([]string, error) {
	resp, err := met.get(ctx, "catalog/radarnowcasting/catalog.xml")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var catalog struct {
		Runs []struct {
			Path string `xml:"urlPath,attr"`
		} `xml:"dataset>dataset"`
	}
	if err := xml.NewDecoder(resp.Body).Decode(&catalog); err != nil {
		return nil, fmt.Errorf("decode MET radar forecast catalog: %w", err)
	}
	paths := make([]string, 0, len(catalog.Runs))
	for _, run := range catalog.Runs {
		paths = append(paths, run.Path)
	}
	return paths, nil
}

func radarMETForecast(runs []string, newest time.Time) (radarMETWindow, error) {
	first := newest.Add(radarMETStep)
	var chosen radarMETWindow
	var latest time.Time
	for _, path := range runs {
		date, ok := strings.CutPrefix(path, radarMETRun)
		if !ok {
			continue
		}
		run, err := time.Parse("20060102T150405Z.nc", date)
		if err != nil {
			continue
		}
		lead := first.Sub(run)
		index := int(lead / radarMETStep)
		if lead%radarMETStep != 0 || index < 1 || index+radarMETForecastN > radarMETRunN || !run.After(latest) {
			continue
		}
		latest = run
		chosen = radarMETWindow{path: path, first: index}
	}
	if chosen.path == "" {
		return radarMETWindow{}, fmt.Errorf("no MET radar forecast run covering six steps after %s", newest)
	}
	for i := range radarMETForecastN {
		chosen.times = append(chosen.times, first.Add(time.Duration(i)*radarMETStep))
	}
	return chosen, nil
}
