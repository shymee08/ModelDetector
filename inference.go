package modeldetector

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"sync"
)

const (
	ValueMin       = 1
	ValueMax       = 355
	Dimension      = 355
	ETOrigDim      = 148745
	ETExtDim       = 178622
	AcceptTauAbs   = 0.46
	AcceptDomRival = 1.65
	AcceptDomU     = 1.40
)

var OperatingPoints = map[string]map[string]any{
	"relaxed": {"id": "relaxed", "label": "宽松召回档", "tau_abs": 0.40, "dom_rival": 1.80, "dom_u": 1.20},
	"default": {"id": "default", "label": "默认平衡档", "tau_abs": 0.46, "dom_rival": 1.65, "dom_u": 1.40},
	"strict":  {"id": "strict", "label": "严格高精档", "tau_abs": 0.60, "dom_rival": 3.50, "dom_u": 2.00},
}

const (
	gammaCondVMF   = 0.38
	uUniformWeight = 0.20
	uSiblingWeight = 0.80
	alphaSibling   = 0.65
	siblingClip    = 6.0
)

var vmfWeights6 = [...]float64{0.22, 0.15, 0.15, 0.15, 0.16, 0.17}
var debiasedSibMask = [...]float64{1, 1, 0, 0, 0, 0, 1, 1, 0, 0, 1, 1, 0}

var stableCDFCols = func() []int {
	out := make([]int, 0, 162)
	for _, ab := range [][2]int{{0, 64}, {86, 154}, {195, 225}} {
		for i := ab[0]; i < ab[1]; i++ {
			out = append(out, i)
		}
	}
	return out
}()

var subliminalCols = func() []int {
	out := make([]int, 0, 137)
	for _, ab := range [][2]int{{0, 12}, {22, 44}, {54, 64}, {86, 96}, {96, 104}, {113, 125}, {125, 133}, {142, 154}, {195, 225}} {
		for i := ab[0]; i < ab[1]; i++ {
			out = append(out, i)
		}
	}
	return out
}()

var macroCols = func() []int {
	skip := make([]bool, 225)
	for _, c := range subliminalCols {
		skip[c] = true
	}
	out := make([]int, 0, 225-len(subliminalCols))
	for i := 0; i < 225; i++ {
		if !skip[i] {
			out = append(out, i)
		}
	}
	return out
}()

var CanonicalSuitePromptKeys = map[string]string{
	"query-01": "9193a39b7a2d6dcc918fd94a7ec5532e7c71b0e3ab699ff27e112c2107e27eca",
	"query-02": "c433b4f9776239bc5d3902aa81974d6e918fd855d6f0675753a33c541160136c",
	"query-03": "5a7c96dfefadae622dafeadecd9691cdfc7c1f5e2bc90fc95ee2639714718dfd",
	"query-04": "6c6b8e99caef7a504a0d73c3e776a37c67a331d55bd7a6426ffe6b9f825d122f",
	"query-05": "97da2b4d4800fde156a88164d4ca569af1ae0a891430a0ca6306694f98cc7b41",
	"query-06": "505fe8562ddb73375b9e6bfc565918be9ae4ad6b11bb22ff32f7fc27fdf1e4ff",
	"query-07": "c0324aa3b5e85df01203e0140fdc75bb6e52d23a54495aef604b64e5ea9b0b1b",
	"query-08": "ab04bb52f281cfb2c3642f287dc4a2decf73aa91bac15f2fde989b92067253b8",
	"query-09": "1060c361c623c14d93fed6db02b1b2485be169dbfce7e4466b64c61dd75be17e",
	"query-10": "3ed070b1a6b51a3dd8c9e27f4f4d9a1b8e401a398e4859b751d9f68a3a2801f2",
	"query-11": "bdac571f19170f6ef64bfbaecc18ca99e7a9b34b3d699d605f9126c4c1681094",
	"query-12": "ea9bcbb4e5dd2b632b3d7a9aab337e2e83397165056fa6f505888f2f8aca2973",
	"query-13": "7ee6edcd8c2b7a35de95fb437ce1742178b3f440203c22dffdfb00e9eab88704",
	"query-14": "373e57037c0e0cd10c6c12c81fed29d39f04e271f25a75f5b8fc0e5d4b9ec476",
	"query-15": "eb2d2bd627bbd2e36c6a1d44ff226267b65e6bb23cd31559057f721e7e1605ed",
	"query-16": "4f945fc4c430f5931fca691081321a8c33ca7e7a2366c8ff0d6c9799cceca1ae",
	"query-17": "b2b41d952afa6553070c55afc74465a802e41b315de22ae0801eb7cc1832df20",
	"query-18": "f4fb8e2678a9f10a63d385bb38ed9673ef8c6ac19857e76e4864a7f172520bb6",
	"query-19": "4ca4e34aede6e6dca2f5dd305fc88707b398aab3a7b14867f7c015d3f3df9bde",
	"query-20": "530db425362ee28befd3f62c3f7dd62b7063c33cf92de6114b26f8c288289fce",
	"query-21": "582476227819e2f9b05db4a649b835542884357f7fe76f931a9aa11dd1709713",
	"query-22": "b9853c65d42cb2bfd0ef8ccb760284dbf98f1bb1e6c2afb8bb9c3ca64cac2707",
	"query-23": "7a17ed126de4b8ed1f5e827d41ff0dee4baf8c7a69956faa5ad5c2aa7f6009dd",
	"query-24": "509e646ae4fda54777ce0b04e45635365d9e12b6a620e092d994f0d6e11b6a2d",
	"query-25": "91eb1f6957e1595eb029d8329cd653bcb2e237b9f148cda37326c1d0e2f0fff9",
	"query-26": "e59bf41d5103d128ab2ea756237c910c794eca2767bf014033ab2fda54532b41",
	"query-27": "8a8167e82623f9f55a908d9fb38e2443140711948c3ff522c380abbce6f74c59",
	"query-28": "ea002726929ee4ca4ca1d8d4525126f49dfcc2b8991fed3f26d149af0b86dab2",
	"query-29": "3173b8424a02fcc77d1d2d6b64a67b8f2cb828bf48db703ae205760cfa6b8968",
	"query-30": "533d41ee76d5b6c56b1e39119b058e5fa6618d1fd1cc68436072aa08e59f51ed",
	"query-31": "a9bb6b157f4abb56a33ba3508d11f520cd5276828aececcff9c6f6b0f3dafd0a",
	"query-32": "1ea4a0919a5ca6177e32887f9f47200a258a98aa30ea07fa9b1bb08d8f652b09",
	"query-33": "27f6fba81e6e53f00e937f68ca66ad0dc4ee7c6d695bb2b17057afca8d2b2728",
	"query-34": "a8b5b17836a1facdde5e9554be860cea3975de6afdd3fe602a0fce7a295e4d90",
	"query-35": "d06818552560385730b4c4258a224d28e7c0f8e730c34eb21edc81ef047cb4b8",
	"query-36": "ba13e7f54f59bdb13d0d3f8af868724634c77742ee9b7c4ca3c9c043836301d5",
}

func requiredMap(m map[string]any, key string) (map[string]any, error) {
	v, ok := m[key]
	if !ok {
		return nil, fmt.Errorf("missing %q", key)
	}
	out, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%q must be an object", key)
	}
	return out, nil
}

func requiredValue(m map[string]any, key string) (any, error) {
	v, ok := m[key]
	if !ok {
		return nil, fmt.Errorf("missing %q", key)
	}
	return v, nil
}

func asFloat(v any) (float64, error) {
	switch x := v.(type) {
	case float64:
		return x, nil
	case float32:
		return float64(x), nil
	case int:
		return float64(x), nil
	case int8:
		return float64(x), nil
	case int16:
		return float64(x), nil
	case int32:
		return float64(x), nil
	case int64:
		return float64(x), nil
	case uint:
		return float64(x), nil
	case uint64:
		return float64(x), nil
	case json.Number:
		return x.Float64()
	case string:
		return strconv.ParseFloat(x, 64)
	default:
		return 0, fmt.Errorf("expected number, got %T", v)
	}
}

func mapFloat(m map[string]any, key string) (float64, error) {
	v, err := requiredValue(m, key)
	if err != nil {
		return 0, err
	}
	f, err := asFloat(v)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", key, err)
	}
	return f, nil
}

func mapInt(m map[string]any, key string) (int, error) {
	f, err := mapFloat(m, key)
	if err != nil {
		return 0, err
	}
	if math.IsNaN(f) || math.IsInf(f, 0) || f != math.Trunc(f) {
		return 0, fmt.Errorf("%s must be an integer", key)
	}
	return int(f), nil
}

func asSlice(v any) ([]any, error) {
	if a, ok := v.([]any); ok {
		return a, nil
	}
	switch a := v.(type) {
	case []int:
		out := make([]any, len(a))
		for i, x := range a {
			out[i] = x
		}
		return out, nil
	case []float64:
		out := make([]any, len(a))
		for i, x := range a {
			out[i] = x
		}
		return out, nil
	case []string:
		out := make([]any, len(a))
		for i, x := range a {
			out[i] = x
		}
		return out, nil
	case []map[string]any:
		out := make([]any, len(a))
		for i, x := range a {
			out[i] = x
		}
		return out, nil
	default:
		return nil, fmt.Errorf("expected array, got %T", v)
	}
}

func mapSlice(m map[string]any, key string) ([]any, error) {
	v, err := requiredValue(m, key)
	if err != nil {
		return nil, err
	}
	a, err := asSlice(v)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", key, err)
	}
	return a, nil
}

func PackF64(a []float64) string {
	raw := make([]byte, 8*len(a))
	for i, v := range a {
		binary.LittleEndian.PutUint64(raw[i*8:], math.Float64bits(v))
	}
	return base64.StdEncoding.EncodeToString(raw)
}

func PackF32(a []float64) map[string]any {
	raw := make([]byte, 4*len(a))
	for i, v := range a {
		binary.LittleEndian.PutUint32(raw[i*4:], math.Float32bits(float32(v)))
	}
	return map[string]any{"f32": base64.StdEncoding.EncodeToString(raw)}
}

func unpackF64(v any, shape ...int) ([]float64, error) {
	var b64 string
	is32 := false
	if obj, ok := v.(map[string]any); ok {
		fv, ok := obj["f32"]
		if !ok {
			return nil, errors.New("float tensor object has no f32 field")
		}
		b64, ok = fv.(string)
		if !ok {
			return nil, errors.New("f32 tensor must be base64 text")
		}
		is32 = true
	} else {
		var ok bool
		b64, ok = v.(string)
		if !ok {
			return nil, fmt.Errorf("float tensor must be text or f32 object, got %T", v)
		}
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, fmt.Errorf("invalid tensor base64: %w", err)
	}
	width := 8
	if is32 {
		width = 4
	}
	if len(raw)%width != 0 {
		return nil, fmt.Errorf("tensor byte length %d is not aligned", len(raw))
	}
	out := make([]float64, len(raw)/width)
	if is32 {
		for i := range out {
			out[i] = float64(math.Float32frombits(binary.LittleEndian.Uint32(raw[i*4:])))
		}
	} else {
		for i := range out {
			out[i] = math.Float64frombits(binary.LittleEndian.Uint64(raw[i*8:]))
		}
	}
	if len(shape) > 0 {
		n := 1
		for _, d := range shape {
			if d < 0 {
				return nil, errors.New("negative tensor dimension")
			}
			n *= d
		}
		if n != len(out) {
			return nil, fmt.Errorf("tensor has %d values, shape requires %d", len(out), n)
		}
	}
	return out, nil
}

func unpackF64Field(m map[string]any, key string, shape ...int) ([]float64, error) {
	v, err := requiredValue(m, key)
	if err != nil {
		return nil, err
	}
	out, err := unpackF64(v, shape...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", key, err)
	}
	return out, nil
}

func PackI32(a []int) string {
	raw := make([]byte, 4*len(a))
	for i, v := range a {
		binary.LittleEndian.PutUint32(raw[i*4:], uint32(int32(v)))
	}
	return base64.StdEncoding.EncodeToString(raw)
}

func unpackI32(v any) ([]int, error) {
	b64, ok := v.(string)
	if !ok {
		return nil, fmt.Errorf("int tensor must be text, got %T", v)
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, err
	}
	if len(raw)%4 != 0 {
		return nil, errors.New("int32 tensor is not aligned")
	}
	out := make([]int, len(raw)/4)
	for i := range out {
		out[i] = int(int32(binary.LittleEndian.Uint32(raw[i*4:])))
	}
	return out, nil
}

type matrix struct {
	r, c int
	a    []float64
}

func newMatrix(r, c int) matrix          { return matrix{r: r, c: c, a: make([]float64, r*c)} }
func (m matrix) at(i, j int) float64     { return m.a[i*m.c+j] }
func (m matrix) set(i, j int, v float64) { m.a[i*m.c+j] = v }

func PackMatI8(m matrix) map[string]any  { return packMatInt(m, 8) }
func PackMatI16(m matrix) map[string]any { return packMatInt(m, 16) }
func packMatInt(m matrix, bits int) map[string]any {
	if m.r == 0 || m.c == 0 {
		out := map[string]any{"shape": []int{m.r, m.c}, "scales": "", "data": ""}
		if bits == 8 {
			out["bits"] = 8
		}
		return out
	}
	denom := 32767.0
	if bits == 8 {
		denom = 127.0
	}
	scales := make([]float32, m.r)
	q := make([]int, len(m.a))
	for i := 0; i < m.r; i++ {
		mx := 0.0
		for j := 0; j < m.c; j++ {
			if v := math.Abs(m.at(i, j)); v > mx {
				mx = v
			}
		}
		if mx > 0 {
			scales[i] = float32(mx / denom)
		}
		s := float64(scales[i])
		if s == 0 {
			s = 1
		}
		for j := 0; j < m.c; j++ {
			if scales[i] == 0 {
				q[i*m.c+j] = 0
				continue
			}
			v := math.Max(-denom, math.Min(denom, m.at(i, j)/s))
			q[i*m.c+j] = int(math.RoundToEven(v))
		}
	}
	sraw := make([]byte, 4*len(scales))
	for i, v := range scales {
		binary.LittleEndian.PutUint32(sraw[i*4:], math.Float32bits(v))
	}
	var draw []byte
	if bits == 8 {
		draw = make([]byte, len(q))
		for i, v := range q {
			draw[i] = byte(int8(v))
		}
	} else {
		draw = make([]byte, 2*len(q))
		for i, v := range q {
			binary.LittleEndian.PutUint16(draw[i*2:], uint16(int16(v)))
		}
	}
	out := map[string]any{"shape": []int{m.r, m.c}, "scales": base64.StdEncoding.EncodeToString(sraw), "data": base64.StdEncoding.EncodeToString(draw)}
	if bits == 8 {
		out["bits"] = 8
	}
	return out
}

func unpackMatI16(obj map[string]any) (matrix, error) {
	sh, err := mapSlice(obj, "shape")
	if err != nil {
		return matrix{}, err
	}
	if len(sh) != 2 {
		return matrix{}, errors.New("matrix shape must have two entries")
	}
	rf, err := asFloat(sh[0])
	if err != nil {
		return matrix{}, err
	}
	cf, err := asFloat(sh[1])
	if err != nil {
		return matrix{}, err
	}
	r, c := int(rf), int(cf)
	if r < 0 || c < 0 {
		return matrix{}, errors.New("negative matrix shape")
	}
	if r == 0 || c == 0 {
		return newMatrix(r, c), nil
	}
	bits := 16
	if bv, ok := obj["bits"]; ok {
		f, e := asFloat(bv)
		if e != nil {
			return matrix{}, e
		}
		bits = int(f)
	}
	sv, err := requiredValue(obj, "scales")
	if err != nil {
		return matrix{}, err
	}
	scales, err := unpackF64(map[string]any{"f32": sv})
	if err != nil {
		return matrix{}, err
	}
	if len(scales) != r {
		return matrix{}, fmt.Errorf("matrix has %d scales for %d rows", len(scales), r)
	}
	dv, err := requiredValue(obj, "data")
	if err != nil {
		return matrix{}, err
	}
	ds, ok := dv.(string)
	if !ok {
		return matrix{}, errors.New("matrix data must be base64 text")
	}
	raw, err := base64.StdEncoding.DecodeString(ds)
	if err != nil {
		return matrix{}, err
	}
	width := 2
	if bits == 8 {
		width = 1
	}
	if len(raw) != r*c*width {
		return matrix{}, fmt.Errorf("matrix data length %d, want %d", len(raw), r*c*width)
	}
	out := newMatrix(r, c)
	for i := 0; i < r; i++ {
		for j := 0; j < c; j++ {
			var q float64
			p := i*c + j
			if bits == 8 {
				q = float64(int8(raw[p]))
			} else {
				q = float64(int16(binary.LittleEndian.Uint16(raw[p*2:])))
			}
			out.a[p] = q * scales[i]
		}
	}
	return out, nil
}

func unpackMatField(m map[string]any, key string) (matrix, error) {
	o, err := requiredMap(m, key)
	if err != nil {
		return matrix{}, err
	}
	out, err := unpackMatI16(o)
	if err != nil {
		return matrix{}, fmt.Errorf("%s: %w", key, err)
	}
	return out, nil
}

func legPolyMatrix(x []float64, maxDeg int) matrix {
	n := len(x)
	out := newMatrix(n, maxDeg)
	if maxDeg == 0 {
		return out
	}
	km1 := make([]float64, n)
	for i := range km1 {
		km1[i] = 1
	}
	pk := append([]float64(nil), x...)
	for i := 0; i < n; i++ {
		out.a[i*maxDeg] = x[i]
	}
	for k := 1; k < maxDeg; k++ {
		kp := make([]float64, n)
		for i := 0; i < n; i++ {
			kp[i] = ((2*float64(k)+1)*x[i]*pk[i] - float64(k)*km1[i]) / float64(k+1)
			out.a[i*maxDeg+k] = kp[i]
		}
		km1, pk = pk, kp
	}
	return out
}

func stableSortIndices(keys []float64) []int {
	p := make([]int, len(keys))
	for i := range p {
		p[i] = i
	}
	sort.SliceStable(p, func(i, j int) bool { return keys[p[i]] < keys[p[j]] })
	return p
}
func inversePerm(p []int) []int {
	out := make([]int, len(p))
	for i, v := range p {
		out[v] = i
	}
	return out
}

type staticData struct {
	resBasis, margBasis                         matrix
	cdfPerms, invCDFPerms                       [3][]int
	jumpOrder, invJumpOrder                     []int
	markovB, distMat, distSqMat                 []float64
	lagBucket                                   [52]uint8
	hCum                                        []float64
	perms3, perms4                              [][4]int
	isPrime, isRepDigit, isPalin, isAsc, isDesc []float64
	hund, ten, unit, dlen, dsum                 []int
	stepLUT                                     []int
}

var staticOnce sync.Once
var static *staticData

func buildPermutations(n int) [][4]int {
	out := make([][4]int, 0, 24)
	a := make([]int, n)
	for i := range a {
		a[i] = i
	}
	var rec func(int)
	rec = func(k int) {
		if k == n {
			var p [4]int
			copy(p[:], a)
			out = append(out, p)
			return
		}
		for i := k; i < n; i++ {
			a[k], a[i] = a[i], a[k]
			rec(k + 1)
			a[k], a[i] = a[i], a[k]
		}
	}
	rec(0)
	sort.Slice(out, func(i, j int) bool {
		for k := 0; k < n; k++ {
			if out[i][k] != out[j][k] {
				return out[i][k] < out[j][k]
			}
		}
		return false
	})
	return out
}

func initStatic() {
	s := &staticData{}
	vals := make([]int, Dimension)
	coord := make([]float64, Dimension)
	xg := make([]float64, Dimension)
	for i := 0; i < Dimension; i++ {
		v := i + 1
		vals[i] = v
		coord[i] = 2*(float64(v)-0.5)/355 - 1
		xg[i] = 2*(float64(v)-1)/354 - 1
	}
	leg12 := legPolyMatrix(coord, 12)
	s.resBasis = newMatrix(Dimension, 32)
	for i := 0; i < Dimension; i++ {
		for j := 0; j < 12; j++ {
			s.resBasis.set(i, j, leg12.at(i, j))
		}
		for j := 0; j < 10; j++ {
			if vals[i]%10 == j {
				s.resBasis.set(i, 12+j, 1)
			}
			if (vals[i]/10)%10 == j {
				s.resBasis.set(i, 22+j, 1)
			}
		}
	}
	leg8 := legPolyMatrix(xg, 8)
	s.margBasis = newMatrix(Dimension, 29)
	for i := 0; i < Dimension; i++ {
		for j := 0; j < 8; j++ {
			s.margBasis.set(i, j, leg8.at(i, j))
		}
		for group := 0; group < 2; group++ {
			d := vals[i] % 10
			if group == 1 {
				d = (vals[i] / 10) % 10
			}
			df := float64(d)
			for k := 1; k <= 5; k++ {
				s.margBasis.set(i, 8+group*9+k-1, math.Cos(2*math.Pi*float64(k)*df/10))
			}
			for k := 1; k <= 4; k++ {
				s.margBasis.set(i, 8+group*9+5+k-1, math.Sin(2*math.Pi*float64(k)*df/10))
			}
		}
	}
	hx := make([]float64, Dimension)
	for i, v := range vals {
		hx[i] = 2*float64(v/100)/3 - 1
	}
	hl := legPolyMatrix(hx, 3)
	for i := 0; i < Dimension; i++ {
		for j := 0; j < 3; j++ {
			s.margBasis.set(i, 26+j, hl.at(i, j))
		}
	}
	idx := make([]int, Dimension)
	for i := range idx {
		idx[i] = i
	}
	s.cdfPerms[0] = append([]int(nil), idx...)
	for g := 1; g <= 2; g++ {
		keys := make([]float64, Dimension)
		for i, v := range vals {
			d := v % 10
			if g == 2 {
				d = (v / 10) % 10
			}
			keys[i] = float64(d*1000 + i)
		}
		p := stableSortIndices(keys)
		s.cdfPerms[g] = p
	}
	for g := 0; g < 3; g++ {
		s.invCDFPerms[g] = inversePerm(s.cdfPerms[g])
	}
	s.jumpOrder = make([]int, Dimension*Dimension)
	s.invJumpOrder = make([]int, Dimension*Dimension)
	for pv := 0; pv < Dimension; pv++ {
		keys := make([]float64, Dimension)
		for j := range idx {
			keys[j] = float64(absInt(j-pv)*1000 + j)
		}
		jo := stableSortIndices(keys)
		for j, v := range jo {
			s.jumpOrder[pv*Dimension+j] = v
			s.invJumpOrder[pv*Dimension+v] = j
		}
	}
	s.markovB = make([]float64, Dimension*Dimension*11)
	s.distMat = make([]float64, Dimension*Dimension)
	s.distSqMat = make([]float64, Dimension*Dimension)
	for u := 0; u < Dimension; u++ {
		for v := 0; v < Dimension; v++ {
			d := absInt(v - u)
			base := (u*Dimension + v) * 11
			conds := [6]bool{d == 0, d == 1, d == 2, d >= 3 && d <= 5, d >= 6 && d <= 12, d >= 13 && d <= 30}
			for k, b := range conds {
				if b {
					s.markovB[base+k] = 1
				}
			}
			dist := float64(d) / 355
			s.markovB[base+6] = dist
			if v > u {
				s.markovB[base+7] = 1
			}
			if v%10 == u%10 {
				s.markovB[base+8] = 1
			}
			if v%10 == (u+1)%10 {
				s.markovB[base+9] = 1
			}
			if v/100 == u/100 {
				s.markovB[base+10] = 1
			}
			s.distMat[u*Dimension+v] = dist
			s.distSqMat[u*Dimension+v] = dist * dist
		}
	}
	s.lagBucket[2] = 1
	s.lagBucket[3] = 2
	for i := 4; i < 7; i++ {
		s.lagBucket[i] = 3
	}
	for i := 7; i < 13; i++ {
		s.lagBucket[i] = 4
	}
	for i := 13; i < 25; i++ {
		s.lagBucket[i] = 5
	}
	for i := 25; i < 51; i++ {
		s.lagBucket[i] = 6
	}
	s.hCum = make([]float64, Dimension)
	run := 0.0
	for i := 0; i < Dimension; i++ {
		run += 1 / float64(Dimension-i)
		s.hCum[i] = run
	}
	s.perms3 = buildPermutations(3)
	s.perms4 = buildPermutations(4)
	s.isPrime = make([]float64, Dimension)
	s.isRepDigit = make([]float64, Dimension)
	s.isPalin = make([]float64, Dimension)
	s.isAsc = make([]float64, Dimension)
	s.isDesc = make([]float64, Dimension)
	s.hund = make([]int, Dimension)
	s.ten = make([]int, Dimension)
	s.unit = make([]int, Dimension)
	s.dlen = make([]int, Dimension)
	s.dsum = make([]int, Dimension)
	for i, v := range vals {
		s.isPrime[i] = 1
		if v < 2 {
			s.isPrime[i] = 0
		} else {
			for d := 2; d*d <= v; d++ {
				if v%d == 0 {
					s.isPrime[i] = 0
					break
				}
			}
		}
		s.hund[i] = v / 100
		s.ten[i] = (v / 10) % 10
		s.unit[i] = v % 10
		if v >= 10 {
			s.dlen[i]++
		}
		if v >= 100 {
			s.dlen[i]++
		}
		s.dsum[i] = s.hund[i] + s.ten[i] + s.unit[i]
		str := strconv.Itoa(v)
		if len(str) >= 2 {
			rep, pal, asc, desc := true, true, true, true
			for j := 1; j < len(str); j++ {
				if str[j] != str[0] {
					rep = false
				}
				if str[j] != str[len(str)-1-j] {
					pal = false
				}
				if str[j-1] >= str[j] {
					asc = false
				}
				if str[j-1] <= str[j] {
					desc = false
				}
			}
			if rep {
				s.isRepDigit[i] = 1
			}
			if pal {
				s.isPalin[i] = 1
			}
			if asc {
				s.isAsc[i] = 1
			}
			if desc {
				s.isDesc[i] = 1
			}
		}
	}
	edges := []int{-200, -135, -90, -60, -40, -26, -17, -11, -7, -4, -3, -2, -1, 0, 1, 2, 3, 5, 8, 12, 18, 27, 41, 61, 91, 136, 201}
	s.stepLUT = make([]int, 709)
	for i := range s.stepLUT {
		d := i - 354
		s.stepLUT[i] = sort.Search(len(edges), func(j int) bool { return edges[j] > d })
	}
	static = s
}
func tables() *staticData { staticOnce.Do(initStatic); return static }

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
func sum(v []float64) float64 {
	s := 0.0
	for _, x := range v {
		s += x
	}
	return s
}
func mean(v []float64) float64 {
	if len(v) == 0 {
		return math.NaN()
	}
	return sum(v) / float64(len(v))
}
func variance(v []float64) float64 {
	m := mean(v)
	s := 0.0
	for _, x := range v {
		d := x - m
		s += d * d
	}
	return s / float64(len(v))
}
func std(v []float64) float64 { return math.Sqrt(variance(v)) }
func dot(a, b []float64) float64 {
	s := 0.0
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}
func norm(a []float64) float64 { return math.Sqrt(dot(a, a)) }
func appendVec(dst []float64, src ...[]float64) []float64 {
	for _, v := range src {
		dst = append(dst, v...)
	}
	return dst
}
func zeros(n int) []float64 { return make([]float64, n) }
func counts(vals []int, n int) []int {
	out := make([]int, n)
	for _, v := range vals {
		if v >= 0 && v < n {
			out[v]++
		}
	}
	return out
}
func weightedCounts(vals []int, w []float64, n int) []float64 {
	out := make([]float64, n)
	for i, v := range vals {
		if v >= 0 && v < n {
			out[v] += w[i]
		}
	}
	return out
}
func hellinger(c []int, alpha float64) []float64 {
	out := make([]float64, len(c))
	tot := 0.0
	for i, v := range c {
		out[i] = float64(v) + alpha
		tot += out[i]
	}
	inv := 1 / tot
	for i := range out {
		out[i] = math.Sqrt(out[i] * inv)
	}
	return out
}
func hellingerFloat(c []float64, alpha float64) []float64 {
	out := make([]float64, len(c))
	tot := 0.0
	for i, v := range c {
		out[i] = v + alpha
		tot += out[i]
	}
	inv := 1 / tot
	for i := range out {
		out[i] = math.Sqrt(out[i] * inv)
	}
	return out
}
func indepRes2(a, b []int, na, nb int) []float64 {
	n := len(a)
	out := make([]float64, na*nb)
	if n < 1 {
		return out
	}
	invN := 1 / float64(n)
	ca := make([]float64, na)
	cb := make([]float64, nb)
	obs := make([]float64, na*nb)
	for i := 0; i < n; i++ {
		ca[a[i]]++
		cb[b[i]]++
		obs[a[i]*nb+b[i]] += invN
	}
	for i := range ca {
		ca[i] = (ca[i] + 0.5) / (float64(n) + 0.5*float64(na))
	}
	for i := range cb {
		cb[i] = (cb[i] + 0.5) / (float64(n) + 0.5*float64(nb))
	}
	for i := 0; i < na; i++ {
		for j := 0; j < nb; j++ {
			e := ca[i] * cb[j]
			out[i*nb+j] = (obs[i*nb+j] - e) / math.Sqrt(e*invN+1e-3)
		}
	}
	return out
}
func sliceInts(a []int, lo, hi int) []int {
	if lo < 0 {
		lo = 0
	}
	if hi > len(a) {
		hi = len(a)
	}
	return a[lo:hi]
}
func quantileLinear(vals []float64, qs []float64) []float64 {
	s := append([]float64(nil), vals...)
	sort.Float64s(s)
	out := make([]float64, len(qs))
	n := len(s)
	if n == 0 {
		return out
	}
	for i, q := range qs {
		pos := q * float64(n-1)
		lo := int(math.Floor(pos))
		hi := minInt(lo+1, n-1)
		out[i] = s[lo] + (pos-float64(lo))*(s[hi]-s[lo])
	}
	return out
}
func corrcoef1d(a, b []float64) float64 {
	if len(a) < 2 {
		return 0
	}
	ma, mb := mean(a), mean(b)
	da := make([]float64, len(a))
	db := make([]float64, len(b))
	for i := range a {
		da[i] = a[i] - ma
		db[i] = b[i] - mb
	}
	den := math.Sqrt(dot(da, da) * dot(db, db))
	if den > 1e-12 {
		return dot(da, db) / den
	}
	return 0
}
func distinctOrder(arr []int) []int {
	seen := make([]bool, Dimension)
	out := make([]int, 0, len(arr))
	for _, v := range arr {
		z := v - 1
		if z >= 0 && z < Dimension && !seen[z] {
			seen[z] = true
			out = append(out, z)
		}
	}
	return out
}
func splitChunks(arr []int, k int) [][]int {
	n := len(arr)
	base, rem := n/k, n%k
	out := make([][]int, 0, k)
	pos := 0
	for i := 0; i < k; i++ {
		sz := base
		if i < rem {
			sz++
		}
		out = append(out, arr[pos:pos+sz])
		pos += sz
	}
	return out
}
func splitFloatChunks(arr []float64, k int) [][]float64 {
	n := len(arr)
	base, rem := n/k, n%k
	out := make([][]float64, 0, k)
	pos := 0
	for i := 0; i < k; i++ {
		sz := base
		if i < rem {
			sz++
		}
		out = append(out, arr[pos:pos+sz])
		pos += sz
	}
	return out
}
func boolMean(v []bool) float64 {
	if len(v) == 0 {
		return math.NaN()
	}
	n := 0
	for _, b := range v {
		if b {
			n++
		}
	}
	return float64(n) / float64(len(v))
}

func tokenCategories(v int) [11]int {
	z := v - 1
	return [11]int{z, z * 32 / Dimension, z * 16 / Dimension, z * 8 / Dimension, tables().unit[z], tables().ten[z], tables().hund[z], tables().dlen[z], v & 1, v % 5, v & 7}
}

func extractTabooFast(arr []int) []float64 {
	t := tables()
	L := len(arr)
	z0 := make([]int, L)
	cats := make([][11]int, L)
	cnt355 := make([]float64, Dimension)
	discCats := make([][]int, 11)
	for i, v := range arr {
		z0[i] = v - 1
		cats[i] = tokenCategories(v)
		cnt355[v-1]++
	}
	cs := make([]float64, Dimension+1)
	for i := 0; i < Dimension; i++ {
		cs[i+1] = cs[i] + cnt355[i]
	}
	denom := math.Max(float64(L*(L-1)), 1)
	sizes := []int{Dimension, 32, 16, 8, 10, 10, 4, 3, 2, 5, 8}
	for j, n := range sizes {
		a := make([]int, L)
		for i := range arr {
			a[i] = cats[i][j]
		}
		discCats[j] = a
		c := counts(a, n)
		s := 0.0
		for _, v := range c {
			f := float64(v)
			s += f * (f - 1)
		}
		_ = s
	}
	e0d := make([]float64, 11)
	for j, n := range sizes {
		c := counts(discCats[j], n)
		s := 0.0
		for _, v := range c {
			f := float64(v)
			s += f * (f - 1)
		}
		e0d[j] = s / denom
	}
	vbd := make([]float64, 11)
	for i, v := range e0d {
		vbd[i] = math.Max(v*(1-v), 1e-4)
	}
	rads := []int{1, 2, 5, 12, 25}
	e0p := make([]float64, 5)
	vbp := make([]float64, 5)
	for ri, rad := range rads {
		total := 0.0
		for u := 0; u < Dimension; u++ {
			lo := maxInt(0, u-rad)
			hi := minInt(Dimension, u+rad+1)
			total += cnt355[u] * (cs[hi] - cs[lo])
		}
		e0p[ri] = math.Max((total-float64(L))/denom, 0)
		vbp[ri] = math.Max(e0p[ri]*(1-e0p[ri]), 1e-4)
	}
	maxK := minInt(36, L-1)
	discOut := make([]float64, 11*18)
	proxOut := make([]float64, 5*18)
	winOut := make([]float64, 35)
	if maxK >= 1 {
		cntD := make([][]float64, 11)
		cntP := make([][]float64, 5)
		for j := 0; j < 11; j++ {
			cntD[j] = make([]float64, maxK)
		}
		for j := 0; j < 5; j++ {
			cntP[j] = make([]float64, maxK)
		}
		for k := 1; k <= maxK; k++ {
			for i := k; i < L; i++ {
				for j := 0; j < 11; j++ {
					if cats[i][j] == cats[i-k][j] {
						cntD[j][k-1]++
					}
				}
				d := absInt(arr[i] - arr[i-k])
				for j, rad := range rads {
					if d <= rad {
						cntP[j][k-1]++
					}
				}
			}
		}
		k16 := minInt(16, maxK)
		for k := 1; k <= k16; k++ {
			inv := 1 / float64(L-k)
			for j := 0; j < 11; j++ {
				discOut[j*18+k-1] = (cntD[j][k-1]*inv - e0d[j]) / math.Sqrt(vbd[j]*inv+2e-4)
			}
			for j := 0; j < 5; j++ {
				proxOut[j*18+k-1] = (cntP[j][k-1]*inv - e0p[j]) / math.Sqrt(vbp[j]*inv+2e-4)
			}
		}
		if maxK >= 17 {
			hi := minInt(24, maxK)
			den := 0
			for k := 17; k <= hi; k++ {
				den += L - k
			}
			inv := 1 / float64(den)
			for j := 0; j < 11; j++ {
				s := sum(cntD[j][16:hi])
				discOut[j*18+16] = (s*inv - e0d[j]) / math.Sqrt(vbd[j]*inv+2e-4)
			}
			for j := 0; j < 5; j++ {
				s := sum(cntP[j][16:hi])
				proxOut[j*18+16] = (s*inv - e0p[j]) / math.Sqrt(vbp[j]*inv+2e-4)
			}
		}
		if maxK >= 25 {
			den := 0
			for k := 25; k <= maxK; k++ {
				den += L - k
			}
			inv := 1 / float64(den)
			for j := 0; j < 11; j++ {
				s := sum(cntD[j][24:maxK])
				discOut[j*18+17] = (s*inv - e0d[j]) / math.Sqrt(vbd[j]*inv+2e-4)
			}
			for j := 0; j < 5; j++ {
				s := sum(cntP[j][24:maxK])
				proxOut[j*18+17] = (s*inv - e0p[j]) / math.Sqrt(vbp[j]*inv+2e-4)
			}
		}
		maxW := minInt(20, maxK)
		if maxW >= 3 {
			baseE := []float64{e0d[0], e0p[1], e0p[2], e0p[3], e0d[4], e0d[5], e0d[2]}
			oneMinus := make([]float64, 7)
			for i, v := range baseE {
				oneMinus[i] = 1 - math.Min(math.Max(v, 0), 0.999)
			}
			pos := 0
			for _, W := range []int{3, 5, 8, 12, 20} {
				if L > W {
					obs := make([]float64, 7)
					for row := W; row < L; row++ {
						for j := 0; j < 7; j++ {
							found := false
							for lag := 1; lag <= W; lag++ {
								var hit bool
								switch j {
								case 0:
									hit = cats[row][0] == cats[row-lag][0]
								case 1, 2, 3:
									hit = absInt(arr[row]-arr[row-lag]) <= rads[j]
								case 4:
									hit = cats[row][4] == cats[row-lag][4]
								case 5:
									hit = cats[row][5] == cats[row-lag][5]
								case 6:
									hit = cats[row][2] == cats[row-lag][2]
								}
								if hit {
									found = true
									break
								}
							}
							if found {
								obs[j]++
							}
						}
					}
					nw := float64(L - W)
					for j := 0; j < 7; j++ {
						ew := 1 - math.Pow(oneMinus[j], float64(W))
						vw := math.Max(ew*(1-ew), 1e-4)
						winOut[pos+j] = (obs[j]/nw - ew) / math.Sqrt(vw/nw+5e-4)
					}
				}
				pos += 7
			}
		}
	}
	_ = t
	return appendVec(nil, discOut, proxOut, winOut)
}

func extractSeqGrammar(arr []int) []float64 {
	t := tables()
	L := len(arr)
	z0 := make([]int, L)
	b16 := make([]int, L)
	un := make([]int, L)
	te := make([]int, L)
	hu := make([]int, L)
	dl := make([]int, L)
	ds := make([]int, L)
	m5 := make([]int, L)
	m2 := make([]int, L)
	for i, v := range arr {
		z := v - 1
		z0[i] = z
		b16[i] = z * 16 / Dimension
		un[i] = t.unit[z]
		te[i] = t.ten[z]
		hu[i] = t.hund[z]
		dl[i] = t.dlen[z]
		ds[i] = t.dsum[z] - 1
		m5[i] = v % 5
		m2[i] = v & 1
	}
	parts := make([][]float64, 0, 30)
	if L > 1 {
		parts = append(parts, indepRes2(un[:L-1], un[1:], 10, 10))
	} else {
		parts = append(parts, zeros(100))
	}
	// Insert the three preceding independent residual blocks in their original order.
	prefix := make([][]float64, 0, 4)
	if L > 1 {
		prefix = append(prefix, indepRes2(b16[:L-1], b16[1:], 16, 16))
	} else {
		prefix = append(prefix, zeros(256))
	}
	if L > 2 {
		prefix = append(prefix, indepRes2(b16[:L-2], b16[2:], 16, 16))
	} else {
		prefix = append(prefix, zeros(256))
	}
	if L > 1 {
		prefix = append(prefix, indepRes2(un[:L-1], un[1:], 10, 10))
	} else {
		prefix = append(prefix, zeros(100))
	}
	if L > 2 {
		prefix = append(prefix, indepRes2(un[:L-2], un[2:], 10, 10))
	} else {
		prefix = append(prefix, zeros(100))
	}
	parts = prefix
	cdl := counts(dl, 3)
	var cntDL3, cntHU3 []int
	if L >= 3 {
		parts = append(parts, indepRes2(dl[:L-1], dl[1:], 3, 3))
		pdl := make([]float64, 3)
		for i, v := range cdl {
			pdl[i] = (float64(v)+0.5)/float64(L) + 0
		}
		den := float64(L) + 1.5
		for i := range pdl {
			pdl[i] = (float64(cdl[i]) + 0.5) / den
		}
		edl := make([]float64, 27)
		dl3 := make([]int, L-2)
		for i := 0; i < 3; i++ {
			for j := 0; j < 3; j++ {
				for k := 0; k < 3; k++ {
					edl[(i*3+j)*3+k] = pdl[i] * pdl[j] * pdl[k]
				}
			}
		}
		for i := 0; i < L-2; i++ {
			dl3[i] = (dl[i]*3+dl[i+1])*3 + dl[i+2]
		}
		cntDL3 = counts(dl3, 27)
		inv := 1 / float64(L-2)
		r := make([]float64, 27)
		for i := range r {
			r[i] = (float64(cntDL3[i])*inv - edl[i]) / math.Sqrt(edl[i]*inv+1e-3)
		}
		parts = append(parts, r, indepRes2(hu[:L-1], hu[1:], 4, 4), indepRes2(hu[:L-2], hu[2:], 4, 4))
		chu := counts(hu, 4)
		phu := make([]float64, 4)
		for i := range phu {
			phu[i] = (float64(chu[i]) + 0.5) / float64(L+2)
		}
		ehu := make([]float64, 64)
		for i := 0; i < 4; i++ {
			for j := 0; j < 4; j++ {
				for k := 0; k < 4; k++ {
					ehu[(i*4+j)*4+k] = phu[i] * phu[j] * phu[k]
				}
			}
		}
		hu3 := make([]int, L-2)
		for i := range hu3 {
			hu3[i] = (hu[i]*4+hu[i+1])*4 + hu[i+2]
		}
		cntHU3 = counts(hu3, 64)
		r = make([]float64, 64)
		for i := range r {
			r[i] = (float64(cntHU3[i])*inv - ehu[i]) / math.Sqrt(ehu[i]*inv+1e-3)
		}
		parts = append(parts, r)
	} else {
		cntDL3 = make([]int, 27)
		cntHU3 = make([]int, 64)
		parts = append(parts, zeros(132))
	}
	teGE := make([]int, 0, L)
	unGE := make([]int, 0, L)
	for i, v := range arr {
		if v >= 10 {
			teGE = append(teGE, te[i])
			unGE = append(unGE, un[i])
		}
	}
	nGE := len(teGE)
	if nGE >= 5 {
		parts = append(parts, indepRes2(teGE, unGE, 10, 10))
	} else {
		parts = append(parts, zeros(100))
	}
	if L >= 3 {
		parts = append(parts, indepRes2(m5[:L-1], m5[1:], 5, 5), hellinger(counts(ds, 20), 0.15))
	} else {
		parts = append(parts, zeros(45))
	}
	a9 := make([][]float64, 9)
	for j := range a9 {
		a9[j] = make([]float64, L)
	}
	for i := range arr {
		z := z0[i]
		a9[0][i] = float64(m2[i])
		if m5[i] == 0 {
			a9[1][i] = 1
		}
		if un[i] == 0 {
			a9[2][i] = 1
		}
		if m2[i] == 1 && m5[i] != 0 {
			a9[3][i] = 1
		}
		a9[4][i] = t.isPrime[z]
		a9[5][i] = t.isRepDigit[z]
		a9[6][i] = t.isPalin[z]
		a9[7][i] = t.isAsc[z]
		a9[8][i] = t.isDesc[z]
	}
	mvs := make([]float64, 9)
	acs := make([]float64, 9)
	lex18 := make([]float64, 18)
	for j := 0; j < 9; j++ {
		mvs[j] = mean(a9[j])
		if L >= 2 {
			c := 0.0
			for i := 0; i < L-1; i++ {
				c += a9[j][i] * a9[j][i+1]
			}
			c = c/float64(L-1) - mvs[j]*mvs[j]
			acs[j] = c / math.Sqrt(math.Max(mvs[j]*(1-mvs[j]), 1e-3)/float64(L-1)+1e-3)
		}
		lex18[2*j] = mvs[j]
		lex18[2*j+1] = acs[j]
	}
	invL := 1 / float64(maxInt(L, 1))
	lexTail := make([]float64, 6)
	for i, v := range arr {
		u, tu, hh := un[i]&1, te[i]&1, hu[i]&1
		odd, even := u == 1, u == 0
		if v >= 10 {
			odd = odd && tu == 1
			even = even && tu == 0
		}
		if v >= 100 {
			odd = odd && hh == 1
			even = even && hh == 0
		}
		if odd {
			lexTail[0]++
		}
		if even {
			lexTail[1]++
		}
		if un[i] == te[i] {
			lexTail[2]++
		}
		if v >= 100 && (hu[i] == te[i] || te[i] == un[i] || hu[i] == un[i]) {
			lexTail[3]++
		}
		if v%25 == 0 {
			lexTail[4]++
		}
		if v%12 == 0 {
			lexTail[5]++
		}
	}
	for i := range lexTail {
		lexTail[i] *= invL
	}
	parts = append(parts, lex18, lexTail, hellinger(cdl, 0.25))
	if L >= 4 {
		dl2 := make([]int, L-1)
		dl4 := make([]int, L-3)
		for i := range dl2 {
			dl2[i] = dl[i]*3 + dl[i+1]
		}
		for i := range dl4 {
			dl4[i] = ((dl[i]*3+dl[i+1])*3+dl[i+2])*3 + dl[i+3]
		}
		parts = append(parts, hellinger(counts(dl2, 9), 0.20), hellinger(cntDL3, 0.12), hellinger(counts(dl4, 81), 0.06))
	} else {
		parts = append(parts, zeros(117))
	}
	if L >= 3 {
		h1 := make([]int, L-1)
		h2 := make([]int, L-2)
		for i := range h1 {
			h1[i] = hu[i]*4 + hu[i+1]
		}
		for i := range h2 {
			h2[i] = hu[i]*4 + hu[i+2]
		}
		parts = append(parts, hellinger(counts(h1, 16), 0.15), hellinger(counts(h2, 16), 0.15), hellinger(cntHU3, 0.08))
	} else {
		parts = append(parts, zeros(96))
	}
	if nGE >= 5 {
		du := make([]int, nGE)
		for i := range du {
			du[i] = teGE[i]*10 + unGE[i]
		}
		parts = append(parts, hellinger(counts(du, 100), 0.08))
	} else {
		v := make([]float64, 100)
		for i := range v {
			v[i] = 0.1
		}
		parts = append(parts, v)
	}
	if L >= 4 {
		m23 := make([]int, L-2)
		m24 := make([]int, L-3)
		dsd := make([]int, L-1)
		for i := range m23 {
			m23[i] = (m2[i]*2+m2[i+1])*2 + m2[i+2]
		}
		for i := range m24 {
			m24[i] = ((m2[i]*2+m2[i+1])*2+m2[i+2])*2 + m2[i+3]
		}
		for i := range dsd {
			dsd[i] = maxInt(0, minInt(23, ds[i+1]-ds[i]+12))
		}
		r3a := make([]int, L-1)
		r3b := make([]int, L-1)
		r4a := make([]int, L-1)
		r4b := make([]int, L-1)
		for i := 0; i < L-1; i++ {
			r3a[i] = arr[i] % 3
			r3b[i] = arr[i+1] % 3
			r4a[i] = arr[i] & 3
			r4b[i] = arr[i+1] & 3
		}
		parts = append(parts, hellinger(counts(m23, 8), 0.20), hellinger(counts(m24, 16), 0.15), indepRes2(r3a, r3b, 3, 3), indepRes2(r4a, r4b, 4, 4)[:15], hellinger(counts(dsd, 24), 0.15))
	} else {
		parts = append(parts, zeros(72))
	}
	var out []float64
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func sortedMapCounts(m map[int]int) ([]int, []int) {
	keys := make([]int, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	vals := make([]int, len(keys))
	for i, k := range keys {
		vals[i] = m[k]
	}
	return keys, vals
}
func addCount(m map[int]int, k int) { m[k]++ }
func extractSparseSeqEvents(arr []int) ([]int, []float64) {
	L := len(arr)
	if L < 2 {
		return []int{}, []float64{}
	}
	z0 := make([]int, L)
	b32 := make([]int, L)
	for i, v := range arr {
		z0[i] = v - 1
		b32[i] = z0[i] * 32 / Dimension
	}
	g1 := make(map[int]int)
	for i := 0; i < L-1; i++ {
		addCount(g1, z0[i]*Dimension+z0[i+1])
		addCount(g1, 126025+b32[i]*Dimension+z0[i+1])
		addCount(g1, 137385+z0[i]*32+b32[i+1])
	}
	if L < 4 {
		u, c := sortedMapCounts(g1)
		v := make([]float64, len(c))
		for i := range c {
			v[i] = float64(c[i]) / float64(L-1)
		}
		return u, v
	}
	t := tables()
	b16 := make([]int, L)
	b8 := make([]int, L)
	un := make([]int, L)
	te := make([]int, L)
	dl := make([]int, L)
	for i := range arr {
		z := z0[i]
		b16[i] = z * 16 / Dimension
		b8[i] = z * 8 / Dimension
		un[i] = t.unit[z]
		te[i] = t.ten[z]
		dl[i] = t.dlen[z]
	}
	for i := 0; i < L-1; i++ {
		d1 := arr[i+1] - arr[i]
		addCount(g1, 171465+b32[i]*32+b32[i+1])
		addCount(g1, 173769+d1+354)
		addCount(g1, 175187+b32[i]*28+t.stepLUT[d1+354])
		addCount(g1, 177595+(te[i]*10+un[i])*10+te[i+1])
	}
	g2 := make(map[int]int)
	for i := 0; i < L-2; i++ {
		d2 := arr[i+2] - arr[i]
		addCount(g2, 148745+b32[i]*Dimension+z0[i+2])
		addCount(g2, 160105+z0[i]*32+b32[i+2])
		addCount(g2, 172489+b32[i]*32+b32[i+2])
		addCount(g2, 174478+d2+354)
		addCount(g2, 176083+(b8[i]*8+b8[i+1])*8+b8[i+2])
		addCount(g2, 176595+(un[i]*10+un[i+1])*10+un[i+2])
		addCount(g2, 178595+(dl[i]*3+dl[i+1])*3+dl[i+2])
	}
	g3 := make(map[int]int)
	for i := 0; i < L-3; i++ {
		addCount(g3, 173513+b16[i]*16+b16[i+3])
	}
	u1, c1 := sortedMapCounts(g1)
	u2, c2 := sortedMapCounts(g2)
	u3, c3 := sortedMapCounts(g3)
	u := append(append(append([]int{}, u1...), u2...), u3...)
	v := make([]float64, 0, len(u))
	for _, x := range c1 {
		v = append(v, float64(x)/float64(L-1))
	}
	for _, x := range c2 {
		v = append(v, float64(x)/float64(L-2))
	}
	for _, x := range c3 {
		v = append(v, float64(x)/float64(L-3))
	}
	order := make([]int, len(u))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(i, j int) bool { return u[order[i]] < u[order[j]] })
	sortedU, sortedV := make([]int, len(u)), make([]float64, len(v))
	for i, j := range order {
		sortedU[i], sortedV[i] = u[j], v[j]
	}
	return sortedU, sortedV
}

func precomputeCDFMarg99(arr []int) []float64 {
	t := tables()
	L := len(arr)
	out := make([]float64, 0, 99)
	for _, tau := range []float64{16, 64, 1e9} {
		w := make([]float64, L)
		sw := 0.0
		for i := range w {
			w[i] = math.Exp(-float64(i) / tau)
			sw += w[i]
		}
		for j := 0; j < 29; j++ {
			v := 0.0
			for i, value := range arr {
				v += w[i] / sw * t.margBasis.at(value-1, j)
			}
			out = append(out, v)
		}
	}
	J := L - 1
	for _, tau := range []float64{16, 64, 1e9} {
		w := make([]float64, J)
		sw := 0.0
		for i := range w {
			w[i] = math.Exp(-float64(i) / tau)
			sw += w[i]
		}
		acc := make([]float64, 4)
		for i := 0; i < J; i++ {
			d := math.Abs(float64(arr[i+1]-arr[i])) / 355
			p := d
			for j := 0; j < 4; j++ {
				acc[j] += w[i] / sw * p
				p *= d
			}
		}
		out = append(out, acc...)
	}
	return out
}

func periodogram16(z []float64) []float64 {
	pwr := make([]float64, 16)
	for m := 0; m < 16; m++ {
		re, im := 0.0, 0.0
		coef := 2 * math.Pi * float64(m+1) / 34
		for i, v := range z {
			ang := coef * float64(i)
			re += v * math.Cos(ang)
			im += v * math.Sin(ang)
		}
		pwr[m] = re*re + im*im
	}
	den := sum(pwr) + 1e-9
	for i := range pwr {
		pwr[i] /= den
	}
	return pwr
}

func extractModelFree(arr []int) ([]float64, []float64, []float64, []int, []float64) {
	t := tables()
	af := make([]float64, len(arr))
	z0 := make([]int, len(arr))
	for i, v := range arr {
		af[i] = float64(v)
		z0[i] = v - 1
	}
	L := len(arr)
	cntI := counts(z0, Dimension)
	cnt := make([]float64, Dimension)
	ent := 0.0
	uniq := 0
	for i, c := range cntI {
		cnt[i] = float64(c)
		if c > 0 {
			p := float64(c) / float64(L)
			ent -= p * math.Log(p)
			uniq++
		}
	}
	ent /= math.Log(Dimension)
	b16 := make([]int, L)
	hmod := make([]int, L)
	hten := make([]int, L)
	hhund := make([]int, L)
	for i, v := range arr {
		b16[i] = minInt(z0[i]*16/Dimension, 15)
		hmod[i] = v % 10
		hten[i] = (v / 10) % 10
		hhund[i] = v / 100
	}
	sqrtHist := func(c []int, n int, add, den float64) []float64 {
		out := make([]float64, n)
		for i, v := range c {
			out[i] = math.Sqrt((float64(v) + add) / den)
		}
		return out
	}
	h16 := sqrtHist(counts(b16, 16), 16, 0.10, float64(L)+1.6)
	hmod10 := sqrtHist(counts(hmod, 10), 10, 0.10, float64(L)+1)
	htens := sqrtHist(counts(hten, 10), 10, 0.10, float64(L)+1)
	hh := sqrtHist(counts(hhund, 4), 4, 0.10, float64(L)+0.4)
	segH := make([][]float64, 4)
	segMeans := make([]float64, 4)
	segStds := make([]float64, 4)
	for s := 0; s < 4; s++ {
		lo := s * L / 4
		hi := (s + 1) * L / 4
		if s == 3 {
			hi = L
		}
		sub := z0[lo:hi]
		if len(sub) > 0 {
			bb := make([]int, len(sub))
			for i, v := range sub {
				bb[i] = minInt(v*16/Dimension, 15)
			}
			segH[s] = sqrtHist(counts(bb, 16), 16, 0.10, float64(len(sub))+1.6)
			f := make([]float64, len(sub))
			for i, v := range sub {
				f[i] = float64(v)
			}
			segMeans[s] = mean(f) / Dimension
			segStds[s] = std(f) / Dimension
		} else {
			segH[s] = make([]float64, 16)
			for i := range segH[s] {
				segH[s][i] = 0.25
			}
			segMeans[s] = 0.5
			segStds[s] = 0.28
		}
	}
	diffs := make([]float64, maxInt(0, L-1))
	adiffs := make([]float64, len(diffs))
	signs := make([]float64, 3)
	for i := range diffs {
		diffs[i] = af[i+1] - af[i]
		adiffs[i] = math.Abs(diffs[i])
		if diffs[i] < 0 {
			signs[0]++
		} else if diffs[i] == 0 {
			signs[1]++
		} else {
			signs[2]++
		}
	}
	nstep := maxInt(len(diffs), 1)
	for i := range signs {
		signs[i] /= float64(nstep)
	}
	dq := zeros(6)
	if len(adiffs) > 0 {
		scaled := make([]float64, len(adiffs))
		for i := range scaled {
			scaled[i] = adiffs[i] / Dimension
		}
		dq = quantileLinear(scaled, []float64{0.1, 0.25, 0.5, 0.75, 0.9, 0.98})
	}
	small := make([]float64, 7)
	for i := range adiffs {
		for j, k := range []int{1, 2, 3, 5, 10, 20, 50} {
			if adiffs[i] <= float64(k) {
				small[j]++
			}
		}
	}
	for i := range small {
		small[i] /= float64(len(adiffs))
	}
	b8 := make([]int, L)
	m10 := make([]int, L)
	markov := make([]float64, 64)
	modtr := make([]float64, 100)
	for i, v := range arr {
		b8[i] = minInt(z0[i]*8/Dimension, 7)
		m10[i] = v % 10
	}
	for i := 0; i < L-1; i++ {
		markov[b8[i]*8+b8[i+1]]++
		modtr[m10[i]*10+m10[i+1]]++
	}
	for i := range markov {
		markov[i] = math.Sqrt((markov[i] + 0.1) / (float64(nstep) + 6.4))
	}
	for i := range modtr {
		modtr[i] = math.Sqrt((modtr[i] + 0.05) / (float64(nstep) + 5))
	}
	zc := make([]float64, L)
	ma := mean(af)
	for i := range zc {
		zc[i] = af[i] - ma
	}
	den := dot(zc, zc) + 1e-9
	acf := make([]float64, 8)
	for lag := 1; lag <= 8; lag++ {
		if L > lag {
			acf[lag-1] = dot(zc[:L-lag], zc[lag:]) / den
		}
	}
	seen := make(map[int]int)
	repLags := make([]int, 0)
	firstDup := 1.0
	found := false
	for i, v := range arr {
		if p, ok := seen[v]; ok {
			if !found {
				firstDup = float64(i) / float64(L)
				found = true
			}
			repLags = append(repLags, i-p)
		}
		seen[v] = i
	}
	nuniq := len(seen)
	expected := Dimension * (1 - math.Pow((Dimension-1.0)/Dimension, float64(L)))
	coupon := (float64(nuniq) - expected) / math.Max(math.Sqrt(float64(L)), 1)
	lagHist := make([]float64, 11)
	edges := []int{1, 2, 4, 8, 16, 32, 64, 128, 256, 400}
	for _, lg := range repLags {
		bi := 0
		for _, e := range edges {
			if lg >= e {
				bi++
			} else {
				break
			}
		}
		lagHist[bi]++
	}
	if len(repLags) > 0 {
		for i := range lagHist {
			lagHist[i] /= float64(len(repLags))
		}
	}
	ugrid := make([]float64, 19)
	for i := range ugrid {
		ugrid[i] = 0.05 * float64(i+1)
	}
	unorm := make([]float64, L)
	for i, v := range af {
		unorm[i] = (v - 0.5) / Dimension
	}
	emp := quantileLinear(unorm, ugrid)
	for i := range emp {
		emp[i] -= ugrid[i]
	}
	zscaled := make([]float64, L)
	for i := range zscaled {
		zscaled[i] = zc[i] / Dimension
	}
	spec := periodogram16(zscaled)
	turn := 0.5
	if len(diffs) >= 2 {
		b := make([]bool, len(diffs)-1)
		for i := range b {
			b[i] = diffs[i]*diffs[i+1] < 0
		}
		turn = boolMean(b)
	}
	scalars := []float64{math.Log(float64(L) / 200), float64(L) / 400, float64(nuniq) / float64(L), coupon, ent, firstDup, float64(len(repLags)) / float64(L), turn}
	fh := appendVec(nil, h16, hmod10, htens, hh, segH[0], segH[1], segMeans, segStds, signs, dq, small, markov, acf, scalars, lagHist, emp, spec)
	order := distinctOrder(arr)
	m := len(order)
	orderF := make([]float64, m)
	for i, v := range order {
		orderF[i] = float64(v)
	}
	fpl := make([]float64, Dimension+28)
	for i, v := range order {
		fpl[v] = 1 - float64(i)/float64(maxInt(m, 1)) - 0.5*float64(m)/Dimension
	}
	unobs := float64(Dimension-m) / Dimension
	vals := []float64{float64(m) / Dimension, unobs, math.Log((float64(m) + 1) / 200), mean(orderF)/Dimension - 0.5, std(orderF) / Dimension, orderF[0]/Dimension - 0.5, orderF[m-1]/Dimension - 0.5, mean(orderF[:minInt(10, m)])/Dimension - 0.5, mean(orderF[:minInt(30, m)])/Dimension - 0.5, mean(orderF[maxInt(0, m-30):])/Dimension - 0.5, 0, 0, 0, 0, 0, t.hCum[m-1] / 6.5}
	if m >= 3 {
		pos := make([]float64, m)
		for i := range pos {
			pos[i] = float64(i)
		}
		vals[10] = corrcoef1d(pos, orderF)
	}
	if m >= 2 {
		absd := make([]float64, m-1)
		inc, dec, le5 := 0.0, 0.0, 0.0
		for i := 0; i < m-1; i++ {
			d := order[i+1] - order[i]
			absd[i] = math.Abs(float64(d))
			if d == 1 {
				inc++
			}
			if d == -1 {
				dec++
			}
			if absInt(d) <= 5 {
				le5++
			}
		}
		vals[11] = mean(absd) / Dimension
		vals[12] = inc / float64(m-1)
		vals[13] = dec / float64(m-1)
		vals[14] = le5 / float64(m-1)
	}
	copy(fpl[Dimension:Dimension+16], vals)
	for q := 0; q < 12; q++ {
		lo := q * m / 12
		hi := (q + 1) * m / 12
		if q == 11 {
			hi = m
		}
		if hi > lo {
			fpl[Dimension+16+q] = mean(orderF[lo:hi])/Dimension - 0.5
		}
	}
	b32 := make([]int, L)
	tr32 := make([]float64, 1024)
	tr16 := make([]float64, 256)
	for i := range arr {
		b32[i] = minInt(z0[i]*32/Dimension, 31)
	}
	for i := 0; i < L-1; i++ {
		tr32[b32[i]*32+b32[i+1]]++
	}
	for i := range tr32 {
		tr32[i] = math.Sqrt((tr32[i] + 0.02) / (float64(nstep) + 1024*0.02))
	}
	if L >= 3 {
		for i := 0; i < L-2; i++ {
			tr16[b16[i]*16+b16[i+2]]++
		}
	}
	for i := range tr16 {
		tr16[i] = math.Sqrt((tr16[i] + 0.05) / (float64(maxInt(L-2, 1)) + 256*0.05))
	}
	tr32s := make([]float64, 0, 256)
	for i := 0; i < len(tr32); i += 4 {
		tr32s = append(tr32s, tr32[i])
	}
	tr16s := make([]float64, 0, 128)
	for i := 0; i < len(tr16); i += 2 {
		tr16s = append(tr16s, tr16[i])
	}
	hfreq := sqrtHist(cntI, Dimension, 0.1, float64(L)+35.5)
	hsel := make([]float64, 0, 23)
	for i := 0; i < Dimension; i += 16 {
		hsel = append(hsel, hfreq[i])
	}
	fdyn := appendVec(nil, tr32s, tr16s, modtr, segH[2], segH[3], hsel)
	ci, cv := extractSparseSeqEvents(arr)
	return fh, fpl, fdyn, ci, cv
}

func extractFreqAndRepLag(arr []int) []float64 {
	L := len(arr)
	z0 := make([]int, L)
	for i, v := range arr {
		z0[i] = v - 1
	}
	ca := counts(z0, Dimension)
	hAll := make([]float64, Dimension)
	for i, v := range ca {
		hAll[i] = math.Sqrt((float64(v) + 0.1) / (float64(L) + 0.1*Dimension))
	}
	half := L / 2
	c1 := counts(z0[:half], Dimension)
	c2 := counts(z0[half:], Dimension)
	h1 := make([]float64, Dimension)
	h2 := make([]float64, Dimension)
	for i := 0; i < Dimension; i++ {
		h1[i] = math.Sqrt((float64(c1[i]) + 0.05) / (float64(maxInt(half, 1)) + 0.05*Dimension))
		h2[i] = math.Sqrt((float64(c2[i]) + 0.05) / (float64(maxInt(L-half, 1)) + 0.05*Dimension))
	}
	delta := make([]float64, Dimension)
	for i := range delta {
		delta[i] = h1[i] - h2[i]
	}
	driftL2 := norm(delta)
	driftCos := dot(h1, h2) / (norm(h1)*norm(h2) + 1e-12)
	mult := make([]float64, 7)
	for _, v := range ca {
		if v < 6 {
			mult[v]++
		} else {
			mult[6]++
		}
	}
	for i := range mult {
		mult[i] /= Dimension
	}
	last := make(map[int]int)
	lags := make([]int, 0)
	imm := 0
	for i, v := range arr {
		if p, ok := last[v]; ok {
			lag := i - p
			lags = append(lags, lag)
			if lag <= 3 {
				imm++
			}
		}
		last[v] = i
	}
	repRate := float64(len(lags)) / float64(maxInt(L, 1))
	meanLag := 1.0
	qlag := []float64{1, 1, 1, 1, 1}
	if len(lags) > 0 {
		lf := make([]float64, len(lags))
		s := 0.0
		for i, v := range lags {
			lf[i] = float64(v) / float64(L)
			s += float64(v)
		}
		meanLag = s / float64(len(lags)) / float64(L)
		qlag = quantileLinear(lf, []float64{0.1, 0.25, 0.5, 0.75, 0.9})
	}
	return appendVec(nil, hAll, mult, []float64{driftL2, driftCos, repRate, float64(imm) / float64(maxInt(L, 1)), meanLag}, qlag)
}

func extractGeometryFast(arr []int) []float64 {
	t := tables()
	n := len(arr)
	af := make([]float64, n)
	u := make([]float64, n)
	x := make([]float64, n)
	z0 := make([]int, n)
	for i, v := range arr {
		af[i] = float64(v)
		u[i] = (af[i] - 0.5) / 355
		x[i] = 2*u[i] - 1
		z0[i] = v - 1
	}
	cntI := counts(z0, Dimension)
	cnt := make([]float64, Dimension)
	cum := make([]float64, Dimension)
	avgRank := make([]float64, Dimension)
	run := 0.0
	for i, v := range cntI {
		cnt[i] = float64(v)
		run += cnt[i]
		cum[i] = run
		avgRank[i] = cum[i] - cnt[i] + 0.5*(cnt[i]+1)
	}
	r := make([]float64, n)
	rx := make([]float64, n)
	for i, v := range z0 {
		r[i] = (avgRank[v] - 0.5) / float64(n)
		rx[i] = 2*r[i] - 1
	}
	feats := make([]float64, 0, 510)
	leg := legPolyMatrix(x, 16)
	for j := 0; j < 16; j++ {
		s := 0.0
		for i := 0; i < n; i++ {
			s += leg.at(i, j)
		}
		feats = append(feats, s/float64(n))
	}
	for _, k := range []int{1, 2, 3, 4, 6, 8, 12, 16, 24, 32} {
		sc, ss := 0.0, 0.0
		for _, v := range u {
			ang := 2 * math.Pi * float64(k) * v
			sc += math.Cos(ang)
			ss += math.Sin(ang)
		}
		feats = append(feats, sc/float64(n), ss/float64(n))
	}
	qs := make([]float64, 19)
	for i := range qs {
		qs[i] = 0.05 * float64(i+1)
	}
	uq := quantileLinear(u, qs)
	for i := range uq {
		feats = append(feats, uq[i]-qs[i])
	}
	mu, mstd := mean(u), std(u)
	feats = append(feats, mu, mstd, uq[14]-uq[4], uq[17]-uq[1])
	for _, fn := range []func(float64) bool{func(v float64) bool { return v < 0.05 }, func(v float64) bool { return v > 0.95 }, func(v float64) bool { return v > 0.45 && v < 0.55 }} {
		c := 0
		for _, v := range u {
			if fn(v) {
				c++
			}
		}
		feats = append(feats, float64(c)/float64(n))
	}
	feats = append(feats, math.Log(float64(n)/200))
	meanAF, stdAF := mean(af), std(af)
	z := make([]float64, n)
	rz := make([]float64, n)
	mr, sr := mean(r), std(r)
	for i := 0; i < n; i++ {
		z[i] = (af[i] - meanAF) / (stdAF + 1e-9)
		rz[i] = (r[i] - mr) / (sr + 1e-9)
	}
	for _, lag := range []int{1, 2, 3, 4, 5, 6, 8, 10, 12, 16, 24, 32} {
		if n > lag {
			nn := float64(n - lag)
			vals := make([]float64, 13)
			for i := 0; i < n-lag; i++ {
				lv, rv := x[i], x[i+lag]
				rlv, rrv := rx[i], rx[i+lag]
				dv := u[i+lag] - u[i]
				vals[0] += z[i] * z[i+lag] / nn
				vals[1] += rz[i] * rz[i+lag] / nn
				vals[2] += lv * rv
				vals[3] += lv * lv * rv
				vals[4] += lv * rv * rv
				vals[5] += lv * lv * rv * rv
				vals[6] += math.Abs(dv)
				vals[7] += dv * dv
				vals[8] += dv * dv * dv
				if dv > 0 {
					vals[9]++
				} else if dv < 0 {
					vals[9]--
				}
				if math.Abs(dv) < 0.02 {
					vals[10]++
				}
				if math.Abs(dv) < 0.10 {
					vals[11]++
				}
				vals[12] += rlv * rrv
			}
			for i := 2; i < 13; i++ {
				vals[i] /= nn
			}
			feats = append(feats, vals...)
		} else {
			feats = append(feats, make([]float64, 13)...)
		}
	}
	for _, a := range [][]float64{x, rx} {
		for _, lag := range []int{1, 2} {
			if n > lag {
				vals := make([]float64, 9)
				nn := float64(n - lag)
				for i := 0; i < n-lag; i++ {
					lv, rv := a[i], a[i+lag]
					dv := rv - lv
					vals[0] += lv * rv
					vals[1] += lv * lv * rv
					vals[2] += lv * rv * rv
					vals[3] += lv * lv * rv * rv
					vals[4] += math.Abs(dv)
					vals[5] += dv * dv
					vals[6] += dv * dv * dv
					if dv > 0 {
						vals[7]++
					} else if dv < 0 {
						vals[7]--
					}
					if math.Abs(dv) < 0.1 {
						vals[8]++
					}
				}
				for i := range vals {
					vals[i] /= nn
				}
				feats = append(feats, vals...)
			} else {
				feats = append(feats, make([]float64, 9)...)
			}
		}
		for _, blk := range splitFloatChunks(a, 4) {
			if len(blk) >= 2 {
				df := make([]float64, len(blk)-1)
				for i := range df {
					df[i] = blk[i+1] - blk[i]
				}
				absdf := make([]float64, len(df))
				pos := make([]bool, len(df))
				for i, v := range df {
					absdf[i] = math.Abs(v)
					pos[i] = v > 0
				}
				feats = append(feats, mean(blk), std(blk), mean(absdf), boolMean(pos))
			} else {
				feats = append(feats, 0, 0, 0, 0)
			}
		}
		trans := make([]float64, 16)
		for i := 0; i < n-1; i++ {
			b0 := maxInt(0, minInt(3, int(math.Floor((a[i]+1)*2))))
			b1 := maxInt(0, minInt(3, int(math.Floor((a[i+1]+1)*2))))
			trans[b0*4+b1]++
		}
		for i := range trans {
			trans[i] /= float64(maxInt(n-1, 1))
		}
		feats = append(feats, trans...)
	}
	if n >= 4 {
		c3 := make([]int, 27)
		tie3 := 0
		for i := 0; i < n-2; i++ {
			vv := []int{arr[i], arr[i+1], arr[i+2]}
			if vv[0] == vv[1] || vv[1] == vv[2] || vv[0] == vv[2] {
				tie3++
			}
			p := []int{0, 1, 2}
			sort.SliceStable(p, func(a, b int) bool { return vv[p[a]] < vv[p[b]] })
			c3[p[0]*9+p[1]*3+p[2]]++
		}
		for _, p := range t.perms3 {
			feats = append(feats, float64(c3[p[0]*9+p[1]*3+p[2]])/float64(n-2))
		}
		feats = append(feats, float64(tie3)/float64(n-2))
		c4 := make([]int, 256)
		tie4 := 0
		for i := 0; i < n-3; i++ {
			vv := []int{arr[i], arr[i+1], arr[i+2], arr[i+3]}
			tie := false
			for a := 0; a < 4; a++ {
				for b := a + 1; b < 4; b++ {
					if vv[a] == vv[b] {
						tie = true
					}
				}
			}
			if tie {
				tie4++
			}
			p := []int{0, 1, 2, 3}
			sort.SliceStable(p, func(a, b int) bool { return vv[p[a]] < vv[p[b]] })
			c4[p[0]*64+p[1]*16+p[2]*4+p[3]]++
		}
		for _, p := range t.perms4 {
			feats = append(feats, float64(c4[p[0]*64+p[1]*16+p[2]*4+p[3]])/float64(n-3))
		}
		feats = append(feats, float64(tie4)/float64(n-3))
	} else {
		feats = append(feats, make([]float64, 32)...)
	}
	for g := 0; g < 2; g++ {
		dig := make([]int, n)
		for i, v := range arr {
			if g == 0 {
				dig[i] = v % 10
			} else {
				dig[i] = (v / 10) % 10
			}
		}
		for _, lag := range []int{1, 2, 4, 8} {
			if n > lag {
				h := make([]float64, 10)
				for i := 0; i < n-lag; i++ {
					md := ((dig[i+lag]-dig[i])%10 + 10) % 10
					h[md]++
				}
				for i := range h {
					h[i] /= float64(n - lag)
				}
				feats = append(feats, h...)
			} else {
				for i := 0; i < 10; i++ {
					feats = append(feats, 0.1)
				}
			}
		}
	}
	if n >= 3 {
		dz := make([]float64, n-1)
		for i := range dz {
			dz[i] = z[i+1] - z[i]
		}
		vals := make([]float64, 5)
		for i := 0; i < n-2; i++ {
			vals[0] += dz[i] * dz[i+1]
			vals[1] += math.Abs(dz[i]) - math.Abs(dz[i+1])
			s0, s1 := math.Copysign(1, dz[i]), math.Copysign(1, dz[i+1])
			if dz[i] == 0 {
				s0 = 0
			}
			if dz[i+1] == 0 {
				s1 = 0
			}
			if s0 != s1 {
				vals[2]++
			}
			vals[3] += math.Abs(dz[i+1] + dz[i])
			vals[4] += math.Abs(dz[i+1] - dz[i])
		}
		for i := range vals {
			vals[i] /= float64(n - 2)
		}
		feats = append(feats, vals...)
	} else {
		feats = append(feats, make([]float64, 5)...)
	}
	return feats
}

func extractMarkov1497(arr []int) []float64 {
	rh := func(vals []int, sz int) []float64 { c := counts(vals, sz); return hellinger(c, 0.5) }
	z0 := make([]int, len(arr))
	m10 := make([]int, len(arr))
	bins := make([]int, len(arr))
	for i, v := range arr {
		z0[i] = v - 1
		m10[i] = v % 10
		bins[i] = (v - 1) * 16 / 355
	}
	out := rh(z0, 355)
	for _, ch := range splitChunks(arr, 4) {
		b := make([]int, len(ch))
		for i, v := range ch {
			b[i] = (v - 1) * 16 / 355
		}
		out = append(out, rh(b, 16)...)
	}
	out = append(out, rh(m10, 10)...)
	for _, lag := range []int{1, 2, 4} {
		if len(arr) > lag {
			bb := make([]int, len(arr)-lag)
			dd := make([]int, len(arr)-lag)
			for i := range bb {
				bb[i] = 16*bins[i] + bins[i+lag]
				dd[i] = 10*m10[i] + m10[i+lag]
			}
			out = append(out, rh(bb, 256)...)
			out = append(out, rh(dd, 100)...)
		} else {
			b := make([]float64, 256)
			for i := range b {
				b[i] = 1.0 / 16
			}
			d := make([]float64, 100)
			for i := range d {
				d[i] = 0.1
			}
			out = append(out, b...)
			out = append(out, d...)
		}
	}
	return out
}
func extractChunk1065(arr []int) []float64 {
	hs := make([][]float64, 3)
	for i, ch := range splitChunks(arr, 3) {
		c := counts(func() []int {
			o := make([]int, len(ch))
			for j, v := range ch {
				o[j] = v - 1
			}
			return o
		}(), 355)
		hs[i] = hellinger(c, 0.5)
	}
	out := make([]float64, 0, 1065)
	for i := 0; i < 355; i++ {
		out = append(out, (hs[0][i]+hs[1][i]+hs[2][i])/math.Sqrt(3))
	}
	for i := 0; i < 355; i++ {
		out = append(out, (hs[0][i]-hs[2][i])/math.Sqrt(2))
	}
	for i := 0; i < 355; i++ {
		out = append(out, (hs[0][i]-2*hs[1][i]+hs[2][i])/math.Sqrt(6))
	}
	return out
}

func fastFullResidual(order []int, hazard []float64) []float64 {
	n := len(order)
	chosen := make([]float64, n)
	total := make([]float64, n)
	sumH := sum(hazard)
	run := 0.0
	for i, o := range order {
		total[i] = math.Max(sumH-run, 1e-12)
		chosen[i] = hazard[o]
		run += chosen[i]
	}
	msteps := make([]int, Dimension)
	for i := range msteps {
		msteps[i] = n
	}
	for i, o := range order {
		msteps[o] = i + 1
	}
	out := make([]float64, 0, 3*Dimension)
	for _, tau := range []float64{16, 64, 1e10} {
		w := make([]float64, n)
		for i := range w {
			w[i] = math.Exp(-float64(i) / tau)
		}
		A := make([]float64, n+1)
		B := make([]float64, n+1)
		C := make([]float64, n+1)
		for i := 0; i < n; i++ {
			A[i+1] = A[i] + w[i]/total[i]
			w2 := w[i] * w[i]
			B[i+1] = B[i] + w2/total[i]
			C[i+1] = C[i] + w2/(total[i]*total[i])
		}
		v := make([]float64, Dimension)
		for j, h := range hazard {
			ms := msteps[j]
			v[j] = -h * A[ms]
			vr := math.Max(h*B[ms]-h*h*C[ms], 0)
			v[j] /= math.Sqrt(vr + 0.1)
		}
		for i, o := range order {
			v[o] += w[i] / math.Sqrt(math.Max(hazard[o]*B[i+1]-hazard[o]*hazard[o]*C[i+1], 0)+0.1)
		}
		out = append(out, v...)
	}
	return out
}

func fastExtractCDF225(order []int, marg99 []float64, hazard []float64) []float64 {
	t := tables()
	n := len(order)
	prev := make([]int, n)
	for i := range prev {
		if i == 0 {
			prev[i] = 177
		} else {
			prev[i] = order[i-1]
		}
	}
	chosen := make([]float64, n)
	total := make([]float64, n)
	run, sumH := 0.0, sum(hazard)
	for i, o := range order {
		chosen[i] = hazard[o]
		total[i] = math.Max(sumH-run, 1e-9)
		run += chosen[i]
	}
	wbSum := make([]float64, 32)
	wb2Sum := make([]float64, 32)
	for j, h := range hazard {
		for k := 0; k < 32; k++ {
			b := t.resBasis.at(j, k)
			wbSum[k] += h * b
			wb2Sum[k] += h * b * b
		}
	}
	already := make([]float64, 32)
	already2 := make([]float64, 32)
	expect := newMatrix(n, 32)
	vari := newMatrix(n, 32)
	resid := newMatrix(n, 32)
	for i, o := range order {
		for k := 0; k < 32; k++ {
			e := (wbSum[k] - already[k]) / total[i]
			v := math.Max((wb2Sum[k]-already2[k])/total[i]-e*e, 0)
			expect.set(i, k, e)
			vari.set(i, k, v)
			b := t.resBasis.at(o, k)
			resid.set(i, k, b-e)
			already[k] += hazard[o] * b
			already2[k] += hazard[o] * b * b
		}
	}
	resParts := make([]float64, 0, 96)
	for _, tau := range []float64{16, 64, 1e10} {
		v := make([]float64, 32)
		den := make([]float64, 32)
		for i := 0; i < n; i++ {
			w := math.Exp(-float64(i) / tau)
			for k := 0; k < 32; k++ {
				v[k] += w * resid.at(i, k)
				den[k] += w * w * vari.at(i, k)
			}
		}
		for k := 0; k < 32; k++ {
			v[k] /= math.Sqrt(den[k] + 0.1)
		}
		resParts = append(resParts, v...)
	}
	rank := make([]int, Dimension)
	for i := range rank {
		rank[i] = n
	}
	for i, o := range order {
		rank[o] = i
	}
	prob := newMatrix(n, Dimension)
	for i := 0; i < n; i++ {
		s := 0.0
		for j := 0; j < Dimension; j++ {
			if i <= rank[j] {
				v := hazard[j] / total[i]
				prob.set(i, j, v)
				s += v
			}
		}
		if s != 0 {
			for j := 0; j < Dimension; j++ {
				prob.a[i*Dimension+j] /= s
			}
		}
	}
	uppers := make([][]float64, 5)
	selMass := make([][]float64, 5)
	for i := range uppers {
		uppers[i] = make([]float64, n)
		selMass[i] = make([]float64, n)
	}
	for pidx := 0; pidx < 3; pidx++ {
		p := t.cdfPerms[pidx]
		inv := t.invCDFPerms[pidx]
		for i, o := range order {
			six := inv[o]
			cumu, mass := 0.0, 0.0
			for k := 0; k <= six; k++ {
				v := prob.at(i, p[k])
				cumu += v
				if k == six {
					mass = v
				}
			}
			uppers[pidx][i] = cumu
			selMass[pidx][i] = mass
		}
	}
	for i, o := range order {
		pv := prev[i]
		js := t.invJumpOrder[pv*Dimension+o]
		cumu, mass := 0.0, 0.0
		for k := 0; k <= js; k++ {
			v := prob.at(i, t.jumpOrder[pv*Dimension+k])
			cumu += v
			if k == js {
				mass = v
			}
		}
		uppers[3][i] = cumu
		selMass[3][i] = mass
	}
	hp := stableSortIndices(hazard)
	ih := inversePerm(hp)
	for i, o := range order {
		six := ih[o]
		cumu, mass := 0.0, 0.0
		for k := 0; k <= six; k++ {
			v := prob.at(i, hp[k])
			cumu += v
			if k == six {
				mass = v
			}
		}
		uppers[4][i] = cumu
		selMass[4][i] = mass
	}
	hi := newMatrix(n, 5)
	lo := newMatrix(n, 5)
	sm := newMatrix(n, 5)
	for i := 0; i < n; i++ {
		for j := 0; j < 5; j++ {
			u := uppers[j][i]
			s := selMass[j][i]
			hi.set(i, j, 2*u-1)
			lo.set(i, j, 2*(u-s)-1)
			sm.set(i, j, s)
		}
	}
	phi := make([]matrix, 8)
	plo := make([]matrix, 8)
	phi[0] = newMatrix(n, 5)
	plo[0] = newMatrix(n, 5)
	for i := range phi[0].a {
		phi[0].a[i] = 1
		plo[0].a[i] = 1
	}
	phi[1] = hi
	plo[1] = lo
	for k := 1; k <= 7; k++ {
		if k == 1 {
			continue
		}
		phi[k] = newMatrix(n, 5)
		plo[k] = newMatrix(n, 5)
		for i := 0; i < n; i++ {
			for j := 0; j < 5; j++ {
				phi[k].set(i, j, ((2*float64(k-1)+1)*hi.at(i, j)*phi[k-1].at(i, j)-float64(k-1)*phi[k-2].at(i, j))/float64(k))
				plo[k].set(i, j, ((2*float64(k-1)+1)*lo.at(i, j)*plo[k-1].at(i, j)-float64(k-1)*plo[k-2].at(i, j))/float64(k))
			}
		}
	}
	w16 := make([]float64, n)
	w2sum := 0.0
	for i := range w16 {
		w16[i] = math.Exp(-float64(i) / 16)
		w2sum += w16[i] * w16[i]
	}
	pit := make([]float64, 30)
	for deg := 1; deg <= 6; deg++ {
		denom := 2 * (2*float64(deg) + 1)
		coords := newMatrix(n, 5)
		for i := 0; i < n; i++ {
			for j := 0; j < 5; j++ {
				v := ((phi[deg+1].at(i, j) - phi[deg-1].at(i, j)) - (plo[deg+1].at(i, j) - plo[deg-1].at(i, j))) / denom / math.Max(sm.at(i, j), 1e-12)
				coords.set(i, j, v)
			}
		}
		for j := 0; j < 5; j++ {
			v := 0.0
			for k := 0; k < n; k++ {
				v += w16[k] * coords.at(k, j)
			}
			pit[j*6+deg-1] = v / math.Sqrt(w2sum/(2*float64(deg)+1)+0.1)
		}
	}
	return appendVec(nil, resParts, marg99, pit)
}

func extractWindowedCDFLexOrders(arr, orderFull []int, marg99Full, hazard []float64) ([]float64, []float64, [][]int) {
	if len(arr) <= 460 {
		return fastExtractCDF225(orderFull, marg99Full, hazard), fastFullResidual(orderFull, hazard), [][]int{orderFull}
	}
	nw := maxInt(2, int(math.Floor(float64(len(arr))/325+0.5)))
	chunks := splitChunks(arr, nw)
	cdfs := make([][]float64, 0, nw)
	lexs := make([][]float64, 0, nw)
	ords := make([][]int, 0, nw)
	for _, ch := range chunks {
		if len(ch) >= 50 {
			o := distinctOrder(ch)
			m := precomputeCDFMarg99(ch)
			cdfs = append(cdfs, fastExtractCDF225(o, m, hazard))
			lexs = append(lexs, fastFullResidual(o, hazard))
			ords = append(ords, o)
		}
	}
	if len(cdfs) == 0 {
		return fastExtractCDF225(orderFull, marg99Full, hazard), fastFullResidual(orderFull, hazard), [][]int{orderFull}
	}
	fc := make([]float64, len(cdfs[0]))
	fl := make([]float64, len(lexs[0]))
	for i := range cdfs {
		for j, v := range cdfs[i] {
			fc[j] += v / float64(len(cdfs))
		}
		for j, v := range lexs[i] {
			fl[j] += v / float64(len(lexs))
		}
	}
	return fc, fl, ords
}

type arState struct {
	z0                     []int
	lagB, occC             []uint8
	apLo, apHi, apR2, apC2 []int
}

func precomputeARState(arr []int) arState {
	t := tables()
	L := len(arr)
	st := arState{z0: make([]int, L), lagB: make([]uint8, L*Dimension), occC: make([]uint8, L*Dimension)}
	occ := make([]int, Dimension)
	last := make([]int, Dimension)
	for i := range last {
		last[i] = -10000
	}
	for i, v := range arr {
		z := v - 1
		st.z0[i] = z
		row := i * Dimension
		for c := 0; c < Dimension; c++ {
			lag := i - last[c]
			if lag < 0 {
				lag = 0
			}
			if lag > 51 {
				lag = 51
			}
			st.lagB[row+c] = t.lagBucket[lag]
			st.occC[row+c] = uint8(minInt(occ[c], 2))
			if c == z {
				last[c] = i
				occ[c]++
			}
		}
	}
	if L >= 3 {
		for i := 2; i < L; i++ {
			target := 2*st.z0[i-1] - st.z0[i-2]
			st.apLo = append(st.apLo, maxInt(0, minInt(355, target-2)))
			st.apHi = append(st.apHi, maxInt(0, minInt(355, target+3)))
			for d := -2; d <= 2; d++ {
				c := target + d
				if c >= 0 && c < 355 {
					st.apR2 = append(st.apR2, i)
					st.apC2 = append(st.apC2, c)
				}
			}
		}
	}
	return st
}
func logsumexp1d(v []float64) float64 {
	if len(v) == 0 {
		return math.Inf(-1)
	}
	m := v[0]
	for _, x := range v[1:] {
		if x > m {
			m = x
		}
	}
	if math.IsInf(m, 0) || math.IsNaN(m) {
		return m
	}
	s := 0.0
	for _, x := range v {
		s += math.Exp(x - m)
	}
	return m + math.Log(s)
}
func logsumexpAxis1(m matrix) []float64 {
	out := make([]float64, m.r)
	for i := 0; i < m.r; i++ {
		out[i] = logsumexp1d(m.a[i*m.c : (i+1)*m.c])
	}
	return out
}

func extractARFisherFromState(st arState, beta0, alpha0 []float64, mBase matrix) []float64 {
	t := tables()
	L := len(st.z0)
	ahi := alpha0[11:]
	lagW := [7]float64{0, ahi[0], ahi[1], ahi[2], ahi[3], ahi[4], ahi[5]}
	occW := [3]float64{0, ahi[6], ahi[6] + ahi[7]}
	aap := ahi[8]
	logits := newMatrix(L, Dimension)
	for i := 0; i < L; i++ {
		for c := 0; c < Dimension; c++ {
			v := lagW[st.lagB[i*Dimension+c]] + occW[st.occC[i*Dimension+c]]
			if i == 0 {
				v += beta0[c]
			} else {
				v += mBase.at(st.z0[i-1], c)
			}
			logits.set(i, c, v)
		}
	}
	if aap != 0 {
		for i, r := range st.apR2 {
			logits.a[r*Dimension+st.apC2[i]] += aap
		}
	}
	lse := logsumexpAxis1(logits)
	P := newMatrix(L, Dimension)
	pChosen := make([]float64, L)
	surprisal := make([]float64, L)
	stepEnt := make([]float64, L)
	for i := 0; i < L; i++ {
		ent := 0.0
		for c := 0; c < Dimension; c++ {
			p := math.Exp(logits.at(i, c) - lse[i])
			P.set(i, c, p)
			ent -= p * math.Log(math.Max(p, 1e-12))
		}
		pChosen[i] = P.at(i, st.z0[i])
		surprisal[i] = -math.Log(math.Max(pChosen[i], 1e-12))
		stepEnt[i] = ent
	}
	cpad := newMatrix(L, 356)
	for i := 0; i < L; i++ {
		for c := 0; c < Dimension; c++ {
			cpad.set(i, c+1, cpad.at(i, c)+P.at(i, c))
		}
	}
	rsum := func(row, lo, hi int) float64 {
		lo = maxInt(0, minInt(355, lo))
		hi = maxInt(0, minInt(355, hi))
		return math.Max(cpad.at(row, hi)-cpad.at(row, lo), 0)
	}
	obs := newMatrix(L, 20)
	exp := newMatrix(L, 20)
	vari := newMatrix(L, 20)
	if L > 1 {
		for row := 1; row < L; row++ {
			u := st.z0[row-1]
			v := st.z0[row]
			copy(obs.a[row*20:row*20+11], t.markovB[(u*Dimension+v)*11:(u*Dimension+v)*11+11])
			exp.set(row, 0, P.at(row, u))
			exp.set(row, 1, rsum(row, u-1, u)+rsum(row, u+1, u+2))
			exp.set(row, 2, rsum(row, u-2, u-1)+rsum(row, u+2, u+3))
			exp.set(row, 3, rsum(row, u-5, u-2)+rsum(row, u+3, u+6))
			exp.set(row, 4, rsum(row, u-12, u-5)+rsum(row, u+6, u+13))
			exp.set(row, 5, rsum(row, u-30, u-12)+rsum(row, u+13, u+31))
			d1, d2 := 0.0, 0.0
			pm10 := make([]float64, 10)
			pd100 := make([]float64, 4)
			for c := 0; c < Dimension; c++ {
				p := P.at(row, c)
				d := t.distMat[u*Dimension+c]
				d1 += p * d
				d2 += p * t.distSqMat[u*Dimension+c]
				pm10[c%10] += p
				pd100[c/100] += p
			}
			exp.set(row, 6, d1)
			exp.set(row, 7, rsum(row, u+1, 355))
			exp.set(row, 8, pm10[u%10])
			exp.set(row, 9, pm10[(u+1)%10])
			exp.set(row, 10, pd100[u/100])
			for j := 0; j < 11; j++ {
				e := exp.at(row, j)
				e2 := e
				if j == 6 {
					e2 = d2
				}
				vari.set(row, j, math.Max(e2-e*e, 0))
			}
		}
	}
	for row := 0; row < L; row++ {
		lb := st.lagB[row*Dimension+st.z0[row]]
		oc := st.occC[row*Dimension+st.z0[row]]
		for b := 1; b <= 6; b++ {
			if int(lb) == b {
				obs.set(row, 10+b, 1)
			}
		}
		if oc >= 1 {
			obs.set(row, 17, 1)
		}
		if oc >= 2 {
			obs.set(row, 18, 1)
		}
		lagGrid := make([]float64, 7)
		occGrid := make([]float64, 3)
		for c := 0; c < Dimension; c++ {
			p := P.at(row, c)
			lagGrid[st.lagB[row*Dimension+c]] += p
			occGrid[st.occC[row*Dimension+c]] += p
		}
		copy(exp.a[row*20+11:row*20+17], lagGrid[1:7])
		exp.set(row, 17, occGrid[1]+occGrid[2])
		exp.set(row, 18, occGrid[2])
		if row >= 2 {
			ii := row - 2
			z := st.z0[row]
			if z >= st.apLo[ii] && z < st.apHi[ii] {
				obs.set(row, 19, 1)
			}
			exp.set(row, 19, cpad.at(row, st.apHi[ii])-cpad.at(row, st.apLo[ii]))
		}
		for j := 11; j < 20; j++ {
			e := exp.at(row, j)
			vari.set(row, j, math.Max(e*(1-e), 0))
		}
	}
	tokParts := make([][]float64, 0, 3)
	dynParts := make([][]float64, 0, 3)
	for _, tau := range []float64{32, 128, 1e10} {
		w := make([]float64, L)
		for i := range w {
			w[i] = math.Exp(-float64(i) / tau)
		}
		obsTW := weightedCounts(st.z0, w, Dimension)
		expTW := make([]float64, Dimension)
		varTW := make([]float64, Dimension)
		dyn := make([]float64, 20)
		vden := make([]float64, 20)
		for i := 0; i < L; i++ {
			w2 := w[i] * w[i]
			for c := 0; c < Dimension; c++ {
				p := P.at(i, c)
				expTW[c] += w[i] * p
				varTW[c] += w2 * p * (1 - p)
			}
			for j := 0; j < 20; j++ {
				dyn[j] += w[i] * (obs.at(i, j) - exp.at(i, j))
				vden[j] += w2 * vari.at(i, j)
			}
		}
		for c := 0; c < Dimension; c++ {
			obsTW[c] = (obsTW[c] - expTW[c]) / math.Sqrt(varTW[c]+0.1)
		}
		for j := 0; j < 20; j++ {
			dyn[j] /= math.Sqrt(vden[j] + 0.05)
		}
		tokParts = append(tokParts, obsTW)
		dynParts = append(dynParts, dyn)
	}
	uMid := make([]float64, L)
	xpit := make([]float64, L)
	for i := 0; i < L; i++ {
		uMid[i] = cpad.at(i, st.z0[i]+1) - 0.5*pChosen[i]
		xpit[i] = 2*uMid[i] - 1
	}
	sMean, sStd := mean(surprisal), std(surprisal)
	stats := []float64{sMean, sStd}
	stats = append(stats, quantileLinear(surprisal, []float64{0.1, 0.25, 0.5, 0.75, 0.9})...)
	for _, th := range []float64{4.5, 5.5, 6.5, 7.5} {
		c := 0
		for _, v := range surprisal {
			if v > th {
				c++
			}
		}
		stats = append(stats, float64(c)/float64(L))
	}
	diff := make([]float64, L)
	for i := range diff {
		diff[i] = surprisal[i] - stepEnt[i]
	}
	stats = append(stats, mean(stepEnt), std(stepEnt), mean(diff))
	x2 := make([]float64, L)
	x3 := make([]float64, L)
	x4 := make([]float64, L)
	c05, c95 := 0, 0
	for i, v := range xpit {
		x2[i] = 0.5 * (3*v*v - 1)
		x3[i] = 0.5 * (5*v*v*v - 3*v)
		x4[i] = 0.125 * (35*math.Pow(v, 4) - 30*v*v + 3)
		if uMid[i] < 0.05 {
			c05++
		}
		if uMid[i] > 0.95 {
			c95++
		}
	}
	stats = append(stats, mean(xpit), mean(x2), mean(x3), mean(x4), float64(c05)/float64(L), float64(c95)/float64(L))
	if L >= 4 && sStd > 1e-8 {
		stats = append(stats, corrcoef1d(surprisal[:L-1], surprisal[1:]))
	} else {
		stats = append(stats, 0)
	}
	if L >= 4 && std(xpit) > 1e-8 {
		stats = append(stats, corrcoef1d(xpit[:L-1], xpit[1:]))
	} else {
		stats = append(stats, 0)
	}
	stats = append(stats, math.Log(float64(L)/300))
	var out []float64
	for _, p := range tokParts {
		out = append(out, p...)
	}
	for _, p := range dynParts {
		out = append(out, p...)
	}
	out = append(out, stats...)
	return out
}

type pureTuple struct {
	arr, order                          []int
	fh, fpl, fdyn                       []float64
	etIdx                               []int
	etVal                               []float64
	ffreq, fgeom, marg99, f1497, fchunk []float64
}

func extractPurePortableTuple(seq []int) pureTuple {
	arr := make([]int, 0, len(seq))
	for _, v := range seq {
		if v >= ValueMin && v <= ValueMax {
			arr = append(arr, v)
		}
	}
	p := pureTuple{arr: arr}
	p.order = distinctOrder(arr)
	p.fh, p.fpl, p.fdyn, p.etIdx, p.etVal = extractModelFree(arr)
	p.ffreq = extractFreqAndRepLag(arr)
	p.fgeom = extractGeometryFast(arr)
	p.marg99 = precomputeCDFMarg99(arr)
	p.f1497 = extractMarkov1497(arr)
	p.fchunk = extractChunk1065(arr)
	return p
}

func extractSiblingOpen(arr []int, hazard []float64) []float64 {
	Lp := minInt(len(arr), 360)
	sub := arr[:Lp]
	z0 := make([]int, Lp)
	b64 := make([]int, Lp)
	dec := make([]int, Lp)
	m10 := make([]int, Lp)
	for i, v := range sub {
		z := v - 1
		z0[i] = z
		b64[i] = z * 64 / Dimension
		dec[i] = v / 10
		m10[i] = v % 10
	}
	parts := make([][]float64, 0, 14)
	for _, tau := range []float64{3, 10, 35} {
		w := make([]float64, Lp)
		sw := 0.0
		for i := range w {
			w[i] = math.Exp(-float64(i) / tau)
			sw += w[i]
		}
		for i := range w {
			w[i] /= sw
		}
		for _, spec := range []struct {
			v   []int
			n   int
			eps float64
		}{{z0, Dimension, 1e-4}, {b64, 64, 1e-3}, {dec, 36, 1e-3}, {m10, 10, 2e-3}} {
			c := weightedCounts(spec.v, w, spec.n)
			for i := range c {
				c[i] = math.Sqrt(c[i] + spec.eps)
			}
			parts = append(parts, c)
		}
	}
	order := distinctOrder(sub)
	n := len(order)
	total := make([]float64, n)
	run, sh := 0.0, sum(hazard)
	for i, o := range order {
		total[i] = math.Max(sh-run, 1e-12)
		run += hazard[o]
	}
	msteps := make([]int, Dimension)
	for i := range msteps {
		msteps[i] = n
	}
	for i, o := range order {
		msteps[o] = i + 1
	}
	for _, tau := range []float64{4.5, 10} {
		w := make([]float64, n)
		A := make([]float64, n+1)
		B := make([]float64, n+1)
		C := make([]float64, n+1)
		for i := 0; i < n; i++ {
			w[i] = math.Exp(-float64(i) / tau)
			w2 := w[i] * w[i]
			A[i+1] = A[i] + w[i]/total[i]
			B[i+1] = B[i] + w2/total[i]
			C[i+1] = C[i] + w2/(total[i]*total[i])
		}
		v := make([]float64, Dimension)
		for j, h := range hazard {
			ms := msteps[j]
			v[j] = -h * A[ms]
		}
		for i, o := range order {
			v[o] += w[i]
		}
		for j, h := range hazard {
			ms := msteps[j]
			vr := math.Max(h*B[ms]-h*h*C[ms], 0)
			v[j] /= math.Sqrt(vr + 0.08)
		}
		parts = append(parts, v)
	}
	var out []float64
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

type psiSpline struct {
	xMax  float64
	y, dy []float64
}
type pvModel struct {
	mu0, sc, uCot  []float64
	dampC          float64
	W1, Q1, W3, Q3 matrix
	b1, b3         []float64
	r1, r3         float64
	qShared        bool
}
type vmfModel struct {
	r                          int
	spline                     *psiSpline
	mu0, sc, offsetSub         []float64
	pProj, mUnitBase           matrix
	kappaC, rhoC, rhoSib, effN []float64
	openEst                    map[string][]float64
}
type krrModel struct {
	mu, sd                []float64
	pKRR, zLM, hRBF, hLap matrix
	bw                    float64
	alphaRBF, alphaLap    matrix
}
type refPair struct {
	a, b                           int
	w1, m1, w2, m2, muA, muB, var2 []float64
	wi                             []int
	wv                             []float64
	wMap                           map[int]float64
	emid, rel                      float64
}
type refET struct {
	muC, scC, muG, scG []float64
	pairs              []refPair
}
type srefScaler struct {
	mu, sc []float64
	uc     matrix
	dmp    []float64
}
type srefPair struct {
	a, b                     int
	ws, mids                 [][]float64
	wi                       []int
	wv                       []float64
	wMap                     map[int]float64
	emidS, bias, rel, vmfMid float64
}
type srefB4 struct {
	scalers []srefScaler
	pairs   []srefPair
}
type decodedBank struct {
	M                  int
	presentSources     []string
	hazard, arB0, arA0 []float64
	arMBase            matrix
	rvCoefs            matrix
	rvShared           []float64
	pvs                []pvModel
	vmfs               []vmfModel
	kr                 krrModel
	ref                refET
	sref               srefB4
	theta1, theta3     []float64
	tau1, tau2, tau3   float64
}

func optionalString(m map[string]any, key string) string {
	if v, ok := m[key]; ok {
		s, _ := v.(string)
		return s
	}
	return ""
}
func optionalFloat(m map[string]any, key string, def float64) (float64, error) {
	if v, ok := m[key]; ok {
		return asFloat(v)
	}
	return def, nil
}
func decodeWeightMap(obj map[string]any) ([]int, []float64, map[int]float64, error) {
	wi := []int{}
	wv := []float64{}
	var err error
	if s := optionalString(obj, "wi"); s != "" {
		wi, err = unpackI32(s)
		if err != nil {
			return nil, nil, nil, err
		}
	}
	if raw, ok := obj["wv"]; ok {
		if s, isString := raw.(string); !isString || s != "" {
			wv, err = unpackF64(raw)
			if err != nil {
				return nil, nil, nil, err
			}
		}
	}
	wm := make(map[int]float64, minInt(len(wi), len(wv)))
	for i, k := range wi[:minInt(len(wi), len(wv))] {
		wm[k] = wv[i]
	}
	return wi, wv, wm, nil
}

func DecodePortableBank(portable map[string]any) (map[string]any, error) {
	t := tables()
	M, err := mapInt(portable, "M")
	if err != nil {
		return nil, err
	}
	if M < 1 {
		return nil, errors.New("M must be positive")
	}
	d := &decodedBank{M: M}
	d.arB0, err = unpackF64Field(portable, "ar_b0")
	if err != nil {
		return nil, err
	}
	d.arA0, err = unpackF64Field(portable, "ar_a0")
	if err != nil {
		return nil, err
	}
	if len(d.arB0) != Dimension || len(d.arA0) < 20 {
		return nil, errors.New("invalid AR tensor dimensions")
	}
	d.arMBase = newMatrix(Dimension, Dimension)
	for u := 0; u < Dimension; u++ {
		for v := 0; v < Dimension; v++ {
			s := d.arB0[v]
			for k := 0; k < 11; k++ {
				s += t.markovB[(u*Dimension+v)*11+k] * d.arA0[k]
			}
			d.arMBase.set(u, v, s)
		}
	}
	spRaw, err := requiredMap(portable, "psi_splines")
	if err != nil {
		return nil, err
	}
	splines := make(map[int]*psiSpline, len(spRaw))
	for key, val := range spRaw {
		r, e := strconv.Atoi(key)
		if e != nil {
			return nil, fmt.Errorf("invalid spline radius %q", key)
		}
		obj, ok := val.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("spline %q must be an object", key)
		}
		xm, e := mapFloat(obj, "x_max")
		if e != nil {
			return nil, e
		}
		y, e := unpackF64Field(obj, "y")
		if e != nil {
			return nil, e
		}
		dy, e := unpackF64Field(obj, "dy")
		if e != nil {
			return nil, e
		}
		if len(y) != len(dy) || len(y) < 2 {
			return nil, fmt.Errorf("invalid spline %d tensors", r)
		}
		splines[r] = &psiSpline{xMax: xm, y: y, dy: dy}
	}
	pvRaw, err := mapSlice(portable, "pvs")
	if err != nil {
		return nil, err
	}
	d.pvs = make([]pvModel, len(pvRaw))
	for i, val := range pvRaw {
		obj, ok := val.(map[string]any)
		if !ok {
			return nil, errors.New("pv entry must be an object")
		}
		p := &d.pvs[i]
		if p.mu0, err = unpackF64Field(obj, "mu0"); err != nil {
			return nil, err
		}
		if p.sc, err = unpackF64Field(obj, "sc"); err != nil {
			return nil, err
		}
		if p.uCot, err = unpackF64Field(obj, "u_cot"); err != nil {
			return nil, err
		}
		if p.dampC, err = mapFloat(obj, "damp_c"); err != nil {
			return nil, err
		}
		if p.W1, err = unpackMatField(obj, "W1"); err != nil {
			return nil, err
		}
		var shared matrix
		hasShared := false
		if _, ok := obj["Q"]; ok {
			shared, err = unpackMatField(obj, "Q")
			if err != nil {
				return nil, err
			}
			hasShared = true
			p.qShared = true
		}
		if hasShared {
			p.Q1 = shared
		} else if p.Q1, err = unpackMatField(obj, "Q1"); err != nil {
			return nil, err
		}
		if p.b1, err = unpackF64Field(obj, "b1"); err != nil {
			return nil, err
		}
		if p.r1, err = mapFloat(obj, "r1"); err != nil {
			return nil, err
		}
		if p.W3, err = unpackMatField(obj, "W3"); err != nil {
			return nil, err
		}
		if hasShared {
			p.Q3 = shared
		} else if p.Q3, err = unpackMatField(obj, "Q3"); err != nil {
			return nil, err
		}
		if p.b3, err = unpackF64Field(obj, "b3"); err != nil {
			return nil, err
		}
		if p.r3, err = mapFloat(obj, "r3"); err != nil {
			return nil, err
		}
	}
	vmRaw, err := mapSlice(portable, "vmfs")
	if err != nil {
		return nil, err
	}
	d.vmfs = make([]vmfModel, len(vmRaw))
	for i, val := range vmRaw {
		obj, ok := val.(map[string]any)
		if !ok {
			return nil, errors.New("vmf entry must be an object")
		}
		v := &d.vmfs[i]
		if v.r, err = mapInt(obj, "r"); err != nil {
			return nil, err
		}
		sp, ok := splines[v.r]
		if !ok {
			return nil, fmt.Errorf("missing spline for radius %d", v.r)
		}
		v.spline = sp
		if v.mu0, err = unpackF64Field(obj, "mu0"); err != nil {
			return nil, err
		}
		if v.sc, err = unpackF64Field(obj, "sc"); err != nil {
			return nil, err
		}
		if v.pProj, err = unpackMatField(obj, "P_proj"); err != nil {
			return nil, err
		}
		if v.offsetSub, err = unpackF64Field(obj, "offset_sub"); err != nil {
			return nil, err
		}
		mv, e := requiredValue(obj, "M_unit_base")
		if e != nil {
			return nil, e
		}
		flat, e := unpackF64(mv, M, v.r)
		if e != nil {
			return nil, e
		}
		v.mUnitBase = matrix{r: M, c: v.r, a: flat}
		if v.kappaC, err = unpackF64Field(obj, "kappa_c"); err != nil {
			return nil, err
		}
		if v.rhoC, err = unpackF64Field(obj, "rho_c"); err != nil {
			return nil, err
		}
		if v.rhoSib, err = unpackF64Field(obj, "rho_sib"); err != nil {
			return nil, err
		}
		if v.effN, err = unpackF64Field(obj, "eff_n"); err != nil {
			return nil, err
		}
		oe, e := requiredMap(obj, "open_est")
		if e != nil {
			return nil, e
		}
		v.openEst = make(map[string][]float64, len(oe))
		for k, raw := range oe {
			v.openEst[k], err = unpackF64(raw)
			if err != nil {
				return nil, fmt.Errorf("open_est.%s: %w", k, err)
			}
		}
	}
	krObj, err := requiredMap(portable, "kr_mm")
	if err != nil {
		return nil, err
	}
	if d.kr.mu, err = unpackF64Field(krObj, "mu"); err != nil {
		return nil, err
	}
	if d.kr.sd, err = unpackF64Field(krObj, "sd"); err != nil {
		return nil, err
	}
	if d.kr.pKRR, err = unpackMatField(krObj, "P_krr"); err != nil {
		return nil, err
	}
	if d.kr.zLM, err = unpackMatField(krObj, "Z_lm"); err != nil {
		return nil, err
	}
	if d.kr.bw, err = mapFloat(krObj, "bw"); err != nil {
		return nil, err
	}
	nlm, err := mapInt(krObj, "n_lm")
	if err != nil {
		return nil, err
	}
	for key, dst := range map[string]*matrix{"alpha_rbf": &d.kr.alphaRBF, "alpha_lap": &d.kr.alphaLap} {
		raw, e := requiredValue(krObj, key)
		if e != nil {
			return nil, e
		}
		flat, e := unpackF64(raw, nlm, M)
		if e != nil {
			return nil, e
		}
		*dst = matrix{r: nlm, c: M, a: flat}
	}
	if d.kr.hRBF, err = unpackMatField(krObj, "H_rbf"); err != nil {
		return nil, err
	}
	if d.kr.hLap, err = unpackMatField(krObj, "H_lap"); err != nil {
		return nil, err
	}
	refObj, err := requiredMap(portable, "ref_et")
	if err != nil {
		return nil, err
	}
	if d.ref.muC, err = unpackF64Field(refObj, "mu_c"); err != nil {
		return nil, err
	}
	if d.ref.scC, err = unpackF64Field(refObj, "sc_c"); err != nil {
		return nil, err
	}
	if d.ref.muG, err = unpackF64Field(refObj, "mu_g"); err != nil {
		return nil, err
	}
	if d.ref.scG, err = unpackF64Field(refObj, "sc_g"); err != nil {
		return nil, err
	}
	rp, err := mapSlice(refObj, "pairs")
	if err != nil {
		return nil, err
	}
	d.ref.pairs = make([]refPair, len(rp))
	for i, raw := range rp {
		obj, ok := raw.(map[string]any)
		if !ok {
			return nil, errors.New("ref_et pair must be an object")
		}
		p := &d.ref.pairs[i]
		if p.a, err = mapInt(obj, "a"); err != nil {
			return nil, err
		}
		if p.b, err = mapInt(obj, "b"); err != nil {
			return nil, err
		}
		for key, dst := range map[string]*[]float64{"w1": &p.w1, "m1": &p.m1, "w2": &p.w2, "m2": &p.m2, "mu_a": &p.muA, "mu_b": &p.muB, "var2": &p.var2} {
			*dst, err = unpackF64Field(obj, key)
			if err != nil {
				return nil, err
			}
		}
		p.wi, p.wv, p.wMap, err = decodeWeightMap(obj)
		if err != nil {
			return nil, fmt.Errorf("ref_et pair %d (%d,%d): %w", i, p.a, p.b, err)
		}
		if p.emid, err = mapFloat(obj, "emid"); err != nil {
			return nil, err
		}
		if p.rel, err = mapFloat(obj, "rel"); err != nil {
			return nil, err
		}
	}
	sbObj, err := requiredMap(portable, "sref_b4")
	if err != nil {
		return nil, err
	}
	ss, err := mapSlice(sbObj, "scalers")
	if err != nil {
		return nil, err
	}
	d.sref.scalers = make([]srefScaler, len(ss))
	for i, raw := range ss {
		obj, ok := raw.(map[string]any)
		if !ok {
			return nil, errors.New("sref scaler must be an object")
		}
		s := &d.sref.scalers[i]
		if s.mu, err = unpackF64Field(obj, "mu"); err != nil {
			return nil, err
		}
		if s.sc, err = unpackF64Field(obj, "sc"); err != nil {
			return nil, err
		}
		if _, ok := obj["rc"]; ok {
			rc, e := mapInt(obj, "rc")
			if e != nil {
				return nil, e
			}
			s.uc = newMatrix(0, len(s.mu))
			s.dmp = []float64{}
			if rc > 0 {
				rawUC, e := requiredValue(obj, "uc")
				if e != nil {
					return nil, e
				}
				flat, e := unpackF64(rawUC, rc, len(s.mu))
				if e != nil {
					return nil, e
				}
				s.uc = matrix{r: rc, c: len(s.mu), a: flat}
				s.dmp, err = unpackF64Field(obj, "dmp")
				if err != nil {
					return nil, err
				}
			}
		} else {
			rawUC, e := requiredValue(obj, "uc")
			if e != nil {
				return nil, e
			}
			uc, e := unpackF64(rawUC)
			if e != nil {
				return nil, e
			}
			dmp, e := mapFloat(obj, "dmp")
			if e != nil {
				return nil, e
			}
			s.uc = newMatrix(0, len(s.mu))
			s.dmp = []float64{}
			if dmp > 0 {
				s.uc = matrix{r: 1, c: len(uc), a: uc}
				s.dmp = []float64{dmp}
			}
		}
	}
	sp, err := mapSlice(sbObj, "pairs")
	if err != nil {
		return nil, err
	}
	d.sref.pairs = make([]srefPair, len(sp))
	for i, raw := range sp {
		obj, ok := raw.(map[string]any)
		if !ok {
			return nil, errors.New("sref pair must be an object")
		}
		p := &d.sref.pairs[i]
		if p.a, err = mapInt(obj, "a"); err != nil {
			return nil, err
		}
		if p.b, err = mapInt(obj, "b"); err != nil {
			return nil, err
		}
		wr, e := mapSlice(obj, "ws")
		if e != nil {
			return nil, e
		}
		mr, e := mapSlice(obj, "mids")
		if e != nil {
			return nil, e
		}
		if len(wr) != len(mr) {
			return nil, errors.New("sref ws/mids length mismatch")
		}
		p.ws = make([][]float64, len(wr))
		p.mids = make([][]float64, len(mr))
		for j := range wr {
			p.ws[j], err = unpackF64(wr[j])
			if err != nil {
				return nil, err
			}
			p.mids[j], err = unpackF64(mr[j])
			if err != nil {
				return nil, err
			}
		}
		p.wi, p.wv, p.wMap, err = decodeWeightMap(obj)
		if err != nil {
			return nil, err
		}
		if p.emidS, err = mapFloat(obj, "emid_s"); err != nil {
			return nil, err
		}
		if p.bias, err = mapFloat(obj, "bias"); err != nil {
			return nil, err
		}
		if p.rel, err = mapFloat(obj, "rel"); err != nil {
			return nil, err
		}
		if p.vmfMid, err = optionalFloat(obj, "vmf_mid", 0); err != nil {
			return nil, err
		}
	}
	sources, err := mapSlice(portable, "present_sources")
	if err != nil {
		return nil, err
	}
	d.presentSources = make([]string, len(sources))
	for i, v := range sources {
		s, ok := v.(string)
		if !ok {
			return nil, errors.New("present_sources entries must be strings")
		}
		d.presentSources[i] = s
	}
	if len(d.presentSources) != M {
		return nil, errors.New("present_sources length does not match M")
	}
	if d.hazard, err = unpackF64Field(portable, "hazard"); err != nil {
		return nil, err
	}
	rv, e := requiredValue(portable, "rv_coefs")
	if e != nil {
		return nil, e
	}
	flat, e := unpackF64(rv, M, Dimension)
	if e != nil {
		return nil, e
	}
	d.rvCoefs = matrix{r: M, c: Dimension, a: flat}
	if d.rvShared, err = unpackF64Field(portable, "rv_shared"); err != nil {
		return nil, err
	}
	if d.theta1, err = unpackF64Field(portable, "theta_1"); err != nil {
		return nil, err
	}
	if d.theta3, err = unpackF64Field(portable, "theta_3"); err != nil {
		return nil, err
	}
	if d.tau1, err = mapFloat(portable, "tau_1"); err != nil {
		return nil, err
	}
	if d.tau3, err = mapFloat(portable, "tau_3"); err != nil {
		return nil, err
	}
	d.tau2, err = optionalFloat(portable, "tau_2", 0.5*(d.tau1+d.tau3))
	if err != nil {
		return nil, err
	}
	out := map[string]any{"M": d.M, "present_sources": append([]string(nil), d.presentSources...), "hazard": d.hazard, "ar_b0": d.arB0, "ar_a0": d.arA0, "ar_M_base": d.arMBase, "rv_coefs": d.rvCoefs, "rv_shared": d.rvShared, "pvs": d.pvs, "vmfs": d.vmfs, "kr_mm": d.kr, "ref_et": d.ref, "sref_b4": d.sref, "theta_1": d.theta1, "theta_3": d.theta3, "tau_1": d.tau1, "tau_2": d.tau2, "tau_3": d.tau3, "_decoded_bank": d}
	return out, nil
}

func evalPsiSpline(sp *psiSpline, x []float64) []float64 {
	out := make([]float64, len(x))
	n := len(sp.y)
	h := sp.xMax / float64(n-1)
	for i, xv := range x {
		if xv < sp.xMax {
			xi := math.Max(xv, 0)
			pos := xi / h
			k := minInt(int(math.Floor(pos)), n-2)
			tt := pos - float64(k)
			t2 := tt * tt
			t3 := t2 * tt
			h00 := 2*t3 - 3*t2 + 1
			h10 := t3 - 2*t2 + tt
			h01 := -2*t3 + 3*t2
			h11 := t3 - t2
			out[i] = h00*sp.y[k] + h10*h*sp.dy[k] + h01*sp.y[k+1] + h11*h*sp.dy[k+1]
		} else {
			out[i] = sp.y[n-1] + sp.dy[n-1]*(xv-sp.xMax)
		}
	}
	return out
}
func evalPsiScalar(sp *psiSpline, x float64) float64 { return evalPsiSpline(sp, []float64{x})[0] }

func stackRows(rows [][]float64) matrix {
	if len(rows) == 0 {
		return newMatrix(0, 0)
	}
	m := newMatrix(len(rows), len(rows[0]))
	for i, row := range rows {
		if len(row) != m.c {
			panic("ragged matrix rows")
		}
		copy(m.a[i*m.c:(i+1)*m.c], row)
	}
	return m
}
func matMul(a, b matrix) matrix {
	if a.c != b.r {
		panic("matrix dimension mismatch")
	}
	out := newMatrix(a.r, b.c)
	for i := 0; i < a.r; i++ {
		for k := 0; k < a.c; k++ {
			av := a.at(i, k)
			for j := 0; j < b.c; j++ {
				out.a[i*b.c+j] += av * b.at(k, j)
			}
		}
	}
	return out
}
func matMulT(a, b matrix) matrix {
	if a.c != b.c {
		panic("matrix transpose dimension mismatch")
	}
	out := newMatrix(a.r, b.r)
	for i := 0; i < a.r; i++ {
		for j := 0; j < b.r; j++ {
			s := 0.0
			for k := 0; k < a.c; k++ {
				s += a.at(i, k) * b.at(j, k)
			}
			out.set(i, j, s)
		}
	}
	return out
}
func matVecT(a matrix, v []float64) []float64 {
	out := make([]float64, a.r)
	for i := 0; i < a.r; i++ {
		out[i] = dot(a.a[i*a.c:(i+1)*a.c], v)
	}
	return out
}
func selectRows(m matrix, cols []int) matrix {
	out := newMatrix(m.r, len(cols))
	for i := 0; i < m.r; i++ {
		for j, c := range cols {
			out.set(i, j, m.at(i, c))
		}
	}
	return out
}
func concatMatrices(ms ...matrix) matrix {
	if len(ms) == 0 {
		return matrix{}
	}
	r, c := ms[0].r, 0
	for _, m := range ms {
		if m.r != r {
			panic("matrix row mismatch")
		}
		c += m.c
	}
	out := newMatrix(r, c)
	for i := 0; i < r; i++ {
		pos := i * c
		for _, m := range ms {
			copy(out.a[pos:pos+m.c], m.a[i*m.c:(i+1)*m.c])
			pos += m.c
		}
	}
	return out
}
func matrixColumn(m matrix, j int) []float64 {
	out := make([]float64, m.r)
	for i := range out {
		out[i] = m.at(i, j)
	}
	return out
}
func matrixRow(m matrix, i int) []float64 { return append([]float64(nil), m.a[i*m.c:(i+1)*m.c]...) }
func matrixColMean(m matrix) []float64 {
	out := make([]float64, m.c)
	for i := 0; i < m.r; i++ {
		for j := 0; j < m.c; j++ {
			out[j] += m.at(i, j) / float64(m.r)
		}
	}
	return out
}
func matrixColVar(m matrix) []float64 {
	mu := matrixColMean(m)
	out := make([]float64, m.c)
	for i := 0; i < m.r; i++ {
		for j := 0; j < m.c; j++ {
			d := m.at(i, j) - mu[j]
			out[j] += d * d / float64(m.r)
		}
	}
	return out
}
func median(v []float64) float64 {
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return 0.5 * (s[n/2-1] + s[n/2])
}

func scorePLRankOnePortable(coefs matrix, shared []float64, order []int) ([]float64, float64, error) {
	M := coefs.r
	n := len(order)
	if n == 0 {
		return nil, 0, errors.New("cannot score an empty distinct order")
	}
	all := newMatrix(M+1, Dimension)
	copy(all.a, coefs.a)
	copy(all.a[M*Dimension:], shared)
	seen := make([]bool, Dimension)
	for _, o := range order {
		seen[o] = true
	}
	outside := make([]float64, M+1)
	anyUnobs := false
	for _, v := range seen {
		if !v {
			anyUnobs = true
			break
		}
	}
	if anyUnobs {
		for m := 0; m <= M; m++ {
			v := make([]float64, 0, Dimension-n)
			for j := 0; j < Dimension; j++ {
				if !seen[j] {
					v = append(v, all.at(m, j))
				}
			}
			outside[m] = logsumexp1d(v)
		}
	} else {
		for i := range outside {
			outside[i] = math.Inf(-1)
		}
	}
	chosen := newMatrix(M+1, n)
	for m := 0; m <= M; m++ {
		for i, o := range order {
			chosen.set(m, i, all.at(m, o))
		}
	}
	suffix := newMatrix(M+1, n)
	for m := 0; m <= M; m++ {
		suffix.set(m, n-1, chosen.at(m, n-1))
		for i := n - 2; i >= 0; i-- {
			a, b := suffix.at(m, i+1), chosen.at(m, i)
			mx := math.Max(a, b)
			suffix.set(m, i, mx+math.Log(math.Exp(a-mx)+math.Exp(b-mx)))
		}
	}
	sc := make([]float64, M+1)
	for m := 0; m <= M; m++ {
		v := 0.0
		for i := 0; i < n; i++ {
			a, b := suffix.at(m, i), outside[m]
			mx := math.Max(a, b)
			oe := 0.0
			if !math.IsInf(b, -1) {
				oe = math.Exp(b - mx)
			}
			risk := mx + math.Log(math.Exp(a-mx)+oe)
			v += risk - chosen.at(m, i)
		}
		sc[m] = -v / float64(n)
	}
	return sc[:M], sc[M], nil
}

func cauchyRadial(raw matrix, radius float64) matrix {
	rSafe := math.Max(radius, 1e-6)
	out := newMatrix(raw.r, raw.c)
	for i := 0; i < raw.r; i++ {
		rms := 0.0
		for j := 0; j < raw.c; j++ {
			u := raw.at(i, j) / rSafe
			out.set(i, j, u)
			rms += u * u / float64(raw.c)
		}
		den := math.Sqrt(1 + 0.65*rms)
		for j := 0; j < raw.c; j++ {
			out.a[i*raw.c+j] = 1.35 * out.at(i, j) / den
		}
	}
	return out
}
func scorePVOnePacket(pv *pvModel, X matrix) ([]float64, []float64) {
	K := X.r
	Z := newMatrix(K, X.c)
	for i := 0; i < K; i++ {
		for j := 0; j < X.c; j++ {
			Z.set(i, j, (X.at(i, j)-pv.mu0[j])/pv.sc[j])
		}
	}
	if pv.dampC > 0 {
		for i := 0; i < K; i++ {
			proj := dot(matrixRow(Z, i), pv.uCot)
			for j := 0; j < Z.c; j++ {
				Z.a[i*Z.c+j] -= pv.dampC * proj * pv.uCot[j]
			}
		}
	}
	h1 := matMulT(Z, pv.Q1)
	raw1 := matMulT(h1, pv.W1)
	for i := 0; i < K; i++ {
		for j := 0; j < raw1.c; j++ {
			raw1.a[i*raw1.c+j] += pv.b1[j]
		}
	}
	h3 := h1
	if !pv.qShared {
		h3 = matMulT(Z, pv.Q3)
	}
	raw3 := matMulT(h3, pv.W3)
	for i := 0; i < K; i++ {
		for j := 0; j < raw3.c; j++ {
			raw3.a[i*raw3.c+j] += pv.b3[j]
		}
	}
	t1 := cauchyRadial(raw1, pv.r1)
	t3 := cauchyRadial(raw3, pv.r3)
	if K == 1 {
		tb := make([]float64, t1.c)
		co := make([]float64, t1.c)
		for j := range tb {
			tb[j] = 0.72*t1.at(0, j) + 0.28*t3.at(0, j)
			co[j] = math.Tanh(tb[j])
		}
		return tb, co
	}
	tb := newMatrix(K, t1.c)
	w1, w3, varWeight := 0.30, 0.70, 0.85
	if K == 2 {
		w1, w3, varWeight = 0.5, 0.5, 0.60
	}
	for i := 0; i < K; i++ {
		for j := 0; j < tb.c; j++ {
			tb.set(i, j, w1*t1.at(i, j)+w3*t3.at(i, j))
		}
	}
	means := matrixColMean(tb)
	if K >= 3 {
		for j := 0; j < tb.c; j++ {
			col := matrixColumn(tb, j)
			means[j] = 0.65*means[j] + 0.35*median(col)
		}
	}
	th := newMatrix(K, tb.c)
	for i, v := range tb.a {
		th.a[i] = math.Tanh(v)
	}
	thMean := matrixColMean(th)
	thVar := matrixColVar(th)
	co := make([]float64, tb.c)
	for j := range co {
		co[j] = thMean[j] * math.Max(0.25, 1-varWeight*thVar[j])
	}
	return means, co
}

func scoreVMFOnePacket(vm *vmfModel, X matrix) ([]float64, []float64, []float64, []float64) {
	K := X.r
	M := len(vm.kappaC)
	sp := vm.spline
	medKC := median(vm.kappaC)
	kapU := make([]float64, M)
	for i, v := range vm.kappaC {
		kapU[i] = math.Min(v, medKC*1.25)
	}
	pb0 := evalPsiSpline(sp, vm.rhoC)
	ps0 := evalPsiSpline(sp, vm.rhoSib)
	rhoRing := make([]float64, M)
	for i := range rhoRing {
		rhoRing[i] = math.Min(vm.rhoSib[i], 0.52*vm.rhoC[i])
	}
	pr0 := evalPsiSpline(sp, rhoRing)
	lnC := evalPsiSpline(sp, vm.kappaC)
	lnU := evalPsiSpline(sp, kapU)
	for i := range lnC {
		lnC[i] = -lnC[i]
		lnU[i] = -lnU[i]
	}
	Z := newMatrix(K, X.c)
	for i := 0; i < K; i++ {
		for j := 0; j < X.c; j++ {
			Z.set(i, j, (X.at(i, j)-vm.mu0[j])/vm.sc[j])
		}
	}
	Zw := matMulT(Z, vm.pProj)
	for i := 0; i < K; i++ {
		for j := 0; j < Zw.c; j++ {
			Zw.a[i*Zw.c+j] -= vm.offsetSub[j]
		}
	}
	U := newMatrix(K, Zw.c)
	Su := make([]float64, Zw.c)
	for i := 0; i < K; i++ {
		row := matrixRow(Zw, i)
		nn := math.Max(norm(row), 1e-12)
		for j, v := range row {
			u := v / nn
			U.set(i, j, u)
			Su[j] += u
		}
	}
	zbar := matrixColMean(Zw)
	suNorm := norm(Su)
	llNo := make([]float64, M)
	normSB := make([]float64, M)
	normRing := make([]float64, M)
	for m := 0; m < M; m++ {
		rb := make([]float64, Zw.c)
		rs := make([]float64, Zw.c)
		rr := make([]float64, Zw.c)
		for j := 0; j < Zw.c; j++ {
			mu := vm.mUnitBase.at(m, j)
			q := vm.kappaC[m] * Su[j]
			rb[j] = mu*vm.rhoC[m] + q
			rs[j] = mu*vm.rhoSib[m] + q
			rr[j] = mu*rhoRing[m] + q
		}
		llNo[m] = norm(rb)
		normSB[m] = norm(rs)
		normRing[m] = norm(rr)
	}
	llNo = evalPsiSpline(sp, llNo)
	for i := range llNo {
		llNo[i] -= pb0[i]
	}
	llc := make([]float64, M)
	lls := make([]float64, M)
	llu0 := make([]float64, M)
	ns := evalPsiSpline(sp, normSB)
	for i := 0; i < M; i++ {
		llc[i] = float64(K)*lnC[i] + llNo[i]
		lls[i] = float64(K)*lnC[i] + ns[i] - ps0[i]
		llu0[i] = float64(K)*lnU[i] + evalPsiScalar(sp, suNorm*kapU[i])
	}
	aU := math.Log(uUniformWeight/float64(M)) + logsumexp1d(llu0)
	bU := math.Log(uSiblingWeight/float64(M)) + logsumexp1d(lls)
	mx := math.Max(aU, bU)
	llu := mx + math.Log(math.Exp(aU-mx)+math.Exp(bU-mx))
	coh := make([]float64, M)
	for i := range coh {
		coh[i] = llc[i] - llu
	}
	llUnif := make([]float64, M)
	for i := range llUnif {
		llUnif[i] = evalPsiScalar(sp, suNorm*vm.kappaC[i])
	}
	llHalo := evalPsiSpline(sp, normRing)
	ring := make([]float64, M)
	for i := 0; i < M; i++ {
		a := math.Log(0.28) + llUnif[i]
		b := math.Log(0.72) + llHalo[i] - pr0[i]
		mx := math.Max(a, b)
		ring[i] = llNo[i] - (mx + math.Log(math.Exp(a-mx)+math.Exp(b-mx)))
	}
	nn := math.Max(norm(zbar), 1e-12)
	ubar := make([]float64, len(zbar))
	for i := range ubar {
		ubar[i] = zbar[i] / nn
	}
	cosv := matVecT(vm.mUnitBase, ubar)
	est := vm.openEst
	var kapO, lnO, khO, lnhO []float64
	if K >= 3 {
		kapO, lnO, khO, lnhO = est["kap3"], est["ln3"], est["kh3"], est["lnh3"]
	} else if K == 2 {
		kapO = make([]float64, M)
		khO = make([]float64, M)
		for i := 0; i < M; i++ {
			kapO[i] = 0.5 * (est["kap1"][i] + est["kap3"][i])
			khO[i] = 0.5 * (est["kh1"][i] + est["kh3"][i])
		}
		lnO = evalPsiSpline(sp, kapO)
		lnhO = evalPsiSpline(sp, khO)
	} else {
		kapO, lnO, khO, lnhO = est["kap1"], est["ln1"], est["kh1"], est["lnh1"]
	}
	llCO := make([]float64, M)
	llHO := make([]float64, M)
	for i := 0; i < M; i++ {
		llCO[i] = kapO[i]*cosv[i] - lnO[i]
		llHO[i] = khO[i]*cosv[i] - lnhO[i]
	}
	aM := math.Log(0.30)
	bM := math.Log(0.70/float64(M)) + logsumexp1d(llHO)
	mx = math.Max(aM, bM)
	llUMix := mx + math.Log(math.Exp(aM-mx)+math.Exp(bM-mx))
	centAll := make([]float64, M)
	centSelf := make([]float64, M)
	for i := 0; i < M; i++ {
		centAll[i] = llCO[i] - llUMix
		b := math.Log(0.70) + llHO[i]
		mx = math.Max(aM, b)
		centSelf[i] = llCO[i] - (mx + math.Log(math.Exp(aM-mx)+math.Exp(b-mx)))
	}
	return coh, ring, centAll, centSelf
}

func scoreKRROnePacket(kr *krrModel, X matrix) []float64 {
	Z := newMatrix(X.r, X.c)
	for i := 0; i < X.r; i++ {
		for j := 0; j < X.c; j++ {
			Z.set(i, j, (X.at(i, j)-kr.mu[j])/kr.sd[j])
		}
	}
	Zq := matMulT(Z, kr.pKRR)
	cross := matMulT(Zq, kr.zLM)
	Dq := newMatrix(Zq.r, kr.zLM.r)
	for i := 0; i < Zq.r; i++ {
		qn := dot(matrixRow(Zq, i), matrixRow(Zq, i))
		for j := 0; j < kr.zLM.r; j++ {
			ln := dot(matrixRow(kr.zLM, j), matrixRow(kr.zLM, j))
			Dq.set(i, j, math.Max(qn+ln-2*cross.at(i, j), 0))
		}
	}
	rbf := newMatrix(Dq.r, Dq.c)
	lap := newMatrix(Dq.r, Dq.c)
	for i, v := range Dq.a {
		rbf.a[i] = math.Exp(-v / kr.bw)
		lap.a[i] = math.Exp(-math.Sqrt(v / kr.bw))
	}
	fitRBF := matMul(rbf, kr.alphaRBF)
	fitLap := matMul(lap, kr.alphaLap)
	exR := matMul(rbf, kr.hRBF)
	exL := matMul(lap, kr.hLap)
	out := make([]float64, kr.alphaRBF.c)
	for i := 0; i < X.r; i++ {
		for j := 0; j < len(out); j++ {
			er, el := 0.0, 0.0
			for k := 0; k < Dq.c; k++ {
				er += rbf.at(i, k) * exR.at(i, k)
				el += lap.at(i, k) * exL.at(i, k)
			}
			vr := math.Max(1-er, 0)
			vl := math.Max(1-el, 0)
			out[j] += (0.45*fitRBF.at(i, j)/math.Sqrt(vr+0.08) + 0.55*fitLap.at(i, j)/math.Sqrt(vl+0.08)) / float64(X.r)
		}
	}
	return out
}

func EvaluateSelectiveDecision(knownProbabilities []float64, pU float64, presentSources []string, tauAbs, domRival, domU float64) map[string]any {
	M := len(presentSources)
	top := 0
	for i := 1; i < M; i++ {
		if knownProbabilities[i] > knownProbabilities[top] {
			top = i
		}
	}
	p1 := knownProbabilities[top]
	p2 := 0.0
	var runner any
	if M >= 2 {
		ri := 0
		if top == 0 {
			ri = 1
		}
		for i := ri + 1; i < M; i++ {
			if i != top && knownProbabilities[i] > knownProbabilities[ri] {
				ri = i
			}
		}
		p2 = knownProbabilities[ri]
		runner = presentSources[ri]
	}
	rivalRatio := p1 / math.Max(p2, 1e-12)
	uRatio := p1 / math.Max(pU, 1e-12)
	checks := map[string]any{"tau_abs": p1 >= tauAbs, "dom_rival": rivalRatio >= domRival, "dom_u": uRatio >= domU}
	decision := "reject"
	var predicted, reason, reasonZH any
	if checks["tau_abs"].(bool) && checks["dom_rival"].(bool) && checks["dom_u"].(bool) {
		decision = "accept"
		predicted = presentSources[top]
	} else if !checks["dom_u"].(bool) {
		reason = "outside_library_or_incompatible"
		reasonZH = fmt.Sprintf("首选与未知来源的概率比约为 %.3f 倍，未达到 %g 倍。无法据此断定模型在库外", uRatio, domU)
	} else if !checks["dom_rival"].(bool) {
		reason = "insufficient_margin_over_rival"
		reasonZH = fmt.Sprintf("首选与 %v 的概率比约为 %.3f 倍，未达到 %g 倍", runner, rivalRatio, domRival)
	} else {
		reason = "below_absolute_probability_floor"
		reasonZH = fmt.Sprintf("首选概率约为 %.2f%%，未达到 %g%%", p1*100, tauAbs*100)
	}
	return map[string]any{"decision": decision, "predicted_source": predicted, "reject_reason": reason, "reject_reason_zh": reasonZH, "top_candidate": presentSources[top], "absolute_probability": p1, "runner_up_candidate": runner, "runner_up_probability": p2, "unknown_probability": pU, "rival_dominance_ratio": rivalRatio, "unknown_dominance_ratio": uRatio, "decision_checks": checks, "thresholds": map[string]any{"tau_abs": tauAbs, "dom_rival": domRival, "dom_u": domU}}
}

func canonicalSequence(seq []int) []int {
	out := make([]int, 0, len(seq))
	for _, v := range seq {
		if v >= ValueMin && v <= ValueMax {
			out = append(out, v)
		}
	}
	return out
}
func lexLess(a, b []int) bool {
	n := minInt(len(a), len(b))
	for i := 0; i < n; i++ {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return len(a) < len(b)
}
func concatSlices(parts ...[]float64) []float64 { return appendVec(nil, parts...) }
func pairList(M int) ([][2]int, []int, []int) {
	p := make([][2]int, 0, M*(M-1)/2)
	a := make([]int, 0, cap(p))
	b := make([]int, 0, cap(p))
	for i := 0; i < M; i++ {
		for j := i + 1; j < M; j++ {
			p = append(p, [2]int{i, j})
			a = append(a, i)
			b = append(b, j)
		}
	}
	return p, a, b
}
func pairDifferences(v []int, a, b []int) []float64 {
	out := make([]float64, len(a))
	for i := range a {
		out[i] = float64(v[a[i]] - v[b[i]])
	}
	return out
}
func pairDifferencesF(v []float64, a, b []int) []float64 {
	out := make([]float64, len(a))
	for i := range a {
		out[i] = v[a[i]] - v[b[i]]
	}
	return out
}

func ScoreV6PortablePacket(sequences [][]int, decoded map[string]any, tauAbs, domRival, domU float64) (map[string]any, error) {
	bankValue, ok := decoded["_decoded_bank"]
	if !ok {
		return nil, errors.New("decoded bank is missing its internal decoded state")
	}
	d, ok := bankValue.(*decodedBank)
	if !ok {
		return nil, errors.New("invalid decoded bank state")
	}
	if len(sequences) == 0 {
		return nil, errors.New("Empty packet")
	}
	canon := make([][]int, len(sequences))
	for i, seq := range sequences {
		canon[i] = canonicalSequence(seq)
		if len(canon[i]) == 0 {
			return nil, fmt.Errorf("sequence %d has no values in [1,355]", i)
		}
	}
	sort.Slice(canon, func(i, j int) bool { return lexLess(canon[i], canon[j]) })
	K := len(canon)
	M := d.M
	if M < 2 {
		return nil, errors.New("portable scoring requires at least two known sources")
	}
	if len(d.pvs) < 5 || len(d.vmfs) < 6 {
		return nil, errors.New("portable bank must contain five PV and six vMF panels")
	}
	v1s := make([][]float64, 0, K)
	v2s := make([][]float64, 0, K)
	v3s := make([][]float64, 0, K)
	v4s := make([][]float64, 0, K)
	v5s := make([][]float64, 0, K)
	krrs := make([][]float64, 0, K)
	m14fs := make([][]float64, 0, K)
	cdfs := make([][]float64, 0, K)
	lexs := make([][]float64, 0, K)
	dgs := make([][]float64, 0, K)
	fulls := make([][]float64, 0, K)
	vms := make([][]float64, 0, K)
	geoms := make([][]float64, 0, K)
	etsIdx := make([][]int, 0, K)
	etsVal := make([][]float64, 0, K)
	opens := make([][]float64, 0, K)
	fhs := make([][]float64, 0, K)
	taboos := make([][]float64, 0, K)
	grams := make([][]float64, 0, K)
	nScalers := len(d.sref.scalers)
	hasB5 := len(d.sref.pairs) > 0 && nScalers == 5
	hasB6 := len(d.sref.pairs) > 0 && nScalers == 6
	plSum := make([]float64, M)
	plPopSum := 0.0
	for _, seq := range canon {
		p := extractPurePortableTuple(seq)
		far := extractARFisherFromState(precomputeARState(p.arr), d.arB0, d.arA0, d.arMBase)
		fc, fl, ow := extractWindowedCDFLexOrders(p.arr, p.order, p.marg99, d.hazard)
		csMean := make([]float64, M)
		psMean := 0.0
		for _, o := range ow {
			cs, ps, err := scorePLRankOnePortable(d.rvCoefs, d.rvShared, o)
			if err != nil {
				return nil, err
			}
			for j, v := range cs {
				csMean[j] += v / float64(len(ow))
			}
			psMean += ps / float64(len(ow))
		}
		for j := range plSum {
			plSum[j] += csMean[j]
		}
		plPopSum += psMean
		v1s = append(v1s, fc[:195])
		v2s = append(v2s, concatSlices(fl, fc[96:195], p.ffreq))
		v3s = append(v3s, far)
		v4s = append(v4s, concatSlices(p.f1497, p.fchunk))
		v5s = append(v5s, concatSlices(fc, p.fdyn, p.fgeom, p.fpl))
		krrs = append(krrs, concatSlices(far[:1088], p.f1497, fc, p.fgeom))
		m14fs = append(m14fs, concatSlices(p.f1497, p.ffreq))
		cdfs = append(cdfs, fc)
		lexs = append(lexs, fl)
		dgs = append(dgs, concatSlices(p.fdyn, p.fgeom))
		fulls = append(fulls, concatSlices(fc, p.fpl, p.fh))
		vms = append(vms, concatSlices(p.f1497, p.fchunk[355:]))
		geoms = append(geoms, p.fgeom)
		etsIdx = append(etsIdx, p.etIdx)
		etsVal = append(etsVal, p.etVal)
		if hasB5 {
			opens = append(opens, extractSiblingOpen(p.arr, d.hazard))
		}
		if hasB6 {
			fhs = append(fhs, p.fh)
			taboos = append(taboos, extractTabooFast(p.arr))
			grams = append(grams, extractSeqGrammar(p.arr))
		}
	}
	plGain := make([]float64, M)
	for i := range plGain {
		plGain[i] = plSum[i] - plPopSum
	}
	Xcdf := stackRows(cdfs)
	Xv3 := stackRows(v3s)
	XB := stackRows(dgs)
	XC := stackRows(fulls)
	XL := stackRows(lexs)
	XM := stackRows(vms)
	Xgeom := stackRows(geoms)
	X14f := stackRows(m14fs)
	pairs, pFirst, pSecond := pairList(M)
	m1, c1 := scorePVOnePacket(&d.pvs[0], stackRows(v1s))
	m2, c2 := scorePVOnePacket(&d.pvs[1], stackRows(v2s))
	m3, c3 := scorePVOnePacket(&d.pvs[2], Xv3)
	m4, c4 := scorePVOnePacket(&d.pvs[3], stackRows(v4s))
	m5, c5 := scorePVOnePacket(&d.pvs[4], stackRows(v5s))
	mpl := pairDifferencesF(plGain, pFirst, pSecond)
	krs := scoreKRROnePacket(&d.kr, stackRows(krrs))
	medKR := median(krs)
	krz := make([]float64, M)
	ksd := math.Max(std(krs), 0.12)
	for i, v := range krs {
		krz[i] = (v - medKR) / ksd
	}
	mkr := pairDifferencesF(krz, pFirst, pSecond)
	vInputs := []matrix{Xv3, selectRows(Xcdf, stableCDFCols), XB, XC, XL, XM}
	cohTot := make([]float64, M)
	rngTot := make([]float64, M)
	centAll := make([]float64, M)
	centSelf := make([]float64, M)
	for i := 0; i < 6; i++ {
		co, ri, ca, cs := scoreVMFOnePacket(&d.vmfs[i], vInputs[i])
		w := vmfWeights6[i]
		for j := 0; j < M; j++ {
			cohTot[j] += w * co[j]
			rngTot[j] += w * ri[j]
			centAll[j] += w * ca[j]
			centSelf[j] += w * cs[j]
		}
	}
	b4Covered := make(map[[2]int]bool)
	for _, p := range d.sref.pairs {
		b4Covered[[2]int{p.a, p.b}] = true
	}
	rVMF0 := make([]float64, M)
	for i, v := range cohTot {
		rVMF0[i] = gammaCondVMF * v
	}
	rVMF := append([]float64(nil), rVMF0...)
	if len(d.ref.pairs) > 0 {
		q0 := make([]float64, M)
		lse := logsumexp1d(rVMF0)
		for i, v := range rVMF0 {
			q0[i] = math.Exp(v - lse)
		}
		adj := make([]float64, M)
		zc := make([]float64, Xcdf.c)
		zg := make([]float64, Xgeom.c)
		for i := 0; i < K; i++ {
			for j := 0; j < Xcdf.c; j++ {
				zc[j] += (Xcdf.at(i, j) - d.ref.muC[j]) / d.ref.scC[j] / float64(K)
			}
			for j := 0; j < Xgeom.c; j++ {
				zg[j] += (Xgeom.at(i, j) - d.ref.muG[j]) / d.ref.scG[j] / float64(K)
			}
		}
		zsub := make([]float64, len(subliminalCols))
		for i, c := range subliminalCols {
			zsub[i] = zc[c]
		}
		zmg := make([]float64, 0, len(macroCols)+len(zg))
		for _, c := range macroCols {
			zmg = append(zmg, zc[c])
		}
		zmg = append(zmg, zg...)
		for _, pm := range d.ref.pairs {
			a, b := pm.a, pm.b
			if b4Covered[[2]int{a, b}] || q0[a]+q0[b] < 0.01 {
				continue
			}
			etSum := 0.0
			if len(pm.wMap) > 0 {
				for k := 0; k < K; k++ {
					for i, idx := range etsIdx[k] {
						if w, ok := pm.wMap[idx]; ok {
							etSum += etsVal[k][i] * w
						}
					}
				}
			}
			etsc := etSum/float64(K) - pm.emid
			dm1 := make([]float64, len(zsub))
			dm2 := make([]float64, len(zmg))
			for i := range dm1 {
				dm1[i] = zsub[i] - pm.m1[i]
			}
			for i := range dm2 {
				dm2[i] = zmg[i] - pm.m2[i]
			}
			s1 := 0.55*dot(dm1, pm.w1) + 0.45*etsc
			s2 := dot(dm2, pm.w2)
			q2 := []float64{s1, s2}
			lla, llb := 0.0, 0.0
			for i := 0; i < 2; i++ {
				vk := pm.var2[i] / float64(K)
				da := q2[i] - pm.muA[i]
				db := q2[i] - pm.muB[i]
				lla += da * da / vk
				llb += db * db / vk
			}
			lla *= -0.5
			llb *= -0.5
			lam := math.Max(-siblingClip, math.Min(siblingClip, alphaSibling*pm.rel*(lla-llb)))
			adj[a] += q0[b] * lam
			adj[b] -= q0[a] * lam
		}
		for i := range rVMF {
			rVMF[i] = rVMF0[i] + adj[i]
		}
	}
	b4Pair := newMatrix(M, M)
	if len(d.sref.pairs) > 0 {
		kgain := float64(K) / (1 + float64(K-1)*0.12)
		var rawBlocks []matrix
		if hasB6 && len(d.sref.scalers[0].mu) == 96 {
			rawBlocks = []matrix{selectRows(Xcdf, func() []int {
				o := make([]int, 96)
				for i := range o {
					o[i] = i
				}
				return o
			}()), selectRows(Xcdf, stableCDFCols), sliceMatrixCols(X14f, 355, 1497), X14f, stackRows(taboos), stackRows(grams)}
		} else if hasB6 {
			rawBlocks = []matrix{Xcdf, concatMatrices(stackRows(fhs), Xgeom), X14f, XL, stackRows(taboos), stackRows(grams)}
		} else if nScalers == 4 && len(d.sref.scalers[0].mu) == 96 {
			rawBlocks = []matrix{selectRows(Xcdf, firstNInts(96)), selectRows(Xcdf, stableCDFCols), sliceMatrixCols(X14f, 355, 1497), X14f}
		} else if hasB5 {
			rawBlocks = []matrix{selectRows(Xcdf, firstNInts(96)), Xcdf, concatMatrices(sliceMatrixCols(X14f, 0, 355), sliceMatrixCols(X14f, 1497, X14f.c)), XL, stackRows(opens)}
		} else {
			rawBlocks = []matrix{Xcdf, XB, X14f, XL}
		}
		if len(rawBlocks) != len(d.sref.scalers) {
			return nil, errors.New("sibling refiner block/scaler mismatch")
		}
		zbars := make([][]float64, len(rawBlocks))
		for bi, X := range rawBlocks {
			sc := d.sref.scalers[bi]
			if X.c != len(sc.mu) || X.c != len(sc.sc) {
				return nil, fmt.Errorf("sibling block %d feature dimension mismatch", bi)
			}
			Z := newMatrix(X.r, X.c)
			for i := 0; i < X.r; i++ {
				for j := 0; j < X.c; j++ {
					Z.set(i, j, (X.at(i, j)-sc.mu[j])/sc.sc[j])
				}
			}
			if len(sc.dmp) > 0 {
				proj := matMulT(Z, sc.uc)
				for i := 0; i < proj.r; i++ {
					for j := 0; j < proj.c; j++ {
						proj.a[i*proj.c+j] *= sc.dmp[j]
					}
				}
				back := matMul(proj, sc.uc)
				for i := range Z.a {
					Z.a[i] -= back.a[i]
				}
			}
			zbars[bi] = matrixColMean(Z)
		}
		for _, pm := range d.sref.pairs {
			etsc := 0.0
			if len(pm.wMap) > 0 {
				etSum := 0.0
				for k := 0; k < K; k++ {
					for i, idx := range etsIdx[k] {
						if w, ok := pm.wMap[idx]; ok {
							etSum += etsVal[k][i] * w
						}
					}
				}
				etsc = etSum/float64(K) - pm.emidS
			}
			tot := etsc + pm.bias
			for bi := range zbars {
				if len(pm.ws) <= bi || len(pm.mids) <= bi {
					return nil, errors.New("sibling pair has too few block weights")
				}
				diff := make([]float64, len(zbars[bi]))
				for i := range diff {
					diff[i] = zbars[bi][i] - pm.mids[bi][i]
				}
				tot += dot(diff, pm.ws[bi])
			}
			llr := math.Max(-9.5, math.Min(9.5, pm.rel*kgain*tot))
			b4Pair.set(pm.a, pm.b, llr)
			b4Pair.set(pm.b, pm.a, -llr)
		}
	}
	mvmf := pairDifferencesF(rVMF, pFirst, pSecond)
	columns := [][]float64{m1, c1, m2, c2, m3, c3, m4, c4, m5, c5, mpl, mvmf, mkr}
	F := newMatrix(len(pairs), 13)
	for i := 0; i < len(pairs); i++ {
		for j := 0; j < 13; j++ {
			F.set(i, j, columns[j][i])
		}
	}
	var thUse []float64
	var tauUse float64
	if K >= 3 {
		thUse = d.theta3
		tauUse = d.tau3
	} else if K == 2 {
		thUse = make([]float64, len(d.theta1))
		for i := range thUse {
			thUse[i] = 0.45*d.theta1[i] + 0.55*d.theta3[i]
		}
		tauUse = d.tau2
	} else {
		thUse = d.theta1
		tauUse = d.tau1
	}
	if len(thUse) != 13 {
		return nil, errors.New("pair theta must have length 13")
	}
	pairLogits := make([]float64, len(pairs))
	for i := range pairs {
		pairLogits[i] = dot(matrixRow(F, i), thUse)
	}
	Lmat := newMatrix(M, M)
	for i, p := range pairs {
		Lmat.set(p[0], p[1], pairLogits[i])
		Lmat.set(p[1], p[0], -pairLogits[i])
	}
	for _, pm := range d.sref.pairs {
		a, b := pm.a, pm.b
		if pm.rel >= 0.70 {
			var pidx int
			sign := 1.0
			if a < b {
				pidx = a*M - a*(a+1)/2 + (b - a - 1)
			} else {
				pidx = b*M - b*(b+1)/2 + (a - b - 1)
				sign = -1
			}
			ld := 0.0
			for j := 0; j < 13; j++ {
				ld += F.at(pidx, j) * debiasedSibMask[j] * thUse[j]
			}
			ld *= sign
			lo := 0.25*ld + 1.20*b4Pair.at(a, b)
			Lmat.set(a, b, lo)
			Lmat.set(b, a, -lo)
		} else {
			boost := b4Pair.at(a, b)
			Lmat.a[a*M+b] += boost
			Lmat.a[b*M+a] -= boost
		}
	}
	rawCond := make([]float64, M)
	for i := 0; i < M; i++ {
		neg := make([]float64, M)
		for j := 0; j < M; j++ {
			neg[j] = -Lmat.at(i, j)
		}
		rawCond[i] = -logsumexp1d(neg)
	}
	scaledCond := make([]float64, M)
	for i, v := range rawCond {
		scaledCond[i] = tauUse * v
	}
	lseCond := logsumexp1d(scaledCond)
	logQ := make([]float64, M)
	for i, v := range scaledCond {
		logQ[i] = v - lseCond
	}
	top := 0
	for i := 1; i < M; i++ {
		if scaledCond[i] > scaledCond[top] {
			top = i
		}
	}
	piUnknown := 0.5
	logPriorOdds := math.Log((1 - piUnknown) / piUnknown)
	nTop := d.vmfs[3].effN[top]
	sizeScale := nTop / (nTop + 4.5)
	lbfCoh := math.Max(0.76*(logsumexp1d(cohTot)-math.Log(float64(M))), -3.60)
	tauRing, wKRR, krrFlr, centThr := 0.44*sizeScale, 1.30, 0.10, 0.54*sizeScale
	if K >= 3 {
		tauRing, wKRR, krrFlr, centThr = 1.06*sizeScale, 2.20, 0.12, 1.48*sizeScale
	} else if K == 2 {
		tauRing, wKRR, krrFlr, centThr = 0.75*sizeScale, 1.75, 0.11, 1.01*sizeScale
	}
	lbfRing := 0.85*(rngTot[top]-tauRing) + wKRR*(krs[top]-krrFlr)
	centLSE := logsumexp1d(centAll) - math.Log(float64(M))
	lbfCent := 0.45 * (0.45*centLSE + 0.55*centSelf[top] - centThr)
	lbfKnown := 0.44*lbfCoh + 0.44*lbfRing + 0.12*lbfCent + logPriorOdds
	logAddExp0 := func(v float64) float64 {
		if v > 0 {
			return v + math.Log1p(math.Exp(-v))
		}
		return math.Log1p(math.Exp(v))
	}
	logPU := -logAddExp0(lbfKnown)
	logPKnown := -logAddExp0(-lbfKnown)
	joint := make([]float64, M+1)
	for i := 0; i < M; i++ {
		joint[i] = logPKnown + logQ[i]
	}
	joint[M] = logPU
	lj := logsumexp1d(joint)
	probs := make([]float64, M+1)
	ps := 0.0
	for i, v := range joint {
		probs[i] = math.Exp(v - lj)
		ps += probs[i]
	}
	for i := range probs {
		probs[i] /= ps
	}
	known := probs[:M]
	pu := probs[M]
	cond := make([]float64, M)
	cs := 0.0
	for i, v := range logQ {
		cond[i] = math.Exp(v)
		cs += cond[i]
	}
	for i := range cond {
		cond[i] /= cs
	}
	out := map[string]any{"known_probabilities": known, "unknown_probability": pu, "conditional_probabilities": cond, "raw_scores": scaledCond}
	for k, v := range EvaluateSelectiveDecision(known, pu, d.presentSources, tauAbs, domRival, domU) {
		out[k] = v
	}
	return out, nil
}

func firstNInts(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i
	}
	return out
}
func sliceMatrixCols(m matrix, lo, hi int) matrix {
	out := newMatrix(m.r, hi-lo)
	for i := 0; i < m.r; i++ {
		copy(out.a[i*out.c:(i+1)*out.c], m.a[i*m.c+lo:i*m.c+hi])
	}
	return out
}
