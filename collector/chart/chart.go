// Package chart draws the small price picture sent under an alert (D-101): one month of daily closes and,
// when the market traded today, today's 5-minute line, on one shared price scale so today's level reads
// against the month. A dashed line marks the previous close and a labelled vertical line the filing time.
// Pure Go (image/png + the Go fonts); no external program.
package chart

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"time"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

var IST = time.FixedZone("IST", 5*3600+1800)

// Colours: the dataviz reference palette (light surface, series slot 1 blue, text inks, recessive grid).
var (
	surface   = color.RGBA{0xff, 0xff, 0xff, 0xff}
	textMain  = color.RGBA{0x19, 0x19, 0x19, 0xff}
	textMuted = color.RGBA{0x66, 0x66, 0x66, 0xff}
	gridInk   = color.RGBA{0xe6, 0xe6, 0xe6, 0xff}
	series    = color.RGBA{0x25, 0x7d, 0xe0, 0xff}
	marker    = color.RGBA{0x19, 0x19, 0x19, 0xff}
)

type Point struct {
	T     time.Time
	Close float64
}

type Data struct {
	Title     string    // "Axis Bank Ltd · AXISBANK (NSE)"
	Subtitle  string    // "₹1,427.00 · −1.9% today (prev close ₹1,454.00)"
	Daily     []Point   // oldest first, sessions before today
	Intraday  []Point   // today's 5-minute closes, oldest first; empty = market not open today
	PrevClose float64   // 0 = no reference line
	Filed     time.Time // zero = no marker
}

const (
	W, H               = 900, 420
	padL, padR         = 16, 96 // price labels on the right
	padTop, padBottom  = 74, 40
	gapBetweenPanels   = 24
	dailyShareWithIntr = 0.55
)

var regular, bold font.Face

func init() {
	mk := func(ttf []byte, size float64) font.Face {
		f, err := opentype.Parse(ttf)
		if err != nil {
			panic(err)
		}
		face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingFull})
		if err != nil {
			panic(err)
		}
		return face
	}
	regular, bold = mk(goregular.TTF, 15), mk(gobold.TTF, 20)
}

// Render returns the PNG. It needs at least two points in one of the series.
func Render(d Data) ([]byte, error) {
	if len(d.Daily) < 2 && len(d.Intraday) < 2 {
		return nil, fmt.Errorf("chart: not enough prices (daily %d, intraday %d)", len(d.Daily), len(d.Intraday))
	}
	img := image.NewRGBA(image.Rect(0, 0, W, H))
	draw.Draw(img, img.Bounds(), &image.Uniform{surface}, image.Point{}, draw.Src)

	text(img, bold, textMain, padL, 30, d.Title)
	text(img, regular, textMuted, padL, 54, d.Subtitle)

	// One price scale for both panels.
	lo, hi := math.Inf(1), math.Inf(-1)
	for _, s := range [][]Point{d.Daily, d.Intraday} {
		for _, p := range s {
			lo, hi = math.Min(lo, p.Close), math.Max(hi, p.Close)
		}
	}
	if d.PrevClose > 0 {
		lo, hi = math.Min(lo, d.PrevClose), math.Max(hi, d.PrevClose)
	}
	if hi-lo < hi*0.002 { // flat line: give it some room
		lo, hi = lo*0.995, hi*1.005
	}
	span := hi - lo
	lo, hi = lo-span*0.06, hi+span*0.06
	top, bottom := padTop, H-padBottom
	y := func(v float64) int { return bottom - int(math.Round((v-lo)/(hi-lo)*float64(bottom-top))) }

	// Grid and price labels (4 steps), right edge.
	right := W - padR
	tv, step := ticks(lo, hi, 4)
	for _, v := range tv {
		yy := y(v)
		hline(img, padL, right, yy, gridInk, false)
		dec := 0
		if step < 1 {
			dec = 2
		}
		text(img, regular, textMuted, right+8, yy+5, priceDec(v, dec))
	}

	left := padL
	dailyRight := right
	if len(d.Intraday) >= 2 && len(d.Daily) >= 2 {
		dailyRight = left + int(float64(right-left)*dailyShareWithIntr)
	}
	if len(d.Daily) >= 2 {
		x := func(i int) int { return left + i*(dailyRight-left)/(len(d.Daily)-1) }
		line(img, d.Daily, func(i int, _ Point) int { return x(i) }, y)
		text(img, regular, textMuted, left, H-14, d.Daily[0].T.In(IST).Format("02 Jan"))
		end := d.Daily[len(d.Daily)-1].T.In(IST).Format("02 Jan")
		text(img, regular, textMuted, dailyRight-width(regular, end), H-14, end)
		lbl := fmt.Sprintf("%d sessions · daily close", len(d.Daily))
		text(img, regular, textMuted, left+(dailyRight-left)/2-width(regular, lbl)/2, H-14, lbl)
	}
	if len(d.Intraday) >= 2 {
		il := left
		if len(d.Daily) >= 2 {
			il = dailyRight + gapBetweenPanels
			vline(img, dailyRight+gapBetweenPanels/2, top, bottom, gridInk, false)
		}
		day := d.Intraday[0].T.In(IST)
		open := time.Date(day.Year(), day.Month(), day.Day(), 9, 15, 0, 0, IST)
		closeT := time.Date(day.Year(), day.Month(), day.Day(), 15, 30, 0, 0, IST)
		xt := func(t time.Time) int {
			f := float64(t.Sub(open)) / float64(closeT.Sub(open))
			return il + int(math.Round(math.Max(0, math.Min(1, f))*float64(right-il)))
		}
		if d.PrevClose > 0 {
			hline(img, il, right, y(d.PrevClose), textMuted, true)
			label(img, textMuted, right-width(regular, "prev close")-4, y(d.PrevClose)-6, "prev close")
		}
		line(img, d.Intraday, func(_ int, p Point) int { return xt(p.T) }, y)
		text(img, regular, textMuted, il, H-14, "09:15")
		text(img, regular, textMuted, right-width(regular, "15:30"), H-14, "15:30")
		lbl := "Today · 5 min"
		text(img, regular, textMuted, il+(right-il)/2-width(regular, lbl)/2, H-14, lbl)
		if f := d.Filed.In(IST); !d.Filed.IsZero() && sameDay(f, day) && !f.Before(open) && f.Before(closeT) {
			xx := xt(f)
			vline(img, xx, top, bottom, marker, true)
			lbl := "filed " + f.Format("15:04")
			lx := xx + 5
			if lx+width(regular, lbl) > right {
				lx = xx - 5 - width(regular, lbl)
			}
			label(img, textMain, lx, top+14, lbl)
		}
	} else if d.PrevClose > 0 && len(d.Daily) >= 2 {
		hline(img, left, dailyRight, y(d.PrevClose), textMuted, true)
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func sameDay(a, b time.Time) bool {
	return a.Year() == b.Year() && a.YearDay() == b.YearDay()
}

// line draws a 2 px polyline.
func line(img *image.RGBA, pts []Point, x func(int, Point) int, y func(float64) int) {
	for i := 1; i < len(pts); i++ {
		x0, y0 := x(i-1, pts[i-1]), y(pts[i-1].Close)
		x1, y1 := x(i, pts[i]), y(pts[i].Close)
		seg(img, x0, y0, x1, y1, series)
	}
}

func seg(img *image.RGBA, x0, y0, x1, y1 int, c color.Color) {
	steps := int(math.Max(math.Abs(float64(x1-x0)), math.Abs(float64(y1-y0))))
	if steps == 0 {
		steps = 1
	}
	for s := 0; s <= steps; s++ {
		fx := float64(x0) + float64(x1-x0)*float64(s)/float64(steps)
		fy := float64(y0) + float64(y1-y0)*float64(s)/float64(steps)
		px, py := int(math.Round(fx)), int(math.Round(fy))
		for _, o := range [][2]int{{0, 0}, {1, 0}, {0, 1}, {1, 1}} {
			img.Set(px+o[0], py+o[1], c)
		}
	}
}

func hline(img *image.RGBA, x0, x1, y int, c color.Color, dashed bool) {
	for x := x0; x <= x1; x++ {
		if dashed && (x/6)%2 == 1 {
			continue
		}
		img.Set(x, y, c)
	}
}

func vline(img *image.RGBA, x, y0, y1 int, c color.Color, dashed bool) {
	for y := y0; y <= y1; y++ {
		if dashed && (y/5)%2 == 1 {
			continue
		}
		img.Set(x, y, c)
	}
}

func text(img *image.RGBA, face font.Face, c color.Color, x, y int, s string) {
	d := &font.Drawer{Dst: img, Src: &image.Uniform{c}, Face: face, Dot: fixed.P(x, y)}
	d.DrawString(s)
}

// label is text on a surface-coloured box, so a line passing under it does not cut through the letters.
func label(img *image.RGBA, c color.Color, x, y int, s string) {
	r := image.Rect(x-3, y-13, x+width(regular, s)+3, y+4)
	draw.Draw(img, r, &image.Uniform{surface}, image.Point{}, draw.Src)
	text(img, regular, c, x, y, s)
}

func width(face font.Face, s string) int { return font.MeasureString(face, s).Round() }

// ticks returns about n round values between lo and hi, and the step between them.
func ticks(lo, hi float64, n int) ([]float64, float64) {
	raw := (hi - lo) / float64(n)
	mag := math.Pow(10, math.Floor(math.Log10(raw)))
	step := mag
	for _, m := range []float64{1, 2, 2.5, 5, 10} {
		if m*mag >= raw {
			step = m * mag
			break
		}
	}
	var out []float64
	for v := math.Ceil(lo/step) * step; v <= hi; v += step {
		out = append(out, v)
	}
	return out, step
}

// price formats a rupee value with Indian digit grouping (1,23,456.50) and fewer decimals for big prices.
func price(v float64) string {
	dec := 2
	if v >= 1000 {
		dec = 0
	}
	return priceDec(v, dec)
}

func priceDec(v float64, dec int) string {
	s := fmt.Sprintf("%.*f", dec, v)
	intPart, frac := s, ""
	for i := range s {
		if s[i] == '.' {
			intPart, frac = s[:i], s[i:]
		}
	}
	if len(intPart) > 3 {
		head, tail := intPart[:len(intPart)-3], intPart[len(intPart)-3:]
		var groups []string
		for len(head) > 2 {
			groups = append([]string{head[len(head)-2:]}, groups...)
			head = head[:len(head)-2]
		}
		if head != "" {
			groups = append([]string{head}, groups...)
		}
		intPart = ""
		for _, g := range groups {
			intPart += g + ","
		}
		intPart += tail
	}
	return "Rs " + intPart + frac
}

// Price is the rupee format used in chart labels, exported for captions.
func Price(v float64) string { return price(v) }
