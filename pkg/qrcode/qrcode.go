// Package qrcode 提供纯 Go 标准库实现的 QR Code（ISO/IEC 18004 Byte 模式，ECC-L）编码与 PNG DataURL 生成。
package qrcode

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/png"
	"math"
)

type versionSpec struct {
	version      int
	size         int
	dataBytes    int
	ecBytesPerBk int
	blocksGroup1 int
	dataPerBkG1  int
	blocksGroup2 int
	dataPerBkG2  int
	alignCoords  []int
}

// ISO/IEC 18004 Version 1~10, Error Correction Level L.
var specsL = []versionSpec{
	{1, 21, 19, 7, 1, 19, 0, 0, nil},
	{2, 25, 34, 10, 1, 34, 0, 0, []int{6, 18}},
	{3, 29, 55, 15, 1, 55, 0, 0, []int{6, 22}},
	{4, 33, 80, 20, 1, 80, 0, 0, []int{6, 26}},
	{5, 37, 108, 26, 1, 108, 0, 0, []int{6, 30}},
	{6, 41, 136, 18, 2, 68, 0, 0, []int{6, 34}},
	{7, 45, 156, 20, 2, 78, 0, 0, []int{6, 22, 38}},
	{8, 49, 194, 24, 2, 97, 0, 0, []int{6, 24, 42}},
	{9, 53, 232, 30, 2, 116, 0, 0, []int{6, 26, 46}},
	{10, 57, 274, 18, 2, 68, 2, 69, []int{6, 28, 50}},
}

var (
	gfExp [512]byte
	gfLog [256]byte
)

func init() {
	x := 1
	for i := 0; i < 255; i++ {
		gfExp[i] = byte(x)
		gfLog[x] = byte(i)
		x <<= 1
		if x&0x100 != 0 {
			x ^= 0x11d
		}
	}
	for i := 255; i < 512; i++ {
		gfExp[i] = gfExp[i-255]
	}
}

func gfMul(a, b byte) byte {
	if a == 0 || b == 0 {
		return 0
	}
	return gfExp[int(gfLog[a])+int(gfLog[b])]
}

func rsGeneratorPoly(degree int) []byte {
	gen := []byte{1}
	for i := 0; i < degree; i++ {
		next := make([]byte, len(gen)+1)
		factor := gfExp[i]
		for j := 0; j < len(gen); j++ {
			next[j] ^= gen[j]
			next[j+1] ^= gfMul(gen[j], factor)
		}
		gen = next
	}
	return gen
}

func rsRemainder(data []byte, ecLen int) []byte {
	gen := rsGeneratorPoly(ecLen)
	rem := make([]byte, ecLen)
	for _, b := range data {
		factor := b ^ rem[0]
		copy(rem, rem[1:])
		rem[ecLen-1] = 0
		for j := 0; j < ecLen; j++ {
			rem[j] ^= gfMul(gen[j+1], factor)
		}
	}
	return rem
}

// Encode 将文本编码为 QR 矩阵（true=深色模块，false=浅色模块）。
func Encode(content string) ([][]bool, error) {
	raw := []byte(content)
	if len(raw) == 0 {
		return nil, errors.New("qrcode: 内容不能为空")
	}

	var spec *versionSpec
	for i := range specsL {
		s := &specsL[i]
		headerBits := 4 + 8
		if s.version >= 10 {
			headerBits = 4 + 16
		}
		neededBytes := (headerBits + 8*len(raw) + 4 + 7) / 8
		if neededBytes <= s.dataBytes {
			spec = s
			break
		}
	}
	if spec == nil {
		return nil, errors.New("qrcode: 内容过长，超出 Version 10-L 容量上限")
	}

	codewords := buildDataCodewords(raw, *spec)
	finalBits := interleaveBlocks(codewords, *spec)

	n := spec.size
	modules := make([][]bool, n)
	reserved := make([][]bool, n)
	for i := 0; i < n; i++ {
		modules[i] = make([]bool, n)
		reserved[i] = make([]bool, n)
	}

	placeFunctionPatterns(modules, reserved, *spec)
	placeDataBits(modules, reserved, finalBits, n)

	bestMask := 0
	bestScore := math.MaxInt
	var bestModules [][]bool
	for mask := 0; mask < 8; mask++ {
		cand := cloneMatrix(modules)
		applyMask(cand, reserved, mask, n)
		placeFormatInfo(cand, mask, n)
		if spec.version >= 7 {
			placeVersionInfo(cand, spec.version, n)
		}
		score := penaltyScore(cand, n)
		if score < bestScore {
			bestScore = score
			bestMask = mask
			bestModules = cand
		}
	}
	_ = bestMask
	return bestModules, nil
}

// EncodePNGDataURL 生成带 4-module 静区的 PNG 图片并编码为 data:image/png;base64,...。
func EncodePNGDataURL(content string, size int) (string, error) {
	matrix, err := Encode(content)
	if err != nil {
		return "", err
	}
	n := len(matrix)
	const quiet = 4
	totalModules := n + quiet*2
	if size <= 0 {
		size = 260
	}
	scale := size / totalModules
	if scale < 2 {
		scale = 2
	}
	imgSize := totalModules * scale

	img := image.NewGray(image.Rect(0, 0, imgSize, imgSize))
	white := color.Gray{Y: 255}
	black := color.Gray{Y: 20}
	for y := 0; y < imgSize; y++ {
		for x := 0; x < imgSize; x++ {
			img.SetGray(x, y, white)
		}
	}

	for my := 0; my < n; my++ {
		for mx := 0; mx < n; mx++ {
			if !matrix[my][mx] {
				continue
			}
			px0 := (mx + quiet) * scale
			py0 := (my + quiet) * scale
			for dy := 0; dy < scale; dy++ {
				for dx := 0; dx < scale; dx++ {
					img.SetGray(px0+dx, py0+dy, black)
				}
			}
		}
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

func buildDataCodewords(raw []byte, spec versionSpec) []byte {
	var bits []byte
	appendBits := func(val, length int) {
		for i := length - 1; i >= 0; i-- {
			bits = append(bits, byte((val>>i)&1))
		}
	}

	appendBits(0b0100, 4) // Byte mode
	if spec.version < 10 {
		appendBits(len(raw), 8)
	} else {
		appendBits(len(raw), 16)
	}
	for _, b := range raw {
		appendBits(int(b), 8)
	}

	maxBits := spec.dataBytes * 8
	term := 4
	if maxBits-len(bits) < term {
		term = maxBits - len(bits)
	}
	appendBits(0, term)
	for len(bits)%8 != 0 {
		bits = append(bits, 0)
	}

	out := make([]byte, 0, spec.dataBytes)
	for i := 0; i < len(bits); i += 8 {
		var b byte
		for j := 0; j < 8; j++ {
			b = (b << 1) | bits[i+j]
		}
		out = append(out, b)
	}
	padBytes := [2]byte{0xec, 0x11}
	for i := 0; len(out) < spec.dataBytes; i++ {
		out = append(out, padBytes[i%2])
	}
	return out
}

func interleaveBlocks(data []byte, spec versionSpec) []byte {
	totalBlocks := spec.blocksGroup1 + spec.blocksGroup2
	dataBlocks := make([][]byte, 0, totalBlocks)
	ecBlocks := make([][]byte, 0, totalBlocks)

	offset := 0
	for i := 0; i < spec.blocksGroup1; i++ {
		blk := data[offset : offset+spec.dataPerBkG1]
		offset += spec.dataPerBkG1
		dataBlocks = append(dataBlocks, blk)
		ecBlocks = append(ecBlocks, rsRemainder(blk, spec.ecBytesPerBk))
	}
	for i := 0; i < spec.blocksGroup2; i++ {
		blk := data[offset : offset+spec.dataPerBkG2]
		offset += spec.dataPerBkG2
		dataBlocks = append(dataBlocks, blk)
		ecBlocks = append(ecBlocks, rsRemainder(blk, spec.ecBytesPerBk))
	}

	maxDataLen := spec.dataPerBkG1
	if spec.dataPerBkG2 > maxDataLen {
		maxDataLen = spec.dataPerBkG2
	}

	var interleaved []byte
	for i := 0; i < maxDataLen; i++ {
		for _, blk := range dataBlocks {
			if i < len(blk) {
				interleaved = append(interleaved, blk[i])
			}
		}
	}
	for i := 0; i < spec.ecBytesPerBk; i++ {
		for _, ec := range ecBlocks {
			interleaved = append(interleaved, ec[i])
		}
	}

	bits := make([]byte, 0, len(interleaved)*8)
	for _, b := range interleaved {
		for i := 7; i >= 0; i-- {
			bits = append(bits, (b>>i)&1)
		}
	}
	return bits
}

func placeFunctionPatterns(m, res [][]bool, spec versionSpec) {
	n := spec.size
	placeFinder := func(ox, oy int) {
		for dy := -1; dy <= 7; dy++ {
			for dx := -1; dx <= 7; dx++ {
				x, y := ox+dx, oy+dy
				if x < 0 || y < 0 || x >= n || y >= n {
					continue
				}
				res[y][x] = true
				if dx == -1 || dx == 7 || dy == -1 || dy == 7 {
					m[y][x] = false
					continue
				}
				border := dx == 0 || dx == 6 || dy == 0 || dy == 6
				inner := dx >= 2 && dx <= 4 && dy >= 2 && dy <= 4
				m[y][x] = border || inner
			}
		}
	}
	placeFinder(0, 0)
	placeFinder(n-7, 0)
	placeFinder(0, n-7)

	for i := 8; i < n-8; i++ {
		dark := i%2 == 0
		res[6][i] = true
		m[6][i] = dark
		res[i][6] = true
		m[i][6] = dark
	}

	// Dark module.
	res[4*spec.version+9][8] = true
	m[4*spec.version+9][8] = true

	// Alignment patterns.
	coords := spec.alignCoords
	for i, cy := range coords {
		for j, cx := range coords {
			if (i == 0 && j == 0) || (i == 0 && j == len(coords)-1) || (i == len(coords)-1 && j == 0) {
				continue
			}
			for dy := -2; dy <= 2; dy++ {
				for dx := -2; dx <= 2; dx++ {
					res[cy+dy][cx+dx] = true
					m[cy+dy][cx+dx] = dx == -2 || dx == 2 || dy == -2 || dy == 2 || (dx == 0 && dy == 0)
				}
			}
		}
	}

	// Format info reserved cells.
	for i := 0; i < 9; i++ {
		if i != 6 {
			res[8][i] = true
			res[i][8] = true
		}
	}
	for i := 0; i < 8; i++ {
		res[8][n-1-i] = true
	}
	for i := 0; i < 7; i++ {
		res[n-1-i][8] = true
	}

	// Version info reserved cells (Version >= 7).
	if spec.version >= 7 {
		for i := 0; i < 6; i++ {
			for j := 0; j < 3; j++ {
				res[i][n-11+j] = true
				res[n-11+j][i] = true
			}
		}
	}
}

func placeDataBits(m, res [][]bool, bits []byte, n int) {
	idx := 0
	upward := true
	for x := n - 1; x >= 1; x -= 2 {
		if x == 6 {
			x--
		}
		for step := 0; step < n; step++ {
			y := n - 1 - step
			if !upward {
				y = step
			}
			for dx := 0; dx <= 1; dx++ {
				cx := x - dx
				if res[y][cx] {
					continue
				}
				if idx < len(bits) {
					m[y][cx] = bits[idx] == 1
					idx++
				}
			}
		}
		upward = !upward
	}
}

func applyMask(m, res [][]bool, mask, n int) {
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			if res[y][x] {
				continue
			}
			var invert bool
			switch mask {
			case 0:
				invert = (y+x)%2 == 0
			case 1:
				invert = y%2 == 0
			case 2:
				invert = x%3 == 0
			case 3:
				invert = (y+x)%3 == 0
			case 4:
				invert = (y/2+x/3)%2 == 0
			case 5:
				invert = (y*x)%2+(y*x)%3 == 0
			case 6:
				invert = ((y*x)%2+(y*x)%3)%2 == 0
			case 7:
				invert = ((y+x)%2+(y*x)%3)%2 == 0
			}
			if invert {
				m[y][x] = !m[y][x]
			}
		}
	}
}

func placeFormatInfo(m [][]bool, mask, n int) {
	// ECC Level L = 01, Format data = (01 << 3) | mask.
	data := (0b01 << 3) | mask
	rem := data
	for i := 0; i < 10; i++ {
		rem = (rem << 1) ^ ((rem >> 9) * 0x537)
	}
	bits := ((data << 10) | rem) ^ 0x5412

	for i := 0; i <= 5; i++ {
		m[8][i] = ((bits >> (14 - i)) & 1) == 1
	}
	m[8][7] = ((bits >> 8) & 1) == 1
	m[8][8] = ((bits >> 7) & 1) == 1
	m[7][8] = ((bits >> 6) & 1) == 1
	for i := 9; i < 15; i++ {
		m[14-i][8] = ((bits >> (14 - i)) & 1) == 1
	}

	for i := 0; i < 8; i++ {
		m[8][n-1-i] = ((bits >> i) & 1) == 1
	}
	for i := 0; i < 7; i++ {
		m[n-1-i][8] = ((bits >> (14 - i)) & 1) == 1
	}
}

func placeVersionInfo(m [][]bool, version, n int) {
	rem := version
	for i := 0; i < 12; i++ {
		rem = (rem << 1) ^ ((rem >> 11) * 0x1f25)
	}
	bits := (version << 12) | rem
	for i := 0; i < 18; i++ {
		bit := ((bits >> i) & 1) == 1
		a := n - 11 + i%3
		b := i / 3
		m[b][a] = bit
		m[a][b] = bit
	}
}

func penaltyScore(m [][]bool, n int) int {
	score := 0
	// Rule 1: 5+ consecutive modules in row/col.
	for y := 0; y < n; y++ {
		run := 1
		for x := 1; x < n; x++ {
			if m[y][x] == m[y][x-1] {
				run++
				if run == 5 {
					score += 3
				} else if run > 5 {
					score++
				}
			} else {
				run = 1
			}
		}
	}
	for x := 0; x < n; x++ {
		run := 1
		for y := 1; y < n; y++ {
			if m[y][x] == m[y-1][x] {
				run++
				if run == 5 {
					score += 3
				} else if run > 5 {
					score++
				}
			} else {
				run = 1
			}
		}
	}
	// Rule 2: 2x2 blocks.
	for y := 0; y < n-1; y++ {
		for x := 0; x < n-1; x++ {
			v := m[y][x]
			if m[y][x+1] == v && m[y+1][x] == v && m[y+1][x+1] == v {
				score += 3
			}
		}
	}
	return score
}

func cloneMatrix(src [][]bool) [][]bool {
	out := make([][]bool, len(src))
	for i := range src {
		out[i] = make([]bool, len(src[i]))
		copy(out[i], src[i])
	}
	return out
}
