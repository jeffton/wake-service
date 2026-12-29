package main

import (
	"encoding/json"
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRadarSmoothing(t *testing.T) {
	rain := make([]float32, radarSize*radarSize)
	const center = radarSize*64 + 64
	rain[center] = 8
	rain[center-1] = -1
	rain[center+20] = 0.1
	bands := radarBands(rain)
	const peak = frameSize*128 + 128
	if bands[peak] != rainCoral || bands[peak-2] != missing || bands[peak+40] != 0 {
		t.Fatalf("expected a retained storm core, a coverage gap and no isolated speck; got %d, %d, %d", bands[peak], bands[peak-2], bands[peak+40])
	}
	if radarColor(shoreline, bands, 128, 128) != stormShore {
		t.Fatal("storm hid the coastline")
	}
}

func TestRadarImageTicket(t *testing.T) {
	s := NewServer(Options{
		UserAgent: "Wake radar test",
		DataDir:   t.TempDir(),
		ApiKeys:   []ApiKey{{Key: "watch", Type: apiKeyTypeFull}, {Key: "forecast", Type: apiKeyTypeWeather}},
	})
	if _, err := writeLocation(s.options.LocationPath(), Position{Lat: 55.604, Lon: 13.0038}, ""); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(radarMETStep)
	first := now.Add(-2 * radarMETStep)
	obs := "remotesensing/reflectivity-nordic/" + now.Format("2006/01") + "/" + radarMETObs + now.Format("20060102") + ".nc"
	run := radarMETRun + now.Format("20060102T150405Z.nc")
	crop := "[1884:2011][606:733]"
	s.upstream.client = &http.Client{Transport: radarMETFixtureTransport(t, map[string][]byte{
		"catalog/radarnowcasting/catalog.xml":                       []byte(fmt.Sprintf(`<catalog><dataset><dataset urlPath="%s"/></dataset></catalog>`, run)),
		"dodsC/" + obs + ".dods?time":                               radarMETFixtureTimes(first, 3),
		"dodsC/" + obs + ".dods?lwe_precipitation_rate[0:2]" + crop: radarMETFixtureFrames(first, 3, true),
		"dodsC/" + run + ".dods?lwe_precipitation_rate[1:6]" + crop: radarMETFixtureFrames(now.Add(radarMETStep), 6, true),
	})}

	get := func(path, key string, want int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("X-Api-Key", key)
		if strings.HasPrefix(path, "/radar/") {
			s.handleRadarImage(w, req)
		} else {
			s.handleRadar(w, req)
		}
		if w.Code != want {
			t.Fatalf("%s: got %d, want %d", path, w.Code, want)
		}
		return w
	}
	get("/radar", "", 401)
	get("/radar", "forecast", 403)
	get("/radar/unknown.png", "", 404)
	empty := get("/radar?lat=51.5&lon=-0.13", "forecast", 200)
	if strings.TrimSpace(empty.Body.String()) != `{"times":[],"image":""}` {
		t.Fatal("outside radar coverage should have neither times nor a ticket")
	}

	w := get("/radar", "watch", 200)
	var manifest radarManifest
	if err := json.Unmarshal(w.Body.Bytes(), &manifest); err != nil {
		t.Fatal(err)
	}
	if len(manifest.Times) != 9 || manifest.Times[2] != now.Unix() || manifest.Times[8] != now.Add(30*time.Minute).Unix() {
		t.Fatalf("unexpected frame times: %v", manifest.Times)
	}
	cached := get("/radar?lat=55.604&lon=13.0038", "forecast", 200)
	if cached.Body.String() != w.Body.String() {
		t.Fatal("same grid cell did not reuse the image ticket")
	}
	image := get(manifest.Image, "", 200)
	sheet, err := png.Decode(image.Body)
	if err != nil {
		t.Fatal(err)
	}
	if sheet.Bounds().Dx() != 768 || sheet.Bounds().Dy() != 768 || image.Header().Get("Content-Type") != "image/png" {
		t.Fatal("expected a 3×3 PNG frame sheet")
	}
	for i := range 9 {
		x, y := 256*(i%3)+128, 256*(i/3)+128
		if sheet.At(x, y) != radarPalette[rainGold] {
			t.Fatalf("frame %d rain is not centred on the requested position", i)
		}
	}

	entry := s.radar.sheets[manifest.Image]
	entry.created = time.Now().Add(-radarMETStep)
	if s.radar.lookup(entry.cell) != nil {
		t.Fatal("a new MET interval should refresh the manifest")
	}
	get(manifest.Image, "", 200)
	entry.created = time.Now().Add(-2 * radarMETStep)
	get(manifest.Image, "", 404)
}
