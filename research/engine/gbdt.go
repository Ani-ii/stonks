package main

// A small gradient-boosted tree trainer for squared error: histogram based, leaf-wise growth, shrinkage,
// feature and row sampling, L2. This is LightGBM's core method; LightGBM itself was not available here.

import (
	"math/rand"
	"runtime"
	"sync"
)

type Params struct {
	Trees, Leaves, MinLeaf int
	LR, FeatFrac, RowFrac  float64
	L2                     float64
	Seed                   int64
}

type node struct {
	feat        int32 // -1 = leaf
	bin         uint8 // go left when x <= bin
	left, right int32
	val         float32
}

type Model struct {
	base  float32
	trees [][]node
	Gain  []float64
}

type hist struct {
	g []float64
	n []int32
}

const nb = 64

// Train fits y on columns X[f][row] (bins 0..63) using only the given rows.
func Train(X [][]uint8, y []float32, rows []int32, p Params) *Model {
	rng := rand.New(rand.NewSource(p.Seed))
	F := len(X)
	m := &Model{Gain: make([]float64, F)}
	s := 0.0
	for _, r := range rows {
		s += float64(y[r])
	}
	m.base = float32(s / float64(len(rows)))
	res := make([]float32, len(y))
	for _, r := range rows {
		res[r] = y[r] - m.base
	}
	buf := make([]int32, 0, len(rows))
	for t := 0; t < p.Trees; t++ {
		buf = buf[:0]
		for _, r := range rows {
			if rng.Float64() < p.RowFrac {
				buf = append(buf, r)
			}
		}
		perm := rng.Perm(F)
		feats := perm[:max(1, int(p.FeatFrac*float64(F)+0.5))]
		tree := grow(X, res, buf, feats, p, m.Gain)
		m.trees = append(m.trees, tree)
		parallel(len(rows), func(a, b int) {
			for _, r := range rows[a:b] {
				res[r] -= leafVal(tree, X, r)
			}
		})
	}
	return m
}

type leaf struct {
	id   int32
	rows []int32
	h    []hist
	sum  float64
	gain float64
	feat int
	bin  uint8
}

func grow(X [][]uint8, res []float32, rows []int32, feats []int, p Params, gains []float64) []node {
	tree := []node{{feat: -1}}
	root := &leaf{id: 0, rows: rows}
	for _, r := range rows {
		root.sum += float64(res[r])
	}
	root.h = build(X, res, rows, feats)
	best(root, feats, p)
	leaves := []*leaf{root}
	for len(leaves) < p.Leaves {
		bi := -1
		for i, l := range leaves {
			if l.gain > 0 && (bi < 0 || l.gain > leaves[bi].gain) {
				bi = i
			}
		}
		if bi < 0 {
			break
		}
		l := leaves[bi]
		gains[l.feat] += l.gain
		col := X[l.feat]
		// partition in place
		i, j := 0, len(l.rows)-1
		for i <= j {
			if col[l.rows[i]] <= l.bin {
				i++
			} else {
				l.rows[i], l.rows[j] = l.rows[j], l.rows[i]
				j--
			}
		}
		a := &leaf{id: int32(len(tree)), rows: l.rows[:i]}
		b := &leaf{id: int32(len(tree) + 1), rows: l.rows[i:]}
		tree[l.id].feat, tree[l.id].bin, tree[l.id].left, tree[l.id].right = int32(l.feat), l.bin, a.id, b.id
		tree = append(tree, node{feat: -1}, node{feat: -1})
		small, big := a, b
		if len(a.rows) > len(b.rows) {
			small, big = b, a
		}
		small.h = build(X, res, small.rows, feats)
		big.h = l.h // subtract in place
		for k := range big.h {
			for q := 0; q < nb; q++ {
				big.h[k].g[q] -= small.h[k].g[q]
				big.h[k].n[q] -= small.h[k].n[q]
			}
		}
		for _, r := range small.rows {
			small.sum += float64(res[r])
		}
		big.sum = l.sum - small.sum
		best(a, feats, p)
		best(b, feats, p)
		leaves[bi] = a
		leaves = append(leaves, b)
	}
	for _, l := range leaves {
		tree[l.id].val = float32(p.LR * l.sum / (float64(len(l.rows)) + p.L2))
	}
	return tree
}

func build(X [][]uint8, res []float32, rows []int32, feats []int) []hist {
	h := make([]hist, len(feats))
	var wg sync.WaitGroup
	ch := make(chan int, len(feats))
	for k := range feats {
		ch <- k
	}
	close(ch)
	for w := 0; w < min(runtime.NumCPU(), len(feats)); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for k := range ch {
				g, n, col := make([]float64, nb), make([]int32, nb), X[feats[k]]
				for _, r := range rows {
					b := col[r] & (nb - 1)
					g[b] += float64(res[r])
					n[b]++
				}
				h[k] = hist{g, n}
			}
		}()
	}
	wg.Wait()
	return h
}

func best(l *leaf, feats []int, p Params) {
	l.gain = 0
	N := len(l.rows)
	if N < 2*p.MinLeaf {
		return
	}
	base := l.sum * l.sum / (float64(N) + p.L2)
	for k, f := range feats {
		gl, nl := 0.0, 0
		for b := 0; b < nb-1; b++ {
			gl += l.h[k].g[b]
			nl += int(l.h[k].n[b])
			if nl < p.MinLeaf {
				continue
			}
			if N-nl < p.MinLeaf {
				break
			}
			gr := l.sum - gl
			g := gl*gl/(float64(nl)+p.L2) + gr*gr/(float64(N-nl)+p.L2) - base
			if g > l.gain {
				l.gain, l.feat, l.bin = g, f, uint8(b)
			}
		}
	}
}

func leafVal(t []node, X [][]uint8, r int32) float32 {
	i := int32(0)
	for t[i].feat >= 0 {
		if X[t[i].feat][r] <= t[i].bin {
			i = t[i].left
		} else {
			i = t[i].right
		}
	}
	return t[i].val
}

func (m *Model) Predict(X [][]uint8, r int32) float32 {
	v := m.base
	for _, t := range m.trees {
		v += leafVal(t, X, r)
	}
	return v
}

func parallel(n int, f func(a, b int)) {
	w := runtime.NumCPU()
	var wg sync.WaitGroup
	for i := 0; i < w; i++ {
		a, b := i*n/w, (i+1)*n/w
		if a == b {
			continue
		}
		wg.Add(1)
		go func() { defer wg.Done(); f(a, b) }()
	}
	wg.Wait()
}
