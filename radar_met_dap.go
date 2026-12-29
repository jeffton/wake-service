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
	"time"
)

const radarMETFill = float32(9.96921e36)

type radarMETCrop struct {
	x0, y0     int
	x1, y1     int
	outX, outY int
}

func radarMETCropAt(x, y int) radarMETCrop {
	x0, y0 := x-radarSize/2, y-radarSize/2
	return radarMETCrop{
		x0:   max(0, x0),
		y0:   max(0, y0),
		x1:   min(radarMETWidth, x0+radarSize),
		y1:   min(radarMETHeight, y0+radarSize),
		outX: max(0, -x0),
		outY: max(0, -y0),
	}
}

func (met metRadar) load(ctx context.Context, w radarMETWindow, crop radarMETCrop, out [][]float32) error {
	query := fmt.Sprintf("lwe_precipitation_rate[%d:%d][%d:%d][%d:%d]",
		w.first, w.first+len(w.times)-1, crop.y0, crop.y1-1, crop.x0, crop.x1-1)
	payload, err := met.dap(ctx, w.path, query)
	if err != nil {
		return err
	}
	if err := radarMETLoadFrames(payload, crop, w.times, out); err != nil {
		return fmt.Errorf("decode MET radar grid %s: %w", w.path, err)
	}
	return nil
}

func radarMETLoadFrames(payload []byte, crop radarMETCrop, times []time.Time, out [][]float32) error {
	values, maps, err := radarMETArray(payload)
	if err != nil {
		return err
	}
	width, height := crop.x1-crop.x0, crop.y1-crop.y0
	frameBytes := 4 * width * height
	if len(values) != frameBytes*len(times) {
		return fmt.Errorf("unexpected precipitation array size: %d bytes", len(values))
	}

	stamps, _, err := radarMETArray(maps)
	if err != nil {
		return err
	}
	actual := radarMETTimes(stamps)
	if len(actual) != len(times) {
		return fmt.Errorf("unexpected time axis length: %d", len(actual))
	}
	for i, t := range actual {
		if !t.Equal(times[i]) {
			return fmt.Errorf("slice timestamp %s, expected %s", t, times[i])
		}
		out[i] = crop.frame(values[i*frameBytes : (i+1)*frameBytes])
	}
	return nil
}

func (c radarMETCrop) frame(src []byte) []float32 {
	width, height := c.x1-c.x0, c.y1-c.y0
	out := make([]float32, radarSize*radarSize)
	if width != radarSize || height != radarSize {
		for i := range out {
			out[i] = -1
		}
	}
	for row := range height {
		dest := (row+c.outY)*radarSize + c.outX
		for col := range width {
			i := 4 * (row*width + col)
			rate := math.Float32frombits(binary.BigEndian.Uint32(src[i:]))
			if rate == radarMETFill || math.IsNaN(float64(rate)) {
				rate = -1
			}
			out[dest+col] = rate
		}
	}
	return out
}

func (met metRadar) get(ctx context.Context, path string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, radarMETBaseURL+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", met.userAgent)

	resp, err := met.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("MET radar %s: %w", path, err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("MET radar %s: %w", path, &HTTPStatusError{
			StatusCode: resp.StatusCode,
			Status:     resp.Status,
		})
	}
	return resp, nil
}

func (met metRadar) dap(ctx context.Context, path, constraint string) ([]byte, error) {
	resp, err := met.get(ctx, "dodsC/"+path+".dods?"+url.QueryEscape(constraint))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read MET radar %s: %w", path, err)
	}
	_, data, ok := bytes.Cut(body, []byte("\nData:\n"))
	if !ok {
		return nil, fmt.Errorf("MET radar %s lacks a DAP2 data section", path)
	}
	return data, nil
}

func radarMETArray(data []byte) (values, rest []byte, err error) {
	// DAP2 numeric arrays use duplicated 32-bit element counts followed by XDR values.
	if len(data) < 8 {
		return nil, nil, io.ErrUnexpectedEOF
	}
	count := binary.BigEndian.Uint32(data)
	if count != binary.BigEndian.Uint32(data[4:]) {
		return nil, nil, errors.New("inconsistent DAP2 array lengths")
	}
	if count > uint32((len(data)-8)/4) {
		return nil, nil, io.ErrUnexpectedEOF
	}
	end := 8 + int(count)*4
	return data[8:end], data[end:], nil
}

func radarMETTimes(values []byte) []time.Time {
	times := make([]time.Time, len(values)/4)
	for i := range times {
		seconds := int32(binary.BigEndian.Uint32(values[4*i:]))
		times[i] = time.Unix(int64(seconds), 0).UTC()
	}
	return times
}
