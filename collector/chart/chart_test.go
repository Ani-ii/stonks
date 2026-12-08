package chart

import (
	"bytes"
	"image/png"
	"math"
	"os"
	"testing"
	"time"
)

func sample() Data {
	var d Data
	day := time.Date(2026, 11, 9, 0, 0, 0, 0, IST)
	v := 1400.0
	for i := 0; len(d.Daily) < 22; i++ {
		t := day.AddDate(0, 0, i)
		if t.Weekday() == time.Saturday || t.Weekday() == time.Sunday {
			continue
		}
		v *= 1 + 0.01*math.Sin(float64(i)/2.5)
		d.Daily = append(d.Daily, Point{T: t, Close: v})
	}
	d.PrevClose = v
	open := time.Date(2026, 12, 8, 9, 15, 0, 0, IST)
	for i := 0; i < 50; i++ {
		x := v * (1 + 0.004*math.Sin(float64(i)/6) - 0.0005*float64(i)*boolf(i > 22))
		d.Intraday = append(d.Intraday, Point{T: open.Add(time.Duration(i*5) * time.Minute), Close: x})
	}
	d.Filed = open.Add(115 * time.Minute)
	d.Title = "Axis Bank Limited · AXISBANK (NSE)"
	d.Subtitle = "Rs 1,427.00 · -1.9% today · prev close Rs 1,454.00"
	return d
}

func boolf(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

func TestRender(t *testing.T) {
	b, err := Render(sample())
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil || img.Bounds().Dx() != W {
		t.Fatalf("not a %dpx PNG: %v", W, err)
	}
	if p := os.Getenv("CHART_OUT"); p != "" {
		os.WriteFile(p, b, 0o644)
	}
	d := sample()
	d.Intraday = nil // weekend / after-hours: daily panel only
	if _, err := Render(d); err != nil {
		t.Fatal(err)
	}
	if _, err := Render(Data{}); err == nil {
		t.Error("no prices must be an error")
	}
}

func TestPrice(t *testing.T) {
	for v, want := range map[float64]string{12.5: "Rs 12.50", 1454: "Rs 1,454", 123456.7: "Rs 1,23,457", 999.99: "Rs 999.99"} {
		if got := price(v); got != want {
			t.Errorf("price(%v) = %q, want %q", v, got, want)
		}
	}
}
