package domain

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"

	"zenvosoft.com/pharmaceutical-serialization-system/internal/platform/fault"
)

// Matrix is a Data Matrix symbol (ECC 200) without its quiet zone. True is a
// dark module.
type Matrix [][]bool

const (
	fnc1 = 232 // code word that starts a GS1 symbol and ends a field of open length
	gs   = '\x1d'
)

// symbol is a square symbol size. All sizes used here have one block of error
// correction.
type symbol struct{ size, regions, data, ecc int }

var symbols = []symbol{
	{10, 1, 3, 5}, {12, 1, 5, 7}, {14, 1, 8, 10}, {16, 1, 12, 12}, {18, 1, 18, 14}, {20, 1, 22, 18}, {22, 1, 30, 20}, {24, 1, 36, 24}, {26, 1, 44, 28},
	{32, 2, 62, 36}, {36, 2, 86, 42}, {40, 2, 114, 48}, {44, 2, 144, 56}, {48, 2, 174, 68},
}

// GS1Matrix encodes a GS1 element string in which the group separator ends the
// fields of open length.
func GS1Matrix(text string) (Matrix, error) { return encode(append([]byte{fnc1}, ascii(text)...)) }

// ascii turns text into code words: two digits share one word.
func ascii(text string) []byte {
	var out []byte
	digit := func(n int) bool { return n < len(text) && text[n] >= '0' && text[n] <= '9' }
	for n := 0; n < len(text); n++ {
		switch {
		case digit(n) && digit(n+1):
			out = append(out, 130+(text[n]-'0')*10+(text[n+1]-'0'))
			n++
		case text[n] == gs:
			out = append(out, fnc1)
		default:
			out = append(out, text[n]+1)
		}
	}
	return out
}

func encode(words []byte) (Matrix, error) {
	for _, s := range symbols {
		if len(words) > s.data {
			continue
		}
		for used, n := len(words), len(words); n < s.data; n++ { // fill up: 129, then 129 scrambled by position
			pad := 129
			if n > used {
				pad += 149*(n+1)%253 + 1
			}
			if pad > 254 {
				pad -= 254
			}
			words = append(words, byte(pad))
		}
		return place(append(words, correction(words, s.ecc)...), s), nil
	}
	return nil, fault.Invalid("", "The data is too long for the code.")
}

// exponents and logarithms in GF(256) with the polynomial 301.
var exponent, logarithm = func() (e [512]byte, l [256]int) {
	x := 1
	for n := 0; n < 255; n++ {
		e[n], e[n+255], l[x] = byte(x), byte(x), n
		if x <<= 1; x > 255 {
			x ^= 301
		}
	}
	return e, l
}()

func multiply(a, b byte) byte {
	if a == 0 || b == 0 {
		return 0
	}
	return exponent[logarithm[a]+logarithm[b]]
}

// correction returns the Reed-Solomon words for data.
func correction(data []byte, count int) []byte {
	generator := []byte{1}
	for n := 1; n <= count; n++ {
		next := make([]byte, len(generator)+1)
		for k, g := range generator {
			next[k] ^= g
			next[k+1] ^= multiply(g, exponent[n])
		}
		generator = next
	}
	rest := make([]byte, count)
	for _, d := range data {
		f := d ^ rest[0]
		copy(rest, rest[1:])
		rest[count-1] = 0
		for k := range rest {
			rest[k] ^= multiply(generator[k+1], f)
		}
	}
	return rest
}

// layout says for each module of the mapping matrix which bit it shows:
// word*10 + bit, both counted from 1. 1 is a fixed dark and 0 a fixed light
// module. It follows the placement algorithm of the standard.
func layout(size int) [][]int {
	m := make([][]int, size)
	for r := range m {
		m[r] = make([]int, size)
	}
	module := func(row, col, word, bit int) {
		if row < 0 {
			row += size
			col += 4 - (size+4)%8
		}
		if col < 0 {
			col += size
			row += 4 - (size+4)%8
		}
		m[row][col] = word*10 + bit
	}
	utah := func(row, col, word int) {
		for bit, d := range [8][2]int{{-2, -2}, {-2, -1}, {-1, -2}, {-1, -1}, {-1, 0}, {0, -2}, {0, -1}, {0, 0}} {
			module(row+d[0], col+d[1], word, bit+1)
		}
	}
	corner := func(word int, at [8][2]int) {
		for bit, d := range at {
			row, col := d[0], d[1]
			if row < 0 {
				row += size
			}
			if col < 0 {
				col += size
			}
			module(row, col, word, bit+1)
		}
	}
	word, row, col := 1, 4, 0
	for {
		if row == size && col == 0 {
			corner(word, [8][2]int{{-1, 0}, {-1, 1}, {-1, 2}, {0, -2}, {0, -1}, {1, -1}, {2, -1}, {3, -1}})
			word++
		}
		if row == size-2 && col == 0 && size%4 != 0 {
			corner(word, [8][2]int{{-3, 0}, {-2, 0}, {-1, 0}, {0, -4}, {0, -3}, {0, -2}, {0, -1}, {1, -1}})
			word++
		}
		if row == size-2 && col == 0 && size%8 == 4 {
			corner(word, [8][2]int{{-3, 0}, {-2, 0}, {-1, 0}, {0, -2}, {0, -1}, {1, -1}, {2, -1}, {3, -1}})
			word++
		}
		if row == size+4 && col == 2 && size%8 == 0 {
			corner(word, [8][2]int{{-1, 0}, {-1, -1}, {0, -3}, {0, -2}, {0, -1}, {1, -3}, {1, -2}, {1, -1}})
			word++
		}
		for { // up to the right
			if row < size && col >= 0 && m[row][col] == 0 {
				utah(row, col, word)
				word++
			}
			row -= 2
			col += 2
			if row < 0 || col >= size {
				break
			}
		}
		row++
		col += 3
		for { // down to the left
			if row >= 0 && col < size && m[row][col] == 0 {
				utah(row, col, word)
				word++
			}
			row += 2
			col -= 2
			if row >= size || col < 0 {
				break
			}
		}
		row += 3
		col++
		if row >= size && col >= size {
			break
		}
	}
	if m[size-1][size-1] == 0 {
		m[size-1][size-1], m[size-2][size-2] = 1, 1
	}
	return m
}

// place draws the words with the finder pattern around each region.
func place(words []byte, s symbol) Matrix {
	out := make(Matrix, s.size)
	for r := range out {
		out[r] = make([]bool, s.size)
	}
	block := s.size / s.regions // region with its border
	inner := block - 2
	for r := range out {
		for c := range out[r] {
			y, x := r%block, c%block
			out[r][c] = x == 0 || y == block-1 || (y == 0 && x%2 == 0) || (x == block-1 && y%2 == 1)
		}
	}
	for r, line := range layout(inner * s.regions) {
		for c, v := range line {
			dark := v == 1
			if v > 1 {
				dark = words[v/10-1]>>(8-v%10)&1 == 1
			}
			out[r/inner*block+r%inner+1][c/inner*block+c%inner+1] = dark
		}
	}
	return out
}

// SVG draws the symbol with a quiet zone of two modules.
func (m Matrix) SVG() string {
	var b strings.Builder
	n := len(m) + 4
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges"><rect width="%d" height="%d" fill="#fff"/><path d="`, n, n, n, n)
	for r, line := range m {
		for c, dark := range line {
			if dark {
				fmt.Fprintf(&b, "M%d %dh1v1h-1z", c+2, r+2)
			}
		}
	}
	b.WriteString(`"/></svg>`)
	return b.String()
}

// PNG draws the symbol with the given number of pixels for each module.
func (m Matrix) PNG(scale int) ([]byte, error) {
	n := (len(m) + 4) * scale
	img := image.NewPaletted(image.Rect(0, 0, n, n), color.Palette{color.White, color.Black})
	for y := range n {
		for x := range n {
			r, c := y/scale-2, x/scale-2
			if r >= 0 && c >= 0 && r < len(m) && c < len(m) && m[r][c] {
				img.SetColorIndex(x, y, 1)
			}
		}
	}
	var b bytes.Buffer
	err := png.Encode(&b, img)
	return b.Bytes(), err
}
