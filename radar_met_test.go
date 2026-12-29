package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestRadarMETGrid(t *testing.T) {
	// Cell centres checked against both datasets' native coordinates.
	for _, p := range []struct {
		name     string
		lat, lon float64
		x, y     int
	}{
		{"Malmö", 55.604, 13.0038, 670, 1948},
		{"Copenhagen", 55.6761, 12.5683, 642, 1939},
		{"Holmsjö", 56.425, 15.542, 830, 1857},
		{"Tromsø", 69.6492, 18.9553, 950, 379},
	} {
		if x, y := radarGrid(p.lat, p.lon); x != p.x || y != p.y {
			t.Errorf("%s grid: got (%d,%d), want (%d,%d)", p.name, x, y, p.x, p.y)
		}
	}
}

func TestRadarMETSplicesObservationsAtMidnight(t *testing.T) {
	anchor := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	today := "remotesensing/reflectivity-nordic/2026/01/" + radarMETObs + "20260101.nc"
	yesterday := "remotesensing/reflectivity-nordic/2025/12/" + radarMETObs + "20251231.nc"
	best := radarMETRun + "20251231T235500Z.nc"
	crop := "[1884:2011][606:733]"
	catalog := fmt.Sprintf(`<catalog xmlns="http://www.unidata.ucar.edu/namespaces/thredds/InvCatalog/v1.0">
		<dataset name="MET Radar Nowcasting">
			<dataset urlPath="%s"/>
			<dataset urlPath="%s"/>
			<dataset urlPath="%s"/>
		</dataset>
	</catalog>`, radarMETRun+"20260101T000500Z.nc", best, radarMETRun+"20251231T235000Z.nc")

	for _, tc := range []struct {
		name    string
		hasData bool
	}{
		{"mixed rainfall", true},
		{"outside coverage", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := map[string][]byte{
				"catalog/radarnowcasting/catalog.xml":                             []byte(catalog),
				"dodsC/" + today + ".dods?time":                                   radarMETFixtureTimes(anchor, 1),
				"dodsC/" + yesterday + ".dods?time":                               radarMETFixtureTimes(anchor.Add(-20*time.Minute), 4),
				"dodsC/" + yesterday + ".dods?lwe_precipitation_rate[2:3]" + crop: radarMETFixtureFrames(anchor.Add(-10*time.Minute), 2, tc.hasData),
				"dodsC/" + today + ".dods?lwe_precipitation_rate[0:0]" + crop:     radarMETFixtureFrames(anchor, 1, tc.hasData),
				"dodsC/" + best + ".dods?lwe_precipitation_rate[2:7]" + crop:      radarMETFixtureFrames(anchor.Add(5*time.Minute), 6, tc.hasData),
			}
			client := &http.Client{Transport: radarMETFixtureTransport(t, body)}
			got, err := newUpstream(client, "Wake radar test").fetchRadar(context.Background(), anchor.Add(7*time.Minute), 55.604, 13.0038)
			if err != nil {
				t.Fatal(err)
			}
			if !tc.hasData {
				if got != nil {
					t.Fatal("all missing pixels should report no coverage")
				}
				return
			}
			if got == nil {
				t.Fatal("wanted radar data")
			}
			for i, frame := range got.Rain {
				want := anchor.Add(time.Duration(i-2) * radarMETStep)
				if !got.Times[i].Equal(want) || len(frame) != radarSize*radarSize {
					t.Fatalf("frame %d: timestamp %s, expected %s; %d cells", i, got.Times[i], want, len(frame))
				}
				if frame[0] != 3 || frame[radarSize-1] != 0 || frame[radarSize*2] != -1 || frame[radarSize/2*radarSize+radarSize/2] != 4 {
					t.Fatalf("frame %d: unexpected rain, dry or missing cells", i)
				}
			}
		})
	}
}

func TestRadarMETCropPadsOutsideGrid(t *testing.T) {
	crop := radarMETCropAt(0, 0)
	dimension := radarSize / 2
	frame := crop.frame(make([]byte, dimension*dimension*4))
	center := dimension*radarSize + dimension
	if frame[0] != -1 || frame[center-1] != -1 || frame[center-radarSize] != -1 || frame[center] != 0 || frame[len(frame)-1] != 0 {
		t.Fatal("clipped grid must place the first native cell at the centre, with no-coverage padding above and left")
	}
}

func TestRadarMETReportsUpstreamFailure(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 503, Status: "503 Service Unavailable", Body: http.NoBody}, nil
	})}
	got, err := newUpstream(client, "Wake radar test").fetchRadar(context.Background(), time.Now().UTC(), 55.604, 13.0038)
	var status *HTTPStatusError
	if got != nil || !errors.As(err, &status) || status.StatusCode != 503 {
		t.Fatalf("upstream failure must not look like missing coverage: got radar=%t err=%v", got != nil, err)
	}
}

func radarMETFixtureTransport(t *testing.T, body map[string][]byte) roundTripFunc {
	t.Helper()
	return func(r *http.Request) (*http.Response, error) {
		if r.UserAgent() != "Wake radar test" {
			t.Error("MET request missing configured User-Agent")
		}
		path := strings.TrimPrefix(r.URL.Path, "/thredds/")
		if r.URL.RawQuery != "" {
			query, err := url.QueryUnescape(r.URL.RawQuery)
			if err != nil {
				return nil, err
			}
			path += "?" + query
		}
		data, ok := body[path]
		if !ok {
			return nil, fmt.Errorf("unexpected MET request: %s", path)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(data))}, nil
	}
}

func radarMETFixtureTimes(first time.Time, count int) []byte {
	return radarMETFixtureTimeArray([]byte("Dataset {} test;\n\nData:\n"), first, count)
}

func radarMETFixtureTimeArray(data []byte, first time.Time, count int) []byte {
	data = binary.BigEndian.AppendUint32(data, uint32(count))
	data = binary.BigEndian.AppendUint32(data, uint32(count))
	for i := range count {
		data = binary.BigEndian.AppendUint32(data, uint32(first.Add(time.Duration(i)*radarMETStep).Unix()))
	}
	return data
}

func radarMETFixtureFrames(first time.Time, count int, hasData bool) []byte {
	const cells = radarSize * radarSize
	n := uint32(cells * count)
	data := []byte("Dataset {} test;\n\nData:\n")
	data = binary.BigEndian.AppendUint32(data, n)
	data = binary.BigEndian.AppendUint32(data, n)
	for range count {
		pixels := make([]byte, 4*cells)
		if hasData {
			binary.BigEndian.PutUint32(pixels, math.Float32bits(3))
			binary.BigEndian.PutUint32(pixels[4*radarSize*2:], math.Float32bits(radarMETFill))
			binary.BigEndian.PutUint32(pixels[4*(radarSize/2*radarSize+radarSize/2):], math.Float32bits(4))
		} else {
			for i := range cells {
				binary.BigEndian.PutUint32(pixels[4*i:], math.Float32bits(radarMETFill))
			}
		}
		data = append(data, pixels...)
	}
	return radarMETFixtureTimeArray(data, first, count)
}
