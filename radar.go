package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"
)

type radarManifest struct {
	Times []int64 `json:"times"`
	Image string  `json:"image"`
}

type radarSheet struct {
	cell     [2]int
	created  time.Time
	manifest radarManifest
	png      []byte
}

type radarCache struct {
	thredds sync.Mutex
	mu      sync.Mutex
	sheets  map[string]*radarSheet
}

func (c *radarCache) lookup(cell [2]int) *radarSheet {
	c.mu.Lock()
	defer c.mu.Unlock()
	var hit *radarSheet
	for path, sheet := range c.sheets {
		age := time.Since(sheet.created)
		if age >= 2*radarMETStep {
			delete(c.sheets, path)
		} else if age < radarMETStep && sheet.cell == cell && sheet.manifest.Times[radarFrames-1] > time.Now().Unix() {
			hit = sheet
		}
	}
	return hit
}

func (c *radarCache) store(sheet *radarSheet) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sheets == nil {
		c.sheets = make(map[string]*radarSheet)
	}
	sheet.created = time.Now()
	c.sheets[sheet.manifest.Image] = sheet
}

func (s *Server) radarAt(ctx context.Context, pos Position) (radarManifest, error) {
	x, y := radarGrid(pos.Lat, pos.Lon)
	cell := [2]int{x, y}
	if cached := s.radar.lookup(cell); cached != nil {
		return cached.manifest, nil
	}
	// MET asks clients to use one OPeNDAP session at a time.
	s.radar.thredds.Lock()
	defer s.radar.thredds.Unlock()
	if cached := s.radar.lookup(cell); cached != nil {
		return cached.manifest, nil
	}

	data, err := fetchRadar(ctx, s.httpClient, s.options.UserAgent, pos.Lat, pos.Lon)
	if err != nil {
		return radarManifest{}, err
	}
	if data == nil {
		return radarManifest{Times: []int64{}}, nil
	}
	image, err := renderRadar(data, x, y)
	if err != nil {
		return radarManifest{}, err
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return radarManifest{}, err
	}
	manifest := radarManifest{Image: fmt.Sprintf("/radar/%x.png", id)}
	for _, t := range data.Times {
		manifest.Times = append(manifest.Times, t.Unix())
	}
	s.radar.store(&radarSheet{cell: cell, manifest: manifest, png: image})
	return manifest, nil
}

func (s *Server) handleRadar(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	key, ok := authenticate(s.options, r)
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	pos, err := s.weatherPosition(r, key)
	if err != nil {
		writeJSONError(w, statusForPositionError(err), err.Error())
		return
	}
	manifest, err := s.radarAt(r.Context(), pos)
	if err != nil {
		log.Printf("Radar unavailable: %v", err)
		writeJSONError(w, http.StatusBadGateway, "radar unavailable")
		return
	}
	writeJSON(w, http.StatusOK, manifest)
}

func (s *Server) handleRadarImage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s.radar.mu.Lock()
	sheet := s.radar.sheets[r.URL.Path]
	s.radar.mu.Unlock()
	if sheet == nil || time.Since(sheet.created) >= 2*radarMETStep {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Write(sheet.png)
}
