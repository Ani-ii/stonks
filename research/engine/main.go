package main

import (
	"fmt"
	"os"
	"time"
)

var grid = []Params{
	{Trees: 150, Leaves: 15, MinLeaf: 2000, LR: 0.05, FeatFrac: 0.5, RowFrac: 0.5, L2: 50, Seed: 1},
	{Trees: 300, Leaves: 31, MinLeaf: 1000, LR: 0.05, FeatFrac: 0.5, RowFrac: 0.5, L2: 50, Seed: 1},
}

func main() {
	t0 := time.Now()
	mode := os.Args[2]
	if mode == "valid" {
		LastDay = "2024-12-31"
	}
	p := Load(os.Args[1])
	for _, l := range p.Log {
		if len(l) < 60 || l[8] != ':' {
			fmt.Println(l)
		}
	}
	s := p.Build(200)
	fmt.Printf("%d rows, %d features, %s\n", len(s.Sym), len(s.Names), time.Since(t0).Round(time.Second))
	switch mode {
	case "placebo":
		s.scramble(p)
		a, b := len(p.Days)*2/3, len(p.Days)
		for _, tg := range []string{"T1", "T5"} {
			sc, _ := s.walk(p, tg, "all", a, b, grid[0])
			fmt.Println(s.port(p, "PLACEBO "+tg, tg, sc, 20, 200, 1, a, b))
		}
	case "valid":
		valid(p, s)
	case "test":
		test(p, s)
	case "robust":
		robust(p, s)
	}
	fmt.Println("time", time.Since(t0).Round(time.Second))
}
