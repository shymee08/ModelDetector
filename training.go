package modeldetector

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"gonum.org/v1/gonum/mat"
)

const (
	trDimension           = 355
	trETOrigDim           = 148745
	trETExtDim            = 178622
	trPLHazardAlpha       = 20.0
	trPLHazardIters       = 40
	trPLRankL2            = 1.0 / 355.0
	trRegSource           = 0.20
	trRegPrompt           = 0.50
	trRegPairPrompt       = 1.00
	trRegEffort           = 0.25
	trSiblingCosThreshold = 0.35
	trSiblingMinShared    = 4
)

var trNonlowEfforts = []string{"medium", "high", "xhigh", "max", "ultra"}
var trValidEfforts = map[string]bool{"low": true, "medium": true, "high": true, "xhigh": true, "max": true, "ultra": true, "unknown": true}
var trVMFWeights = []float64{0.22, 0.15, 0.15, 0.15, 0.16, 0.17}
var trDebiasedSibMask = []float64{1, 1, 0, 0, 0, 0, 1, 1, 0, 0, 1, 1, 0}

// ReadRows reads a reference JSONL file using bank_builder.py's admission rules.
// A missing file is an empty input, not an error. Invalid JSON and missing text
// are reported instead of being silently enrolled.
func ReadRows(path string) ([]map[string]any, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return []map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()

	out := make([]map[string]any, 0)
	s := bufio.NewScanner(f)
	s.Buffer(make([]byte, 64*1024), 64*1024*1024)
	lineNo := 0
	for s.Scan() {
		lineNo++
		if len(bytes.TrimSpace(s.Bytes())) == 0 {
			continue
		}
		var row map[string]any
		dec := json.NewDecoder(bytes.NewReader(s.Bytes()))
		dec.UseNumber()
		if err := dec.Decode(&row); err != nil {
			return nil, fmt.Errorf("decode JSONL line %d: %w", lineNo, err)
		}
		if valid, ok := row["strict_valid"]; ok && !trBool(valid) {
			continue
		}
		text, ok := row["text"].(string)
		if !ok {
			return nil, fmt.Errorf("JSONL line %d: text must be a string", lineNo)
		}
		numbers := trParseNumbers(text)
		if len(numbers) < 20 {
			continue
		}
		counts := make([]int, trDimension)
		for _, n := range numbers {
			counts[n-1]++
		}
		row["numbers"] = numbers
		row["counts"] = counts
		out = append(out, row)
	}
	if err := s.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func trBool(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		b, _ := strconv.ParseBool(x)
		return b
	case json.Number:
		f, _ := x.Float64()
		return f != 0
	case float64:
		return x != 0
	default:
		return v != nil
	}
}

var trDecimalZeroes = [...]rune{
	0x0030, 0x0660, 0x06f0, 0x07c0, 0x0966, 0x09e6, 0x0a66, 0x0ae6,
	0x0b66, 0x0be6, 0x0c66, 0x0ce6, 0x0d66, 0x0de6, 0x0e50, 0x0ed0,
	0x0f20, 0x1040, 0x1090, 0x17e0, 0x1810, 0x1946, 0x19d0, 0x1a80,
	0x1a90, 0x1b50, 0x1bb0, 0x1c40, 0x1c50, 0xa620, 0xa8d0, 0xa900,
	0xa9d0, 0xa9f0, 0xaa50, 0xabf0, 0xff10, 0x104a0, 0x10d30, 0x11066,
	0x110f0, 0x11136, 0x111d0, 0x112f0, 0x11450, 0x114d0, 0x11650, 0x116c0,
	0x11730, 0x118e0, 0x11950, 0x11c50, 0x11d50, 0x11da0, 0x11f50, 0x16a60,
	0x16ac0, 0x16b50, 0x1d7ce, 0x1d7d8, 0x1d7e2, 0x1d7ec, 0x1d7f6,
	0x1e140, 0x1e2f0, 0x1e4f0, 0x1e950, 0x1fbf0,
}

func trDecimalDigit(r rune) (int, bool) {
	for _, zero := range trDecimalZeroes {
		if r >= zero && r <= zero+9 {
			return int(r - zero), true
		}
	}
	return 0, false
}

// trParseNumbers is fingerprint.parse_numbers: digit runs are split only by
// alphabetic separators, out-of-range values are omitted, and the longest run
// is selected. Unicode letters/digits follow Python's Unicode predicates.
func trParseNumbers(text string) []int {
	type span struct{ start, end, value int }
	spans := make([]span, 0)
	runes := []rune(text)
	for i := 0; i < len(runes); {
		if _, ok := trDecimalDigit(runes[i]); !ok {
			i++
			continue
		}
		st := i
		v := 0
		for i < len(runes) {
			d, ok := trDecimalDigit(runes[i])
			if !ok {
				break
			}
			if v <= (math.MaxInt-d)/10 {
				v = v*10 + d
			} else {
				v = math.MaxInt
			}
			i++
		}
		spans = append(spans, span{st, i, v})
	}
	best, cur := []int{}, []int{}
	prevEnd := 0
	flush := func() {
		if len(cur) > len(best) {
			best = append(best[:0], cur...)
		}
	}
	for _, sp := range spans {
		alpha := false
		for _, r := range runes[prevEnd:sp.start] {
			if unicode.IsLetter(r) {
				alpha = true
				break
			}
		}
		if len(cur) > 0 && alpha {
			flush()
			cur = []int{}
		}
		if sp.value >= 1 && sp.value <= 355 {
			cur = append(cur, sp.value)
		}
		prevEnd = sp.end
	}
	flush()
	return append([]int(nil), best...)
}

func trString(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

func trInts(v any) ([]int, error) {
	switch x := v.(type) {
	case []int:
		return append([]int(nil), x...), nil
	case []any:
		out := make([]int, len(x))
		for i, e := range x {
			switch n := e.(type) {
			case json.Number:
				q, err := n.Int64()
				if err != nil {
					return nil, err
				}
				out[i] = int(q)
			case float64:
				out[i] = int(n)
			case int:
				out[i] = n
			case int64:
				out[i] = int(n)
			default:
				return nil, fmt.Errorf("element %d is not an integer", i)
			}
		}
		return out, nil
	default:
		return nil, fmt.Errorf("expected an integer array, got %T", v)
	}
}

// BuildBank reproduces bank_builder.build_bank, including model metadata,
// held-out rejection, single-model fallback and the full v6 portable fit.
func BuildBank(rows []map[string]any) (map[string]any, error) {
	for _, row := range rows {
		switch trString(row["split"]) {
		case "calibration", "test", "additional_test":
			return nil, errors.New("held-out rows must not enter the reference bank")
		}
	}
	modelIDs := make([]string, 0)
	seen := make(map[string]bool)
	for _, row := range rows {
		source, ok := row["source"]
		if !ok {
			return nil, errors.New("reference row is missing source")
		}
		id := trString(source)
		if !seen[id] {
			seen[id] = true
			modelIDs = append(modelIDs, id)
		}
	}
	entries := make([]any, 0, len(modelIDs))
	providersSet := make(map[string]bool)
	for _, row := range rows {
		if p := trString(row["provider"]); p != "" {
			providersSet[p] = true
		}
	}
	for _, id := range modelIDs {
		pooled := make([]int, trDimension)
		conditions := make(map[string]int)
		responses, validNumbers := 0, 0
		var familyID, familyName any
		for ri, row := range rows {
			if trString(row["source"]) != id {
				continue
			}
			responses++
			nums, err := trInts(row["numbers"])
			if err != nil {
				return nil, fmt.Errorf("row %d numbers: %w", ri, err)
			}
			validNumbers += len(nums)
			counts, err := trInts(row["counts"])
			if err != nil {
				return nil, fmt.Errorf("row %d counts: %w", ri, err)
			}
			if len(counts) != trDimension {
				return nil, fmt.Errorf("row %d counts has length %d, want 355", ri, len(counts))
			}
			for j, n := range counts {
				pooled[j] += n
			}
			cond := trString(row["condition_id"])
			if cond == "" {
				cond = "default"
			}
			conditions[cond]++
			if responses == 1 {
				familyID = row["family_id"]
				if familyID == nil || trString(familyID) == "" {
					familyID = row["bank_id"]
				}
				familyName = row["family_name"]
			}
		}
		entries = append(entries, map[string]any{
			"id": id, "display_name": id, "family": familyID,
			"family_name": familyName, "response_count": responses,
			"valid_number_count": validNumbers, "conditions": conditions,
			"counts": pooled,
		})
	}
	providers := make([]string, 0, len(providersSet))
	for p := range providersSet {
		providers = append(providers, p)
	}
	sort.Strings(providers)
	builtAt := time.Now().UTC().Format("2006-01-02T15:04:05.999999+00:00")
	scope := "Reference outputs enrolled for the listed model labels (open-set U calibrated)."
	if len(modelIDs) < 2 {
		cal := make(map[string]any)
		for _, k := range []string{"1", "2", "3"} {
			cal[k] = map[string]any{"beta": 1.0, "cv_accuracy": nil, "cv_correct": 0, "cv_samples": 0, "cv_nll": nil, "fallback": true}
		}
		return map[string]any{
			"schema": "single-model-subbank-v6", "built_at": builtAt,
			"method":              map[string]any{"name": "Single-Model Subbank (Unified Bank uses Absolute-Dominance v6)", "range": []int{1, 355}, "alpha": 0.5},
			"recommended_queries": 3, "minimum_valid_numbers": 80,
			"source_scope": scope, "providers": providers, "models": entries, "calibration": cal,
		}, nil
	}
	portable, cal, err := trFitV6PortableBank(rows, modelIDs)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"schema": "absolute-dominance-v6-bank", "built_at": builtAt,
		"method": map[string]any{
			"name": "Absolute-Dominance v6", "range": []int{1, 355}, "alpha": 0.5,
			"parser":         "longest digit run; alphabetic separators split runs; retain values 1..355",
			"response_score": "windowed 325-token cdf225/lex1065/PL + AR-Fisher + 5 dual-debiased Cauchy-Woodbury pair views + 6-channel heteroscedastic guard-ring vMF + landmark multimodal KRR + sparse ET/Block-4 sibling experts",
			"aggregation":    "K-adaptive log-Bayes-factor + median/variance-discounted pairwise tournament",
			"probability":    "joint posterior over [Known_1..M, U] with absolute-probability and dominance selective abstention",
		},
		"recommended_queries": 3, "minimum_valid_numbers": 80,
		"source_scope": scope, "providers": providers, "models": entries,
		"v6_portable": portable, "calibration": cal,
	}, nil
}

// ---- Portable tensor codec (little-endian, NumPy-compatible) ----

func trPackF64(v []float64) string {
	b := make([]byte, 8*len(v))
	for i, x := range v {
		binary.LittleEndian.PutUint64(b[i*8:], math.Float64bits(x))
	}
	return base64.StdEncoding.EncodeToString(b)
}

func trPackF32(v []float64) map[string]any {
	b := make([]byte, 4*len(v))
	for i, x := range v {
		binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(float32(x)))
	}
	return map[string]any{"f32": base64.StdEncoding.EncodeToString(b)}
}

func trUnpackF64(v any) []float64 {
	var b []byte
	if m, ok := v.(map[string]any); ok {
		b, _ = base64.StdEncoding.DecodeString(trString(m["f32"]))
		out := make([]float64, len(b)/4)
		for i := range out {
			out[i] = float64(math.Float32frombits(binary.LittleEndian.Uint32(b[i*4:])))
		}
		return out
	}
	b, _ = base64.StdEncoding.DecodeString(trString(v))
	out := make([]float64, len(b)/8)
	for i := range out {
		out[i] = math.Float64frombits(binary.LittleEndian.Uint64(b[i*8:]))
	}
	return out
}

func trPackI32(v []int) string {
	b := make([]byte, 4*len(v))
	for i, x := range v {
		binary.LittleEndian.PutUint32(b[i*4:], uint32(int32(x)))
	}
	return base64.StdEncoding.EncodeToString(b)
}

func trPackMat(m *trMat, bits int) map[string]any {
	obj := map[string]any{"shape": []int{m.r, m.c}}
	if bits == 8 {
		obj["bits"] = 8
	}
	if m.r == 0 || m.c == 0 {
		obj["scales"], obj["data"] = "", ""
		return obj
	}
	denom := float64(32767)
	if bits == 8 {
		denom = 127
	}
	scales := make([]float64, m.r)
	qbytes := make([]byte, 0, m.r*m.c*2)
	for i := 0; i < m.r; i++ {
		mx := 0.0
		for j := 0; j < m.c; j++ {
			mx = math.Max(mx, math.Abs(m.a[i*m.c+j]))
		}
		scales[i] = float64(float32(mx / denom))
	}
	obj["scales"] = trPackF32(scales)["f32"]
	for i := 0; i < m.r; i++ {
		s := scales[i]
		if s == 0 {
			s = 1
		}
		for j := 0; j < m.c; j++ {
			q := int64(math.RoundToEven(m.a[i*m.c+j] / s))
			if scales[i] == 0 {
				q = 0
			}
			q = max(-int64(denom), min(int64(denom), q))
			if bits == 8 {
				qbytes = append(qbytes, byte(int8(q)))
			} else {
				var b [2]byte
				binary.LittleEndian.PutUint16(b[:], uint16(int16(q)))
				qbytes = append(qbytes, b[:]...)
			}
		}
	}
	obj["data"] = base64.StdEncoding.EncodeToString(qbytes)
	return obj
}

func trUnpackMat(obj map[string]any) *trMat {
	sh := obj["shape"].([]int)
	r, c := sh[0], sh[1]
	out := trNewMat(r, c)
	if r == 0 || c == 0 {
		return out
	}
	sc := trUnpackF64(map[string]any{"f32": obj["scales"]})
	raw, _ := base64.StdEncoding.DecodeString(trString(obj["data"]))
	bits := 16
	if b, ok := obj["bits"]; ok {
		bits = int(b.(int))
	}
	for i := 0; i < r; i++ {
		for j := 0; j < c; j++ {
			var q float64
			if bits == 8 {
				q = float64(int8(raw[i*c+j]))
			} else {
				q = float64(int16(binary.LittleEndian.Uint16(raw[2*(i*c+j):])))
			}
			out.a[i*c+j] = q * sc[i]
		}
	}
	return out
}

// ---- Small dense matrix layer; decompositions use gonum ----

type trMat struct {
	r, c int
	a    []float64
}

func trNewMat(r, c int) *trMat { return &trMat{r: r, c: c, a: make([]float64, r*c)} }
func trMatFromRows(rows [][]float64) *trMat {
	if len(rows) == 0 {
		return trNewMat(0, 0)
	}
	m := trNewMat(len(rows), len(rows[0]))
	for i := range rows {
		copy(m.a[i*m.c:(i+1)*m.c], rows[i])
	}
	return m
}
func (m *trMat) clone() *trMat {
	o := trNewMat(m.r, m.c)
	copy(o.a, m.a)
	return o
}
func (m *trMat) at(i, j int) float64     { return m.a[i*m.c+j] }
func (m *trMat) set(i, j int, x float64) { m.a[i*m.c+j] = x }
func (m *trMat) row(i int) []float64     { return m.a[i*m.c : (i+1)*m.c] }
func (m *trMat) T() *trMat {
	o := trNewMat(m.c, m.r)
	for i := 0; i < m.r; i++ {
		for j := 0; j < m.c; j++ {
			o.a[j*o.c+i] = m.a[i*m.c+j]
		}
	}
	return o
}
func trEye(n int) *trMat {
	m := trNewMat(n, n)
	for i := 0; i < n; i++ {
		m.a[i*n+i] = 1
	}
	return m
}
func trRows(m *trMat, ix []int) *trMat {
	o := trNewMat(len(ix), m.c)
	for i, k := range ix {
		copy(o.row(i), m.row(k))
	}
	return o
}
func trCols(m *trMat, ix []int) *trMat {
	o := trNewMat(m.r, len(ix))
	for i := 0; i < m.r; i++ {
		for j, k := range ix {
			o.a[i*o.c+j] = m.a[i*m.c+k]
		}
	}
	return o
}
func trSliceCols(m *trMat, lo, hi int) *trMat {
	ix := make([]int, hi-lo)
	for i := range ix {
		ix[i] = lo + i
	}
	return trCols(m, ix)
}
func trHCat(ms ...*trMat) *trMat {
	r, c := 0, 0
	for _, m := range ms {
		r = m.r
		c += m.c
	}
	o := trNewMat(r, c)
	for i := 0; i < r; i++ {
		off := 0
		for _, m := range ms {
			copy(o.a[i*c+off:i*c+off+m.c], m.row(i))
			off += m.c
		}
	}
	return o
}
func trVCat(ms ...*trMat) *trMat {
	c, r := ms[0].c, 0
	for _, m := range ms {
		r += m.r
	}
	o := trNewMat(r, c)
	off := 0
	for _, m := range ms {
		copy(o.a[off:], m.a)
		off += len(m.a)
	}
	return o
}
func trMul(a, b *trMat) *trMat {
	o := trNewMat(a.r, b.c)
	for i := 0; i < a.r; i++ {
		for k := 0; k < a.c; k++ {
			x := a.a[i*a.c+k]
			if x == 0 {
				continue
			}
			for j := 0; j < b.c; j++ {
				o.a[i*o.c+j] += x * b.a[k*b.c+j]
			}
		}
	}
	return o
}
func trMulT(a, b *trMat) *trMat { return trMul(a, b.T()) }
func trTMul(a, b *trMat) *trMat { return trMul(a.T(), b) }
func trMulVec(a *trMat, x []float64) []float64 {
	o := make([]float64, a.r)
	for i := 0; i < a.r; i++ {
		for j := 0; j < a.c; j++ {
			o[i] += a.a[i*a.c+j] * x[j]
		}
	}
	return o
}
func trTMulVec(a *trMat, x []float64) []float64 {
	o := make([]float64, a.c)
	for i := 0; i < a.r; i++ {
		for j := 0; j < a.c; j++ {
			o[j] += a.a[i*a.c+j] * x[i]
		}
	}
	return o
}
func (m *trMat) scaleRows(w []float64) *trMat {
	o := m.clone()
	for i := 0; i < o.r; i++ {
		for j := 0; j < o.c; j++ {
			o.a[i*o.c+j] *= w[i]
		}
	}
	return o
}
func trScaleCols(m *trMat, w []float64) *trMat {
	o := m.clone()
	for i := 0; i < o.r; i++ {
		for j := 0; j < o.c; j++ {
			o.a[i*o.c+j] *= w[j]
		}
	}
	return o
}
func (m *trMat) addDiag(x float64) *trMat {
	o := m.clone()
	for i := 0; i < min(o.r, o.c); i++ {
		o.a[i*o.c+i] += x
	}
	return o
}
func (m *trMat) meanCols() []float64 {
	o := make([]float64, m.c)
	if m.r == 0 {
		return o
	}
	for i := 0; i < m.r; i++ {
		for j := 0; j < m.c; j++ {
			o[j] += m.a[i*m.c+j]
		}
	}
	for j := range o {
		o[j] /= float64(m.r)
	}
	return o
}
func trMeansByClass(x *trMat, y []int, classes int) *trMat {
	o, n := trNewMat(classes, x.c), make([]int, classes)
	for i, c := range y {
		n[c]++
		for j := 0; j < x.c; j++ {
			o.a[c*x.c+j] += x.a[i*x.c+j]
		}
	}
	for c := 0; c < classes; c++ {
		if n[c] > 0 {
			for j := 0; j < x.c; j++ {
				o.a[c*x.c+j] /= float64(n[c])
			}
		}
	}
	return o
}
func trSubsetIndices(y []int, classes int) [][]int {
	o := make([][]int, classes)
	for i, c := range y {
		o[c] = append(o[c], i)
	}
	return o
}
func trVecSub(a, b []float64) []float64 {
	o := make([]float64, len(a))
	for i := range a {
		o[i] = a[i] - b[i]
	}
	return o
}
func trVecAdd(a, b []float64) []float64 {
	o := make([]float64, len(a))
	for i := range a {
		o[i] = a[i] + b[i]
	}
	return o
}
func trVecScale(a []float64, s float64) []float64 {
	o := make([]float64, len(a))
	for i := range a {
		o[i] = a[i] * s
	}
	return o
}
func trDot(a, b []float64) float64 {
	s := 0.0
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}
func trNorm(a []float64) float64 { return math.Sqrt(trDot(a, a)) }
func trMean(a []float64) float64 {
	if len(a) == 0 {
		return 0
	}
	s := 0.0
	for _, x := range a {
		s += x
	}
	return s / float64(len(a))
}
func trVar(a []float64) float64 {
	if len(a) == 0 {
		return 0
	}
	mu := trMean(a)
	s := 0.0
	for _, x := range a {
		d := x - mu
		s += d * d
	}
	return s / float64(len(a))
}
func trMedian(a []float64) float64 {
	if len(a) == 0 {
		return math.NaN()
	}
	b := append([]float64(nil), a...)
	sort.Float64s(b)
	n := len(b)
	if n%2 == 1 {
		return b[n/2]
	}
	return .5 * (b[n/2-1] + b[n/2])
}
func trLogSumExp(a []float64) float64 {
	if len(a) == 0 {
		return math.Inf(-1)
	}
	mx := a[0]
	for _, x := range a[1:] {
		mx = math.Max(mx, x)
	}
	if math.IsInf(mx, 0) {
		return mx
	}
	s := 0.0
	for _, x := range a {
		s += math.Exp(x - mx)
	}
	return mx + math.Log(s)
}
func trLogAdd(a, b float64) float64 {
	mx := math.Max(a, b)
	if math.IsInf(mx, -1) {
		return mx
	}
	return mx + math.Log(math.Exp(a-mx)+math.Exp(b-mx))
}

func trGonumDense(m *trMat) *mat.Dense { return mat.NewDense(m.r, m.c, append([]float64(nil), m.a...)) }
func trFromGonum(m mat.Matrix) *trMat {
	r, c := m.Dims()
	o := trNewMat(r, c)
	for i := 0; i < r; i++ {
		for j := 0; j < c; j++ {
			o.a[i*c+j] = m.At(i, j)
		}
	}
	return o
}

func trSolve(a, b *trMat) (*trMat, error) {
	if a.r != a.c {
		return nil, errors.New("linear solve requires square matrix")
	}
	var ch mat.Cholesky
	if ch.Factorize(mat.NewSymDense(a.r, append([]float64(nil), a.a...))) {
		var x mat.Dense
		if err := ch.SolveTo(&x, trGonumDense(b)); err == nil {
			return trFromGonum(&x), nil
		}
	}
	var x mat.Dense
	if err := x.Solve(trGonumDense(a), trGonumDense(b)); err != nil {
		return nil, err
	}
	return trFromGonum(&x), nil
}
func trSolveVec(a *trMat, b []float64) ([]float64, error) {
	bm := trNewMat(len(b), 1)
	copy(bm.a, b)
	x, e := trSolve(a, bm)
	if e != nil {
		return nil, e
	}
	return x.a, nil
}
func trInv(a *trMat) (*trMat, error) { return trSolve(a, trEye(a.r)) }

// trRightSVD returns singular values and right singular vectors in descending
// order, exactly the reduced right side used by v6_builder._fast_right_svd.
func trRightSVD(b *trMat) ([]float64, *trMat, error) {
	if b.r == 0 || b.c == 0 || len(b.a) == 0 {
		return []float64{}, trNewMat(0, b.c), nil
	}
	var gram *trMat
	wide := b.c > b.r
	if wide {
		gram = trMulT(b, b)
	} else {
		gram = trTMul(b, b)
	}
	var es mat.EigenSym
	if !es.Factorize(mat.NewSymDense(gram.r, append([]float64(nil), gram.a...)), true) {
		return nil, nil, errors.New("symmetric eigendecomposition failed")
	}
	vals := es.Values(nil)
	var vec mat.Dense
	es.VectorsTo(&vec)
	ix := make([]int, 0)
	for i, v := range vals {
		if v > 1e-12 {
			ix = append(ix, i)
		}
	}
	sort.Slice(ix, func(i, j int) bool { return vals[ix[i]] > vals[ix[j]] })
	s := make([]float64, len(ix))
	vt := trNewMat(len(ix), b.c)
	for k, id := range ix {
		s[k] = math.Sqrt(vals[id])
		if wide {
			for i := 0; i < b.r; i++ {
				u := vec.At(i, id)
				for j := 0; j < b.c; j++ {
					vt.a[k*b.c+j] += u * b.at(i, j) / s[k]
				}
			}
		} else {
			for j := 0; j < b.c; j++ {
				vt.a[k*b.c+j] = vec.At(j, id)
			}
		}
	}
	return s, vt, nil
}

// trMinimize is a projected limited-memory BFGS with Armijo backtracking.
// Bounds are elementwise; +/-Inf encode SciPy's None. It returns the best
// finite iterate even when the iteration budget, rather than gtol, stops it.
func trMinimize(fun func([]float64) (float64, []float64), x0 []float64, maxiter int, ftol, gtol float64, lo, hi []float64) []float64 {
	x := append([]float64(nil), x0...)
	n := len(x)
	project := func(v []float64) {
		for i := range v {
			if lo != nil && v[i] < lo[i] {
				v[i] = lo[i]
			}
			if hi != nil && v[i] > hi[i] {
				v[i] = hi[i]
			}
			if math.IsNaN(v[i]) {
				v[i] = x[i]
			}
		}
	}
	project(x)
	f, g := fun(x)
	if maxiter <= 0 {
		maxiter = 100
	}
	if ftol == 0 {
		ftol = 1e-9
	}
	if gtol == 0 {
		gtol = 1e-5
	}
	const memory = 10
	S := make([][]float64, 0, memory)
	Y := make([][]float64, 0, memory)
	rho := make([]float64, 0, memory)
	for it := 0; it < maxiter; it++ {
		pg := 0.0
		for i, v := range g {
			gi := v
			if lo != nil && x[i] <= lo[i]+1e-14 && gi > 0 {
				gi = 0
			}
			if hi != nil && x[i] >= hi[i]-1e-14 && gi < 0 {
				gi = 0
			}
			pg = math.Max(pg, math.Abs(gi))
		}
		if pg < gtol || !isFinite(f) {
			break
		}
		q := append([]float64(nil), g...)
		al := make([]float64, len(S))
		for k := len(S) - 1; k >= 0; k-- {
			al[k] = rho[k] * trDot(S[k], q)
			for i := range q {
				q[i] -= al[k] * Y[k][i]
			}
		}
		gamma := 1.0
		if len(S) > 0 {
			k := len(S) - 1
			yy := trDot(Y[k], Y[k])
			if yy > 0 {
				gamma = trDot(S[k], Y[k]) / yy
			}
		}
		for i := range q {
			q[i] *= -gamma
		}
		for k := range S {
			be := rho[k] * trDot(Y[k], q)
			for i := range q {
				q[i] += S[k][i] * (al[k] - be)
			}
		}
		gd := trDot(g, q)
		if gd >= 0 || !isFinite(gd) {
			for i := range q {
				q[i] = -g[i]
			}
			gd = -trDot(g, g)
			S = S[:0]
			Y = Y[:0]
			rho = rho[:0]
		}
		step := 1.0
		accepted := false
		var xn []float64
		var fn float64
		var gn []float64
		for ls := 0; ls < 30; ls++ {
			xn = make([]float64, n)
			for i := range x {
				xn[i] = x[i] + step*q[i]
			}
			project(xn)
			fn, gn = fun(xn)
			actual := 0.0
			for i := range x {
				actual += g[i] * (xn[i] - x[i])
			}
			if isFinite(fn) && fn <= f+1e-4*actual {
				accepted = true
				break
			}
			step *= .5
		}
		if !accepted {
			break
		}
		df := f - fn
		svec := trVecSub(xn, x)
		yvec := trVecSub(gn, g)
		sy := trDot(svec, yvec)
		if sy > 1e-14 {
			if len(S) == memory {
				S = S[1:]
				Y = Y[1:]
				rho = rho[1:]
			}
			S = append(S, svec)
			Y = append(Y, yvec)
			rho = append(rho, 1/sy)
		}
		x, f, g = xn, fn, gn
		if math.Abs(df) <= ftol*math.Max(1, math.Abs(f)) {
			break
		}
	}
	return x
}
func isFinite(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }
func trMinScalar(f func(float64) float64, lo, hi float64) float64 {
	const gr = 0.6180339887498949
	x1, x2 := hi-gr*(hi-lo), lo+gr*(hi-lo)
	f1, f2 := f(x1), f(x2)
	for i := 0; i < 100; i++ {
		if math.Abs(hi-lo) < 1e-8*math.Max(1, math.Abs(lo)+math.Abs(hi)) {
			break
		}
		if f1 > f2 {
			lo = x1
			x1 = x2
			f1 = f2
			x2 = lo + gr*(hi-lo)
			f2 = f(x2)
		} else {
			hi = x2
			x2 = x1
			f2 = f1
			x1 = hi - gr*(hi-lo)
			f1 = f(x1)
		}
	}
	if f1 < f2 {
		return x1
	}
	return x2
}

// ---- Pooled Plackett-Luce hazard and AR law ----

func trEvenPick(ix []int, cap int) []int {
	if len(ix) <= cap {
		return append([]int(nil), ix...)
	}
	o := make([]int, cap)
	for i := 0; i < cap; i++ {
		o[i] = ix[int(float64(i)*float64(len(ix)-1)/float64(cap-1))]
	}
	return o
}

func trFitPooledHazard(orders [][]int, weights []float64) []float64 {
	w := append([]float64(nil), weights...)
	sw := 0.0
	for _, x := range w {
		sw += x
	}
	if sw < 1e-12 {
		sw = 1
	}
	for i := range w {
		w[i] /= math.Max(sw, 1e-12)
	}
	type group struct {
		o []int
		w float64
	}
	groups := map[string]*group{}
	for i, o := range orders {
		b := make([]byte, 2*len(o))
		for j, v := range o {
			binary.LittleEndian.PutUint16(b[2*j:], uint16(int16(v)))
		}
		k := string(b)
		if g := groups[k]; g != nil {
			g.w += w[i]
		} else {
			groups[k] = &group{o: o, w: w[i]}
		}
	}
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	canon := make([]*group, 0, len(keys))
	for _, k := range keys {
		canon = append(canon, groups[k])
	}
	cnt := make([]float64, 355)
	for j := range cnt {
		cnt[j] = 20
	}
	for _, g := range canon {
		for _, v := range g.o {
			cnt[v] += g.w * float64(len(orders))
		}
	}
	h := make([]float64, 355)
	for i := range h {
		h[i] = 1
	}
	for it := 0; it < 40; it++ {
		exposure := make([]float64, 355)
		hs := 0.0
		for _, x := range h {
			hs += x
		}
		for _, g := range canon {
			total := hs
			cum := make([]float64, len(g.o))
			for k, v := range g.o {
				if k > 0 {
					cum[k] = cum[k-1]
				}
				cum[k] += 1 / math.Max(total, 1e-9)
				total -= h[v]
			}
			last := cum[len(cum)-1]
			for j := 0; j < 355; j++ {
				exposure[j] += g.w * float64(len(orders)) * last
			}
			for k, v := range g.o {
				exposure[v] += g.w * float64(len(orders)) * (cum[k] - last)
			}
		}
		hm := trMean(h)
		up := make([]float64, 355)
		for j := range up {
			up[j] = cnt[j] / (exposure[j] + 20/math.Max(hm, 1e-12))
		}
		um := trMean(up)
		for j := range h {
			h[j] = up[j] / um
		}
	}
	return h
}

// trARState is the trainer-side view of portable precompute_ar_state.
type trARState struct {
	z                    []int
	lag, occ             [][]uint8
	apLo, apHi, apR, apC []int
}

func trPrecomputeAR(arr []int) *trARState {
	l := len(arr)
	s := &trARState{z: make([]int, l), lag: make([][]uint8, l), occ: make([][]uint8, l)}
	last := make([]int, 355)
	seen := make([]int, 355)
	for i := range last {
		last[i] = -10000
	}
	for i, v := range arr {
		z := v - 1
		s.z[i] = z
		s.lag[i] = make([]uint8, 355)
		s.occ[i] = make([]uint8, 355)
		for j := 0; j < 355; j++ {
			lag := i - last[j]
			if lag < 0 {
				lag = 0
			}
			if lag > 51 {
				lag = 51
			}
			b := uint8(0)
			switch {
			case lag == 2:
				b = 1
			case lag == 3:
				b = 2
			case lag >= 4 && lag <= 6:
				b = 3
			case lag >= 7 && lag <= 12:
				b = 4
			case lag >= 13 && lag <= 24:
				b = 5
			case lag >= 25 && lag <= 50:
				b = 6
			}
			s.lag[i][j] = b
			oc := seen[j]
			if oc > 2 {
				oc = 2
			}
			s.occ[i][j] = uint8(oc)
		}
		last[z] = i
		seen[z]++
	}
	for i := 2; i < l; i++ {
		targ := 2*s.z[i-1] - s.z[i-2]
		lo := max(0, targ-2)
		hi := min(355, targ+3)
		s.apLo = append(s.apLo, lo)
		s.apHi = append(s.apHi, hi)
		for c := targ - 2; c <= targ+2; c++ {
			if c >= 0 && c < 355 {
				s.apR = append(s.apR, i)
				s.apC = append(s.apC, c)
			}
		}
	}
	return s
}

func trMarkovBasis(u, v int, k int) float64 {
	d := v - u
	if d < 0 {
		d = -d
	}
	switch k {
	case 0:
		if d == 0 {
			return 1
		}
	case 1:
		if d == 1 {
			return 1
		}
	case 2:
		if d == 2 {
			return 1
		}
	case 3:
		if d >= 3 && d <= 5 {
			return 1
		}
	case 4:
		if d >= 6 && d <= 12 {
			return 1
		}
	case 5:
		if d >= 13 && d <= 30 {
			return 1
		}
	case 6:
		return float64(d) / 355
	case 7:
		if v > u {
			return 1
		}
	case 8:
		if v%10 == u%10 {
			return 1
		}
	case 9:
		if v%10 == (u+1)%10 {
			return 1
		}
	case 10:
		if v/100 == u/100 {
			return 1
		}
	}
	return 0
}

func trFitPooledARLaw(arrs [][]int, src []int, classes int) ([]float64, []float64, *trMat) {
	selIx, selW := []int{}, []float64{}
	present := 0
	indices := trSubsetIndices(src, classes)
	for c := 0; c < classes; c++ {
		ix := indices[c]
		if len(ix) == 0 {
			continue
		}
		present++
		pick := trEvenPick(ix, 2)
		for _, i := range pick {
			selIx = append(selIx, i)
			selW = append(selW, 1/float64(len(pick)))
		}
	}
	for i := range selW {
		selW[i] /= float64(max(present, 1))
	}
	cnt := make([]float64, classes)
	for _, c := range src {
		cnt[c]++
	}
	full := make([]float64, 355)
	for i, a := range arrs {
		wi := 1 / math.Max(cnt[src[i]], 1) / float64(max(present, 1))
		for _, v := range a {
			full[v-1] += wi / float64(len(a))
		}
	}
	binit := make([]float64, 355)
	for i, x := range full {
		binit[i] = math.Log(x + 1e-4)
	}
	bm := trMean(binit)
	for i := range binit {
		binit[i] -= bm
	}
	obsTok, obsMk, obsHi := make([]float64, 355), make([]float64, 11), make([]float64, 9)
	states := make([]*trARState, len(selIx))
	for si, idx := range selIx {
		wi := selW[si]
		st := trPrecomputeAR(arrs[idx])
		states[si] = st
		l := len(st.z)
		for _, z := range st.z {
			obsTok[z] += wi / float64(l)
		}
		for i := 1; i < l; i++ {
			for k := 0; k < 11; k++ {
				obsMk[k] += wi / float64(l) * trMarkovBasis(st.z[i-1], st.z[i], k)
			}
		}
		for i, z := range st.z {
			lb, oc := st.lag[i][z], st.occ[i][z]
			if lb >= 1 {
				obsHi[lb-1] += wi / float64(l)
			}
			if oc >= 1 {
				obsHi[6] += wi / float64(l)
			}
			if oc >= 2 {
				obsHi[7] += wi / float64(l)
			}
		}
		for k := 2; k < l; k++ {
			z := st.z[k]
			if z >= st.apLo[k-2] && z < st.apHi[k-2] {
				obsHi[8] += wi / float64(l)
			}
		}
	}
	obsDyn := append(append([]float64{}, obsMk...), obsHi...)
	x0 := append(append([]float64{}, binit...), make([]float64, 20)...)
	th := trMinimize(func(x []float64) (float64, []float64) {
		return trPooledARObjectiveComplete(x, binit, states, selW, obsTok, obsDyn)
	}, x0, 16, 1e-7, 1e-4, nil, nil)
	b0 := append([]float64(nil), th[:355]...)
	m := trMean(b0)
	for i := range b0 {
		b0[i] -= m
	}
	a0 := append([]float64(nil), th[355:]...)
	mb := trNewMat(355, 355)
	for u := 0; u < 355; u++ {
		for v := 0; v < 355; v++ {
			x := b0[v]
			for k := 0; k < 11; k++ {
				x += trMarkovBasis(u, v, k) * a0[k]
			}
			mb.set(u, v, x)
		}
	}
	return b0, a0, mb
}

// trPooledARObjectiveComplete evaluates all terms from one AP-aware
// probability matrix so the likelihood and analytic gradient cannot diverge.
func trPooledARObjectiveComplete(th, binit []float64, states []*trARState, weights, obsTok, obsDyn []float64) (float64, []float64) {
	beta := append([]float64(nil), th[:355]...)
	bm := trMean(beta)
	for i := range beta {
		beta[i] -= bm
	}
	aMk, aHi := th[355:366], th[366:375]
	db := trVecSub(beta, binit)
	loss := .5*5e-3*trDot(db, db) + .5*1e-3*(trDot(aMk, aMk)+trDot(aHi, aHi))
	expTok, expHi := make([]float64, 355), make([]float64, 9)
	pPrev := trNewMat(355, 355)
	lagW := []float64{0, aHi[0], aHi[1], aHi[2], aHi[3], aHi[4], aHi[5]}
	occW := []float64{0, aHi[6], aHi[6] + aHi[7]}
	for si, st := range states {
		wi := weights[si]
		l := len(st.z)
		p := trNewMat(l, 355)
		nll := 0.0
		for i := 0; i < l; i++ {
			row := p.row(i)
			for v := 0; v < 355; v++ {
				x := lagW[st.lag[i][v]] + occW[st.occ[i][v]]
				if i == 0 {
					x += beta[v]
				} else {
					u := st.z[i-1]
					x += beta[v]
					for k := 0; k < 11; k++ {
						x += trMarkovBasis(u, v, k) * aMk[k]
					}
				}
				row[v] = x
			}
			if aHi[8] != 0 {
				for k, r := range st.apR {
					if r == i {
						row[st.apC[k]] += aHi[8]
					}
				}
			}
			lse := trLogSumExp(row)
			nll += lse - row[st.z[i]]
			for v := range row {
				row[v] = math.Exp(row[v] - lse)
			}
		}
		loss += wi * nll / float64(l)
		ws := wi / float64(l)
		for i := 0; i < l; i++ {
			for v := 0; v < 355; v++ {
				pv := p.at(i, v)
				expTok[v] += ws * pv
				if i > 0 {
					pPrev.a[st.z[i-1]*355+v] += ws * pv
				}
				if st.lag[i][v] >= 1 {
					expHi[st.lag[i][v]-1] += ws * pv
				}
				if st.occ[i][v] >= 1 {
					expHi[6] += ws * pv
				}
				if st.occ[i][v] >= 2 {
					expHi[7] += ws * pv
				}
			}
		}
		for i := 2; i < l; i++ {
			sum := 0.0
			for v := st.apLo[i-2]; v < st.apHi[i-2]; v++ {
				sum += p.at(i, v)
			}
			expHi[8] += ws * sum
		}
	}
	expMk := make([]float64, 11)
	for u := 0; u < 355; u++ {
		for v := 0; v < 355; v++ {
			x := pPrev.at(u, v)
			if x != 0 {
				for k := 0; k < 11; k++ {
					expMk[k] += x * trMarkovBasis(u, v, k)
				}
			}
		}
	}
	gb := make([]float64, 355)
	for i := range gb {
		gb[i] = expTok[i] - obsTok[i] + 5e-3*db[i]
	}
	gm := trMean(gb)
	for i := range gb {
		gb[i] -= gm
	}
	ed := append(expMk, expHi...)
	ga := make([]float64, 20)
	for i := range ga {
		ga[i] = ed[i] - obsDyn[i] + 1e-3*th[355+i]
	}
	return loss, append(gb, ga...)
}

// ---- Windowed Plackett-Luce rank view ----

type trPLPack struct {
	orders     [][]int
	wStep, obs []float64
	pos        [][]int
	unobs      [][]bool
}

func trPackOrders(orders [][]int, weights []float64) *trPLPack {
	p := &trPLPack{orders: orders, wStep: make([]float64, len(orders)), obs: make([]float64, 355), pos: make([][]int, len(orders)), unobs: make([][]bool, len(orders))}
	for i, o := range orders {
		p.wStep[i] = weights[i] / float64(len(o))
		p.pos[i] = make([]int, 355)
		p.unobs[i] = make([]bool, 355)
		for j := 0; j < 355; j++ {
			p.pos[i][j] = -1
			p.unobs[i][j] = true
		}
		for k, v := range o {
			p.unobs[i][v] = false
			p.pos[i][v] = k
			p.obs[v] += p.wStep[i]
		}
	}
	return p
}
func trPLLossGrad(beta []float64, p *trPLPack, prior []float64, lam float64) (float64, []float64) {
	b := append([]float64(nil), beta...)
	bm := trMean(b)
	for i := range b {
		b[i] -= bm
	}
	nll := 0.0
	svec := make([]float64, 355)
	for i, o := range p.orders {
		outside := make([]float64, 0, 355)
		for v := 0; v < 355; v++ {
			if p.unobs[i][v] {
				outside = append(outside, b[v])
			}
		}
		logOut := trLogSumExp(outside)
		l := len(o)
		suffix := make([]float64, l)
		inv := make([]float64, l)
		rowNll := 0.0
		for k := l - 1; k >= 0; k-- {
			v := o[k]
			chosen := b[v]
			if k == l-1 {
				suffix[k] = chosen
			} else {
				suffix[k] = trLogAdd(suffix[k+1], chosen)
			}
			lz := trLogAdd(suffix[k], logOut)
			rowNll += lz - chosen
			inv[k] = p.wStep[i] * math.Exp(-lz)
		}
		nll += p.wStep[i] * rowNll
		c := 0.0
		for k := 0; k < l; k++ {
			c += inv[k]
			svec[o[k]] += c
		}
		for v := 0; v < 355; v++ {
			if p.unobs[i][v] {
				svec[v] += c
			}
		}
	}
	diff := trVecSub(b, prior)
	loss := nll + .5*lam*trDot(diff, diff)
	g := make([]float64, 355)
	for j := range g {
		g[j] = math.Exp(b[j])*svec[j] - p.obs[j] + lam*diff[j]
	}
	gm := trMean(g)
	for j := range g {
		g[j] -= gm
	}
	return loss, g
}

type trRankView struct {
	shared []float64
	coefs  *trMat
}

func trFitPLRankView(orders [][]int, y []int, classes int, hazard []float64, maxiter int) *trRankView {
	indices := trSubsetIndices(y, classes)
	present := 0
	for _, ix := range indices {
		if len(ix) > 0 {
			present++
		}
	}
	w := make([]float64, len(y))
	for i, c := range y {
		w[i] = 1 / float64(len(indices[c])) / float64(max(present, 1))
	}
	b := make([]float64, 355)
	if hazard != nil {
		for i, x := range hazard {
			b[i] = math.Log(math.Max(x, 1e-6))
		}
		bm := trMean(b)
		for i := range b {
			b[i] -= bm
		}
	}
	packedAll := trPackOrders(orders, w)
	shared := trMinimize(func(x []float64) (float64, []float64) {
		return trPLLossGrad(x, packedAll, make([]float64, 355), trPLRankL2)
	}, b, maxiter, 1e-9, 1e-5, nil, nil)
	sm := trMean(shared)
	for i := range shared {
		shared[i] -= sm
	}
	coefs := trNewMat(classes, 355)
	for c, ix := range indices {
		if len(ix) == 0 {
			copy(coefs.row(c), shared)
			continue
		}
		oo := make([][]int, len(ix))
		for i, k := range ix {
			oo[i] = orders[k]
		}
		ww := make([]float64, len(ix))
		for i := range ww {
			ww[i] = 1 / float64(len(ix))
		}
		pk := trPackOrders(oo, ww)
		v := trMinimize(func(x []float64) (float64, []float64) { return trPLLossGrad(x, pk, shared, trPLRankL2) }, shared, maxiter, 1e-9, 1e-5, nil, nil)
		vm := trMean(v)
		for i := range v {
			coefs.a[c*355+i] = v[i] - vm
		}
	}
	return &trRankView{shared: shared, coefs: coefs}
}
func trScorePLRank(coefs *trMat, shared []float64, order []int) ([]float64, float64) {
	all := trNewMat(coefs.r+1, 355)
	copy(all.a, coefs.a)
	copy(all.row(coefs.r), shared)
	unobs := make([]bool, 355)
	for i := range unobs {
		unobs[i] = true
	}
	for _, v := range order {
		unobs[v] = false
	}
	scores := make([]float64, all.r)
	for c := 0; c < all.r; c++ {
		outside := []float64{}
		for v := 0; v < 355; v++ {
			if unobs[v] {
				outside = append(outside, all.at(c, v))
			}
		}
		lo := trLogSumExp(outside)
		suf := 0.0
		mean := 0.0
		for k := len(order) - 1; k >= 0; k-- {
			ch := all.at(c, order[k])
			if k == len(order)-1 {
				suf = ch
			} else {
				suf = trLogAdd(suf, ch)
			}
			lr := trLogAdd(suf, lo)
			mean += lr - ch
		}
		scores[c] = -mean / float64(len(order))
	}
	return scores[:coefs.r], scores[coefs.r]
}

// ---- Dual-debiased GLS Cauchy pair views ----

type trPairCellKey struct{ prompt, effort string }
type trPairViewDec struct {
	mu0, sc, uCot  []float64
	damp           float64
	W1, Q1, W3, Q3 *trMat
	b1, b3         []float64
	r1, r3         float64
	pairs          [][2]int
}

func trFastRightPrefix(m *trMat, maxRank int) (*trMat, error) {
	_, vt, e := trRightSVD(m)
	if e != nil {
		return nil, e
	}
	if vt.r > maxRank {
		vt = trRows(vt, trRange(maxRank))
	}
	return vt, nil
}
func trRange(n int) []int {
	o := make([]int, n)
	for i := range o {
		o[i] = i
	}
	return o
}
func trFactorPair(c *trMat, maxRank int) (map[string]any, map[string]any, *trMat, *trMat, error) {
	p, d := c.r, c.c
	if p == 0 || d == 0 || trMaxAbs(c) < 1e-14 {
		r0 := min(1, d)
		wp := trPackMat(trNewMat(p, r0), 16)
		qp := trPackMat(trNewMat(r0, d), 16)
		return wp, qp, trUnpackMat(wp), trUnpackMat(qp), nil
	}
	q, e := trFastRightPrefix(c, maxRank)
	if e != nil {
		return nil, nil, nil, nil, e
	}
	if q.r == 0 {
		q = trNewMat(1, d)
	}
	qp := trPackMat(q, 16)
	qq := trUnpackMat(qp)
	w := trMulT(c, qq)
	wp := trPackMat(w, 16)
	return wp, qp, trUnpackMat(wp), qq, nil
}
func trMaxAbs(m *trMat) float64 {
	x := 0.0
	for _, v := range m.a {
		x = math.Max(x, math.Abs(v))
	}
	return x
}
func trFactorJoint(c1, c3 *trMat, maxRank int) (map[string]any, map[string]any, map[string]any, *trMat, *trMat, *trMat, error) {
	p, d := c1.r, c1.c
	both := trVCat([]*trMat{c1, c3}...)
	if p == 0 || d == 0 || trMaxAbs(both) < 1e-14 {
		r0 := min(1, d)
		w1, w3, q := trPackMat(trNewMat(p, r0), 16), trPackMat(trNewMat(p, r0), 16), trPackMat(trNewMat(r0, d), 8)
		return w1, w3, q, trUnpackMat(w1), trUnpackMat(w3), trUnpackMat(q), nil
	}
	q, e := trFastRightPrefix(both, maxRank)
	if e != nil {
		return nil, nil, nil, nil, nil, nil, e
	}
	if q.r == 0 {
		q = trNewMat(1, d)
	}
	qp := trPackMat(q, 8)
	qq := trUnpackMat(qp)
	g := trMulT(qq, qq).addDiag(1e-10)
	w1, e := trSolve(g, trMul(qq, c1.T()))
	if e != nil {
		return nil, nil, nil, nil, nil, nil, e
	}
	w3, e := trSolve(g, trMul(qq, c3.T()))
	if e != nil {
		return nil, nil, nil, nil, nil, nil, e
	}
	w1p, w3p := trPackMat(w1.T(), 16), trPackMat(w3.T(), 16)
	return w1p, w3p, qp, trUnpackMat(w1p), trUnpackMat(w3p), qq, nil
}

func trAllPairs(classes int) [][2]int {
	p := make([][2]int, 0, classes*(classes-1)/2)
	for a := 0; a < classes; a++ {
		for b := a + 1; b < classes; b++ {
			p = append(p, [2]int{a, b})
		}
	}
	return p
}
func trSharedCellKeys(a, b map[trPairCellKey][]float64) []trPairCellKey {
	out := []trPairCellKey{}
	for k := range a {
		if _, ok := b[k]; ok {
			out = append(out, k)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].prompt == out[j].prompt {
			return out[i].effort < out[j].effort
		}
		return out[i].prompt < out[j].prompt
	})
	return out
}

func trSolveDebiasedPairs(mu, res *trMat, indices [][]int, cells []map[trPairCellKey][]float64, shared *trMat, student bool) ([][2]int, *trMat, []float64, error) {
	classes, d := mu.r, mu.c
	counts := make([]int, classes)
	traces := make([]float64, classes)
	positive := []float64{}
	for c, ix := range indices {
		counts[c] = len(ix)
		if len(ix) >= 2 {
			rr := trRows(res, ix)
			s := 0.0
			for _, v := range rr.a {
				s += v * v
			}
			traces[c] = s / float64(len(ix)-1)
			positive = append(positive, traces[c])
		}
	}
	fb := trMedian(positive)
	if math.IsNaN(fb) {
		fb = float64(d)
	}
	for c := range traces {
		if counts[c] < 2 {
			traces[c] = fb
		}
	}
	allRows := res
	nsh := 0
	if shared != nil && shared.r > 0 {
		nsh = shared.r
		allRows = trVCat([]*trMat{res, shared}...)
	}
	nall := allRows.r
	us := allRows.clone()
	for _, ix := range indices {
		if len(ix) > 0 {
			sc := 1 / (2 * math.Sqrt(float64(max(len(ix)-1, 1))))
			for _, i := range ix {
				for j := 0; j < d; j++ {
					us.a[i*d+j] *= sc
				}
			}
		}
	}
	gs := trMulT(us, us)
	udm := trMulT(us, mu)
	pairs := trAllPairs(classes)
	np := len(pairs)
	alpha := trNewMat(np, nall)
	deltaM, midM := trNewMat(np, d), trNewMat(np, d)
	lams, loo := make([]float64, np), make([]float64, np)
	valid := make([]bool, np)
	eyeCache := map[int]*trMat{}
	for pi, ab := range pairs {
		a, b := ab[0], ab[1]
		na, nb := counts[a], counts[b]
		if na == 0 || nb == 0 {
			continue
		}
		valid[pi] = true
		lam := .25*(traces[a]+traces[b])/float64(d) + 1e-5
		lams[pi] = lam
		ids := append(append(append([]int{}, indices[a]...), indices[b]...), trRangeFrom(len(res.a)/d, nsh)...)
		gram := trNewMat(len(ids), len(ids))
		for i, ii := range ids {
			for j, jj := range ids {
				gram.a[i*len(ids)+j] = gs.at(ii, jj)
			}
		}
		for i := 0; i < len(ids); i++ {
			gram.a[i*len(ids)+i] += lam
		}
		delta, mid := trVecSub(mu.row(a), mu.row(b)), trVecScale(trVecAdd(mu.row(a), mu.row(b)), .5)
		sharedKeys := trSharedCellKeys(cells[a], cells[b])
		var rhs []float64
		if len(sharedKeys) >= 4 {
			dp, mp := make([]float64, d), make([]float64, d)
			for _, k := range sharedKeys {
				for j := 0; j < d; j++ {
					dp[j] += cells[a][k][j] - cells[b][k][j]
					mp[j] += .5 * (cells[a][k][j] + cells[b][k][j])
				}
			}
			for j := 0; j < d; j++ {
				dp[j] /= float64(len(sharedKeys))
				mp[j] /= float64(len(sharedKeys))
			}
			wf := float64(len(sharedKeys)) / (float64(len(sharedKeys)) + 6)
			for j := 0; j < d; j++ {
				delta[j] = (1-wf)*delta[j] + wf*dp[j]
				mid[j] = (1-wf)*mid[j] + wf*mp[j]
			}
			rhs = trMulVec(trRows(us, ids), delta)
		} else {
			for _, id := range ids {
				rhs = append(rhs, udm.at(id, a)-udm.at(id, b))
			}
		}
		copy(deltaM.row(pi), delta)
		copy(midM.row(pi), mid)
		corr, e := trSolveVec(gram, rhs)
		if e != nil {
			return nil, nil, nil, e
		}
		for i, id := range ids {
			alpha.a[pi*nall+id] = corr[i]
		}
		if na >= 2 && nb >= 2 && na != nb {
			sz := len(ids)
			im := eyeCache[sz]
			if im == nil {
				im = trEye(sz)
				eyeCache[sz] = im
			}
			var ch mat.Cholesky
			if !ch.Factorize(mat.NewSymDense(sz, append([]float64(nil), gram.a...))) {
				return nil, nil, nil, errors.New("pair covariance is not positive definite")
			}
			var li mat.Dense
			if e := ch.SolveTo(&li, trGonumDense(im)); e != nil {
				return nil, nil, nil, e
			}
			// diag((L L')^-1) equals column-wise sum(L^-1^2).
			dv := make([]float64, sz)
			for i := 0; i < sz; i++ {
				dv[i] = min(.92, max(0, 1-lam*li.At(i, i)))
			}
			ga, gb := float64(na)/float64(na-1), float64(nb)/float64(nb-1)
			wa, wb := 0.0, 0.0
			for i := 0; i < na; i++ {
				wa += (2*math.Sqrt(float64(na-1))*corr[i] - 4*dv[i]) / math.Max(1-ga*dv[i], .08)
			}
			for i := 0; i < nb; i++ {
				wb += (2*math.Sqrt(float64(nb-1))*corr[na+i] + 4*dv[na+i]) / math.Max(1-gb*dv[na+i], .08)
			}
			loo[pi] = .5 * (-wa/float64(na) - wb/float64(nb))
		}
	}
	coefs := trMul(alpha, us)
	for p := 0; p < np; p++ {
		for j := 0; j < d; j++ {
			coefs.a[p*d+j] = (deltaM.at(p, j) - coefs.at(p, j)) / lams[p]
			if !valid[p] {
				coefs.a[p*d+j] = 0
			}
		}
	}
	intercepts := make([]float64, np)
	for p := 0; p < np; p++ {
		intercepts[p] = -trDot(coefs.row(p), midM.row(p)) + loo[p]
		if !valid[p] {
			intercepts[p] = 0
		}
	}
	if student {
		for p, ab := range pairs {
			na, nb := float64(counts[ab[0]]), float64(counts[ab[1]])
			nh := 2 * na * nb / math.Max(na+nb, 1)
			mah := math.Max(trDot(coefs.row(p), deltaM.row(p)), 1e-8)
			sw := 0.0
			if valid[p] {
				sw = math.Sqrt(nh/(nh+2)) / math.Sqrt(mah)
			}
			for j := 0; j < d; j++ {
				coefs.a[p*d+j] *= sw
			}
			intercepts[p] *= sw
		}
	}
	return pairs, coefs, intercepts, nil
}
func trRangeFrom(start, n int) []int {
	o := make([]int, n)
	for i := range o {
		o[i] = start + i
	}
	return o
}

func trCotDirection(z *trMat, y []int, prompts, efforts []string, classes int) ([]float64, float64) {
	type sp struct {
		c    int
		base string
	}
	groups := map[sp]map[string][]int{}
	for i, c := range y {
		k := sp{c, strings.Split(prompts[i], "::")[0]}
		if groups[k] == nil {
			groups[k] = map[string][]int{}
		}
		groups[k][efforts[i]] = append(groups[k][efforts[i]], i)
	}
	keys := make([]sp, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].base == keys[j].base {
			li, lj := 0, 0
			if x := groups[keys[i]]["low"]; len(x) > 0 {
				li = x[0]
			}
			if x := groups[keys[j]]["low"]; len(x) > 0 {
				lj = x[0]
			}
			return li < lj
		}
		return keys[i].base < keys[j].base
	})
	diffs := [][]float64{}
	for _, k := range keys {
		em := groups[k]
		low := em["low"]
		if len(low) == 0 {
			continue
		}
		zl := trRows(z, low).meanCols()
		for _, ef := range trNonlowEfforts {
			if ix := em[ef]; len(ix) > 0 {
				diffs = append(diffs, trVecSub(trRows(z, ix).meanCols(), zl))
			}
		}
	}
	if len(diffs) == 0 {
		return make([]float64, z.c), 0
	}
	u := make([]float64, z.c)
	for _, d := range diffs {
		for j, x := range d {
			u[j] += x
		}
	}
	f := float64(len(diffs)) / (float64(len(diffs)) + 2)
	for j := range u {
		u[j] *= f / float64(len(diffs))
	}
	n2 := trDot(u, u)
	if n2 <= 1e-9 {
		return make([]float64, z.c), 0
	}
	damp := 1 - 1/math.Sqrt(1+12*n2)
	norm := math.Sqrt(n2)
	for j := range u {
		u[j] /= norm
	}
	return u, damp
}

func trFitPairView(x *trMat, src []int, classes int, prompts, efforts []string, cotPen float64, student bool, covCap, maxRank int) (map[string]any, *trPairViewDec, error) {
	d := x.c
	indices := trSubsetIndices(src, classes)
	cnt := make([]float64, classes)
	present := 0
	for c, ix := range indices {
		cnt[c] = float64(len(ix))
		if len(ix) > 0 {
			present++
		}
	}
	cm := trMeansByClass(x, src, classes)
	mu0 := make([]float64, d)
	for c, ix := range indices {
		if len(ix) > 0 {
			for j, v := range cm.row(c) {
				mu0[j] += v / float64(present)
			}
		}
	}
	wr := make([]float64, len(src))
	for i, c := range src {
		wr[i] = 1 / cnt[c] / float64(present)
	}
	sc := make([]float64, d)
	for i, c := range src {
		for j := 0; j < d; j++ {
			v := x.at(i, j) - cm.at(c, j)
			sc[j] += wr[i] * v * v
		}
	}
	pos := []float64{}
	for j := range sc {
		sc[j] = math.Sqrt(sc[j])
		if sc[j] > 1e-8 {
			pos = append(pos, sc[j])
		}
	}
	med := trMedian(pos)
	if math.IsNaN(med) {
		med = 1
	}
	for j := range sc {
		sc[j] = math.Max(sc[j], .15*med+1e-6)
	}
	z := trNewMat(x.r, d)
	for i := 0; i < x.r; i++ {
		for j := 0; j < d; j++ {
			z.a[i*d+j] = (x.at(i, j) - mu0[j]) / sc[j]
		}
	}
	u, damp := trCotDirectionScaled(z, src, prompts, efforts, classes, cotPen)
	zd := z.clone()
	if damp > 0 {
		proj := trMulVec(z, u)
		for i := range proj {
			for j := 0; j < d; j++ {
				zd.a[i*d+j] -= damp * proj[i] * u[j]
			}
		}
	}
	byPK := map[string]map[int]bool{}
	for i, c := range src {
		if byPK[prompts[i]] == nil {
			byPK[prompts[i]] = map[int]bool{}
		}
		byPK[prompts[i]][c] = true
	}
	act := []string{}
	for p, s := range byPK {
		if len(s) >= 2 {
			act = append(act, p)
		}
	}
	sort.Strings(act)
	pmap := map[string]int{}
	reg := make([]float64, classes+len(act)+len(trNonlowEfforts))
	for i := 0; i < classes; i++ {
		reg[i] = trRegSource
	}
	for i, p := range act {
		pmap[p] = i
		if len(byPK[p]) == 2 {
			reg[classes+i] = trRegPairPrompt
		} else {
			reg[classes+i] = trRegPrompt
		}
	}
	for i := range trNonlowEfforts {
		reg[classes+len(act)+i] = trRegEffort
	}
	emap := map[string]int{}
	for i, e := range trNonlowEfforts {
		emap[e] = i
	}
	a := trNewMat(x.r, len(reg))
	for i, c := range src {
		a.a[i*a.c+c] = 1
		if p, ok := pmap[prompts[i]]; ok {
			a.a[i*a.c+classes+p] = 1
		}
		if e, ok := emap[efforts[i]]; ok {
			a.a[i*a.c+classes+len(act)+e] = 1
		}
	}
	g := trTMul(a, a)
	for i, v := range reg {
		g.a[i*g.c+i] += v
	}
	theta, e := trSolve(g, trTMul(a, zd))
	if e != nil {
		return nil, nil, e
	}
	muGLS := trNewMat(classes, d)
	copy(muGLS.a, theta.a[:classes*d])
	nu := trNewMat(len(act), d)
	if len(act) > 0 {
		copy(nu.a, theta.a[classes*d:(classes+len(act))*d])
	}
	eta := trNewMat(len(trNonlowEfforts), d)
	copy(eta.a, theta.a[(classes+len(act))*d:])
	zclean, zenv := zd.clone(), zd.clone()
	for i, p := range prompts {
		if pi, ok := pmap[p]; ok {
			for j := 0; j < d; j++ {
				zclean.a[i*d+j] -= nu.at(pi, j)
			}
		}
		if ei, ok := emap[efforts[i]]; ok {
			for j := 0; j < d; j++ {
				zclean.a[i*d+j] -= eta.at(ei, j)
				zenv.a[i*d+j] -= eta.at(ei, j)
			}
		}
	}
	cells := make([]map[trPairCellKey][]float64, classes)
	for c := range cells {
		cells[c] = map[trPairCellKey][]float64{}
	}
	type cpe struct {
		c int
		k trPairCellKey
	}
	groups := map[cpe][]int{}
	for i, c := range src {
		if len(byPK[prompts[i]]) >= 2 {
			k := cpe{c, trPairCellKey{prompts[i], efforts[i]}}
			groups[k] = append(groups[k], i)
		}
	}
	for k, ix := range groups {
		cells[k.c][k.k] = trRows(zenv, ix).meanCols()
	}
	cov := make([][]int, classes)
	for c, ix := range indices {
		if covCap > 0 {
			cov[c] = trEvenPick(ix, covCap)
		} else {
			cov[c] = ix
		}
	}
	empClean := trNewMat(classes, d)
	for c, ix := range cov {
		if len(ix) > 0 {
			copy(empClean.row(c), trRows(zclean, ix).meanCols())
		}
	}
	resClean := zclean.clone()
	for i, c := range src {
		for j := 0; j < d; j++ {
			resClean.a[i*d+j] -= empClean.at(c, j)
		}
	}
	pairs, c1, b1, e := trSolveDebiasedPairs(muGLS, resClean, cov, cells, nil, student)
	if e != nil {
		return nil, nil, e
	}
	empEnv := trNewMat(classes, d)
	for c, ix := range cov {
		if len(ix) > 0 {
			copy(empEnv.row(c), trRows(zenv, ix).meanCols())
		}
	}
	resEnv := zenv.clone()
	for i, c := range src {
		for j := 0; j < d; j++ {
			resEnv.a[i*d+j] -= empEnv.at(c, j)
		}
	}
	multi := []int{}
	for i, p := range act {
		if len(byPK[p]) >= 4 {
			multi = append(multi, i)
		}
	}
	ush := trNewMat(0, d)
	if len(multi) >= 4 {
		nm := trRows(nu, multi)
		mean := nm.meanCols()
		for i := 0; i < nm.r; i++ {
			for j := 0; j < d; j++ {
				nm.a[i*d+j] -= mean[j]
			}
		}
		sv, vt, e := trRightSVD(nm)
		if e != nil {
			return nil, nil, e
		}
		rp := 0
		if len(sv) > 0 {
			for _, s := range sv {
				if s > sv[0]*.15 && rp < 6 {
					rp++
				}
			}
		}
		if rp > 0 {
			ush = trNewMat(rp, d)
			for i := 0; i < rp; i++ {
				for j := 0; j < d; j++ {
					ush.a[i*d+j] = math.Sqrt(.85/float64(len(multi))) * sv[i] * vt.at(i, j)
				}
			}
		}
	}
	_, c3, b3, e := trSolveDebiasedPairs(muGLS, resEnv, cov, cells, ush, student)
	if e != nil {
		return nil, nil, e
	}
	w1p, w3p, qp, w1, w3, q, e := trFactorJoint(c1, c3, maxRank)
	if e != nil {
		return nil, nil, e
	}
	h := trMulT(zd, q)
	raw1 := trMulT(h, w1)
	raw3 := trMulT(h, w3)
	for i := 0; i < x.r; i++ {
		for p := range pairs {
			raw1.a[i*raw1.c+p] += b1[p]
			raw3.a[i*raw3.c+p] += b3[p]
		}
	}
	r1, r3 := trPairRadius(raw1, indices), trPairRadius(raw3, indices)
	if student {
		r1 *= 1.45
		r3 *= 1.5
	} else {
		r3 *= 1.05
	}
	r1, r3 = math.Max(r1, .5), math.Max(r3, .5)
	mu0p, scp, up := trPackF32(mu0), trPackF32(sc), trPackF32(u)
	packed := map[string]any{"mu0": mu0p, "sc": scp, "u_cot": up, "damp_c": damp, "Q": qp, "W1": w1p, "b1": trPackF64(b1), "r1": r1, "W3": w3p, "b3": trPackF64(b3), "r3": r3}
	dec := &trPairViewDec{mu0: trUnpackF64(mu0p), sc: trUnpackF64(scp), uCot: trUnpackF64(up), damp: damp, W1: w1, Q1: q, W3: w3, Q3: q, b1: b1, b3: b3, r1: r1, r3: r3, pairs: pairs}
	return packed, dec, nil
}
func trCotDirectionScaled(z *trMat, y []int, p, e []string, classes int, pen float64) ([]float64, float64) {
	u, d12 := trCotDirection(z, y, p, e, classes)
	if d12 == 0 {
		return u, 0
	}
	return u, 1 - (1-d12)*math.Sqrt(12/pen)
}
func trPairRadius(raw *trMat, indices [][]int) float64 {
	rms := make([]float64, raw.r)
	for i := 0; i < raw.r; i++ {
		s := 0.0
		for _, v := range raw.row(i) {
			s += v * v
		}
		rms[i] = math.Sqrt(s / float64(raw.c))
	}
	med := []float64{}
	for _, ix := range indices {
		if len(ix) > 0 {
			v := make([]float64, len(ix))
			for i, k := range ix {
				v[i] = rms[k]
			}
			med = append(med, trMedian(v))
		}
	}
	return trMedian(med)
}

// ---- Landmark multimodal Nystrom KRR ----

type trKRRDec struct {
	mu, sd                 []float64
	P, Zlm                 *trMat
	bw                     float64
	alphaR, alphaL, HR, HL *trMat
}

func trBalancedStandardize(x *trMat, y []int, classes int, centerResidual bool) (z *trMat, mu, sd []float64, indices [][]int, weights []float64) {
	indices = trSubsetIndices(y, classes)
	cm := trMeansByClass(x, y, classes)
	present := 0
	for _, ix := range indices {
		if len(ix) > 0 {
			present++
		}
	}
	mu = make([]float64, x.c)
	for c, ix := range indices {
		if len(ix) > 0 {
			for j, v := range cm.row(c) {
				mu[j] += v / float64(present)
			}
		}
	}
	weights = make([]float64, len(y))
	for i, c := range y {
		weights[i] = 1 / float64(len(indices[c])) / float64(present)
	}
	sd = make([]float64, x.c)
	for i, c := range y {
		center := mu
		if centerResidual {
			center = cm.row(c)
		}
		for j := 0; j < x.c; j++ {
			d := x.at(i, j) - center[j]
			sd[j] += weights[i] * d * d
		}
	}
	for j := range sd {
		sd[j] = math.Sqrt(sd[j]) + 1e-8
	}
	z = trNewMat(x.r, x.c)
	for i := 0; i < x.r; i++ {
		for j := 0; j < x.c; j++ {
			z.a[i*x.c+j] = (x.at(i, j) - mu[j]) / sd[j]
		}
	}
	return
}
func trOrthonormalRows(rows *trMat) *trMat {
	if rows.r == 0 {
		return trNewMat(0, rows.c)
	}
	basis := [][]float64{}
	for i := 0; i < rows.r; i++ {
		v := append([]float64(nil), rows.row(i)...)
		for _, b := range basis {
			d := trDot(v, b)
			for j := range v {
				v[j] -= d * b[j]
			}
		}
		n := trNorm(v)
		if n > 1e-10 {
			for j := range v {
				v[j] /= n
			}
			basis = append(basis, v)
		}
	}
	return trMatFromRowsOrDim(basis, rows.c)
}
func trMatFromRowsOrDim(rows [][]float64, c int) *trMat {
	if len(rows) == 0 {
		return trNewMat(0, c)
	}
	return trMatFromRows(rows)
}
func trProjectOut(z, v *trMat) *trMat {
	if v.r == 0 {
		return z
	}
	return trMatSub(z, trMulT(trMulT(z, v), v))
}
func trMatSub(a, b *trMat) *trMat {
	o := trNewMat(a.r, a.c)
	for i := range o.a {
		o.a[i] = a.a[i] - b.a[i]
	}
	return o
}
func trMatAdd(a, b *trMat) *trMat {
	o := trNewMat(a.r, a.c)
	for i := range o.a {
		o.a[i] = a.a[i] + b.a[i]
	}
	return o
}
func trMatScale(a *trMat, s float64) *trMat {
	o := a.clone()
	for i := range o.a {
		o.a[i] *= s
	}
	return o
}
func trFitKRR(x *trMat, y []int, classes int, prompts, efforts []string, pcaDim, lmPerClass int) (map[string]any, *trKRRDec, error) {
	z, mu, sd, indices, wr := trBalancedStandardize(x, y, classes, false)
	byPK := map[string]map[int]bool{}
	for i, c := range y {
		if byPK[prompts[i]] == nil {
			byPK[prompts[i]] = map[int]bool{}
		}
		byPK[prompts[i]][c] = true
	}
	act := []string{}
	for p, s := range byPK {
		if len(s) >= 4 {
			act = append(act, p)
		}
	}
	sort.Strings(act)
	nuis := trNewMat(0, z.c)
	if len(act) >= 4 {
		zcls := trMeansByClass(z, y, classes)
		res := z.clone()
		for i, c := range y {
			for j := 0; j < z.c; j++ {
				res.a[i*z.c+j] -= zcls.at(c, j)
			}
		}
		pm := trNewMat(len(act), z.c)
		pn := make([]int, len(act))
		pmap := map[string]int{}
		for i, p := range act {
			pmap[p] = i
		}
		for i, p := range prompts {
			if k, ok := pmap[p]; ok {
				pn[k]++
				for j, v := range res.row(i) {
					pm.a[k*z.c+j] += v
				}
			}
		}
		for i := 0; i < pm.r; i++ {
			for j := 0; j < pm.c; j++ {
				pm.a[i*pm.c+j] /= float64(max(pn[i], 1))
			}
		}
		mean := pm.meanCols()
		for i := 0; i < pm.r; i++ {
			for j := 0; j < pm.c; j++ {
				pm.a[i*pm.c+j] -= mean[j]
			}
		}
		sv, vt, e := trRightSVD(pm)
		if e != nil {
			return nil, nil, e
		}
		re := 0
		if len(sv) > 0 {
			for re < min(4, len(sv)) && sv[re] > sv[0]*.18 {
				re++
			}
		}
		if re > 0 {
			nuis = trRows(vt, trRange(re))
		}
	}
	low, high := []int{}, []int{}
	for i, e := range efforts {
		if e == "low" {
			low = append(low, i)
		}
		for _, n := range trNonlowEfforts {
			if e == n {
				high = append(high, i)
				break
			}
		}
	}
	if len(low) >= 4 && len(high) >= 4 {
		ds := [][]float64{}
		for _, ix := range indices {
			li, hi := []int{}, []int{}
			for _, i := range ix {
				if containsInt(low, i) {
					li = append(li, i)
				}
				if containsInt(high, i) {
					hi = append(hi, i)
				}
			}
			if len(li) > 0 && len(hi) > 0 {
				ds = append(ds, trVecSub(trRows(z, hi).meanCols(), trRows(z, li).meanCols()))
			}
		}
		if len(ds) > 0 {
			dc := make([]float64, z.c)
			for _, d := range ds {
				for j, v := range d {
					dc[j] += v / float64(len(ds))
				}
			}
			nn := math.Max(trNorm(dc), 1e-9)
			for j := range dc {
				dc[j] /= nn
			}
			nuis = trVCat([]*trMat{nuis, trMatFromRows([][]float64{dc})}...)
		}
	}
	vn := trOrthonormalRows(nuis)
	zdn := trProjectOut(z, vn)
	weighted := zdn.clone()
	for i := 0; i < zdn.r; i++ {
		for j := 0; j < zdn.c; j++ {
			weighted.a[i*zdn.c+j] *= math.Sqrt(wr[i])
		}
	}
	_, vp, e := trRightSVD(weighted)
	if e != nil {
		return nil, nil, e
	}
	dk := min(pcaDim, vp.r)
	var vpca *trMat
	if dk > 0 {
		vpca = trRows(vp, trRange(dk))
	} else {
		vpca = trNewMat(min(pcaDim, z.c), z.c)
		for i := 0; i < vpca.r; i++ {
			vpca.a[i*vpca.c+i] = 1
		}
	}
	pkrr := vpca
	if vn.r > 0 {
		pkrr = trMatSub(vpca, trMulT(trMulT(vpca, vn), vn))
	}
	pkp := trPackMat(pkrr, 8)
	pkq := trUnpackMat(pkp)
	zsub := trMulT(z, pkq)
	lm := []int{}
	for _, ix := range indices {
		if len(ix) > 0 {
			lm = append(lm, trEvenPick(ix, lmPerClass)...)
		}
	}
	zlmP := trPackMat(trRows(zsub, lm), 16)
	zlm := trUnpackMat(zlmP)
	nlm := len(lm)
	ylm := make([]int, nlm)
	for i, k := range lm {
		ylm[i] = y[k]
	}
	d2ll := trDist2(zlm, zlm)
	posW, posAll := []float64{}, []float64{}
	for i := 0; i < nlm; i++ {
		for j := i + 1; j < nlm; j++ {
			v := d2ll.at(i, j)
			if v > 1e-12 {
				posAll = append(posAll, v)
				if ylm[i] == ylm[j] {
					posW = append(posW, v)
				}
			}
		}
	}
	bw := trMedian(posW)
	if len(posW) < 6 {
		bw = trMedian(posAll)
	}
	if math.IsNaN(bw) {
		bw = float64(zsub.c)
	}
	bw = math.Max(bw, 1)
	d2nl := trDist2(zsub, zlm)
	krbf, klap := trKernel(d2nl, bw, false), trKernel(d2nl, bw, true)
	llr, lll := trKernel(d2ll, bw, false), trKernel(d2ll, bw, true)
	wts := make([]float64, len(y))
	for i, c := range y {
		wts[i] = float64(len(y)) / (float64(indicesNonEmpty(indices)) * float64(max(len(indices[c]), 1)))
	}
	yoh := trNewMat(len(y), classes)
	for i, c := range y {
		yoh.a[i*classes+c] = 1
	}
	aa := trMatAdd(trTMul(krbf.scaleRows(wts), krbf), trMatScale(llr, .14)).addDiag(1e-4)
	bb := trTMul(krbf.scaleRows(wts), yoh)
	ar, e := trSolve(aa, bb)
	if e != nil {
		return nil, nil, e
	}
	almat := trMatAdd(trTMul(klap.scaleRows(wts), klap), trMatScale(lll, .14)).addDiag(1e-4)
	bl := trTMul(klap.scaleRows(wts), yoh)
	al, e := trSolve(almat, bl)
	if e != nil {
		return nil, nil, e
	}
	hr, e := trInv(llr.addDiag(.14))
	if e != nil {
		return nil, nil, e
	}
	hl, e := trInv(lll.addDiag(.14))
	if e != nil {
		return nil, nil, e
	}
	hrp, hlp := trPackMat(hr, 16), trPackMat(hl, 16)
	mup, sdp, arp, alp := trPackF32(mu), trPackF32(sd), trPackF32(ar.a), trPackF32(al.a)
	packed := map[string]any{"n_lm": nlm, "bw": bw, "mu": mup, "sd": sdp, "P_krr": pkp, "Z_lm": zlmP, "alpha_rbf": arp, "alpha_lap": alp, "H_rbf": hrp, "H_lap": hlp}
	dec := &trKRRDec{mu: trUnpackF64(mup), sd: trUnpackF64(sdp), P: pkq, Zlm: zlm, bw: bw, alphaR: trMatFromFlat(trUnpackF64(arp), nlm, classes), alphaL: trMatFromFlat(trUnpackF64(alp), nlm, classes), HR: trUnpackMat(hrp), HL: trUnpackMat(hlp)}
	return packed, dec, nil
}
func trMatFromFlat(a []float64, r, c int) *trMat { m := trNewMat(r, c); copy(m.a, a); return m }
func containsInt(a []int, x int) bool {
	for _, v := range a {
		if v == x {
			return true
		}
	}
	return false
}
func indicesNonEmpty(ix [][]int) int {
	n := 0
	for _, x := range ix {
		if len(x) > 0 {
			n++
		}
	}
	return n
}
func trDist2(a, b *trMat) *trMat {
	o := trNewMat(a.r, b.r)
	an, bn := make([]float64, a.r), make([]float64, b.r)
	for i := 0; i < a.r; i++ {
		an[i] = trDot(a.row(i), a.row(i))
	}
	for i := 0; i < b.r; i++ {
		bn[i] = trDot(b.row(i), b.row(i))
	}
	ab := trMulT(a, b)
	for i := 0; i < a.r; i++ {
		for j := 0; j < b.r; j++ {
			o.a[i*b.r+j] = math.Max(0, an[i]+bn[j]-2*ab.at(i, j))
		}
	}
	return o
}
func trKernel(d *trMat, bw float64, lap bool) *trMat {
	o := trNewMat(d.r, d.c)
	for i, v := range d.a {
		if lap {
			o.a[i] = math.Exp(-math.Sqrt(v / bw))
		} else {
			o.a[i] = math.Exp(-v / bw)
		}
	}
	return o
}

// ---- Six-channel heteroscedastic guard-ring vMF ----

type trSpline struct {
	xmax  float64
	y, dy []float64
}
type trOpenEst struct{ kap1, ln1, kap3, ln3, kh1, lnh1, kh3, lnh3 []float64 }
type trVMFDec struct {
	r                        int
	spline                   *trSpline
	mu0, sc                  []float64
	P                        *trMat
	offset                   []float64
	MUnit                    *trMat
	kappa, rho, rhoSib, effN []float64
	open                     *trOpenEst
}

func trLogModifiedBessel(nu, x float64) float64 {
	if x == 0 {
		if nu == 0 {
			return 0
		}
		return math.Inf(-1)
	}
	xx := x * x / 4
	terms := make([]float64, 0, 256)
	lg, _ := math.Lgamma(nu + 1)
	for k := 0; k < 100000; k++ {
		lf, _ := math.Lgamma(float64(k) + 1)
		lp, _ := math.Lgamma(nu + float64(k) + 1)
		term := float64(k)*math.Log(xx) - lf - lp + lg
		terms = append(terms, term)
		if k > int(math.Ceil(xx))+int(nu)+20 && term < terms[0]-50 {
			break
		}
	}
	mx := terms[0]
	for _, v := range terms {
		if v > mx {
			mx = v
		}
	}
	s := 0.0
	for _, v := range terms {
		s += math.Exp(v - mx)
	}
	return nu*math.Log(x/2) - lg + mx + math.Log(s)
}
func trPsiExact(x float64, d int) float64 {
	if x < 1e-7 {
		lg, _ := math.Lgamma(.5 * float64(d))
		return -lg + x*x/(2*float64(d))
	}
	nu := .5*float64(d) - 1
	return trLogModifiedBessel(nu, x) + x - nu*math.Log(.5*x)
}
func trBuildSpline(d int) *trSpline {
	n, xmax := 513, 1400.0
	s := &trSpline{xmax: xmax, y: make([]float64, n), dy: make([]float64, n)}
	pz := trPsiExact(0, d)
	nu := .5*float64(d) - 1
	for i := 0; i < n; i++ {
		x := xmax * float64(i) / float64(n-1)
		s.y[i] = trPsiExact(x, d) - pz
		if i > 0 {
			s.dy[i] = math.Exp(trLogModifiedBessel(nu+1, x) - trLogModifiedBessel(nu, x))
		}
	}
	s.y[0] = 0
	return s
}
func trSplinePacked(s *trSpline) map[string]any {
	return map[string]any{"x_max": s.xmax, "y": trPackF64(s.y), "dy": trPackF64(s.dy)}
}
func trEvalSpline(s *trSpline, x float64) float64 {
	if x >= s.xmax {
		return s.y[len(s.y)-1] + s.dy[len(s.dy)-1]*(x-s.xmax)
	}
	x = math.Max(x, 0)
	h := s.xmax / float64(len(s.y)-1)
	pos := x / h
	k := min(int(math.Floor(pos)), len(s.y)-2)
	t := pos - float64(k)
	t2, t3 := t*t, t*t*t
	return (2*t3-3*t2+1)*s.y[k] + (t3-2*t2+t)*h*s.dy[k] + (-2*t3+3*t2)*s.y[k+1] + (t3-t2)*h*s.dy[k+1]
}
func trEvalSplineVec(s *trSpline, x []float64) []float64 {
	o := make([]float64, len(x))
	for i, v := range x {
		o[i] = trEvalSpline(s, v)
	}
	return o
}
func trBanerjee(rb float64, d int) float64 {
	rb = min(.96, max(.05, rb))
	return rb * (float64(d) - rb*rb) / math.Max(1-rb*rb, 1e-4)
}
func trWhiten(x *trMat, invSqrt []float64, w *trMat, damp []float64) *trMat {
	y := x.clone()
	for i := 0; i < y.r; i++ {
		for j := 0; j < y.c; j++ {
			y.a[i*y.c+j] *= invSqrt[j]
		}
	}
	if w.r > 0 {
		q := trMulT(y, w)
		for i := 0; i < q.r; i++ {
			for k := 0; k < q.c; k++ {
				q.a[i*q.c+k] *= damp[k]
			}
		}
		y = trMatSub(y, trMul(q, w))
	}
	return y
}
func trNormalizeRows(m *trMat) *trMat {
	o := m.clone()
	for i := 0; i < o.r; i++ {
		n := math.Max(trNorm(o.row(i)), 1e-12)
		for j := 0; j < o.c; j++ {
			o.a[i*o.c+j] /= n
		}
	}
	return o
}

func trFitVMF(x *trMat, src []int, classes int, prompts, efforts []string, splines map[int]*trSpline, cotPen float64, envKeys []string) (map[string]any, *trVMFDec, error) {
	n, d := x.r, x.c
	indices := trSubsetIndices(src, classes)
	cnt := make([]float64, classes)
	presentMask := make([]bool, classes)
	present := 0
	for c, ix := range indices {
		cnt[c] = float64(len(ix))
		presentMask[c] = len(ix) > 0
		if len(ix) > 0 {
			present++
		}
	}
	cm := trMeansByClass(x, src, classes)
	mu0 := make([]float64, d)
	for c := 0; c < classes; c++ {
		if presentMask[c] {
			for j, v := range cm.row(c) {
				mu0[j] += v / float64(present)
			}
		}
	}
	wr := make([]float64, n)
	for i, c := range src {
		wr[i] = 1 / cnt[c] / float64(present)
	}
	posStd := make([]float64, d)
	for i, c := range src {
		for j := 0; j < d; j++ {
			v := x.at(i, j) - cm.at(c, j)
			posStd[j] += wr[i] * v * v
		}
	}
	pos := []float64{}
	for j := range posStd {
		posStd[j] = math.Sqrt(posStd[j])
		if posStd[j] > 1e-8 {
			pos = append(pos, posStd[j])
		}
	}
	med := trMedian(pos)
	if math.IsNaN(med) {
		med = 1
	}
	sc := make([]float64, d)
	for j := range sc {
		sc[j] = math.Max(posStd[j], .15*med+1e-6)
	}
	z := trNewMat(n, d)
	for i := 0; i < n; i++ {
		for j := 0; j < d; j++ {
			z.a[i*d+j] = (x.at(i, j) - mu0[j]) / sc[j]
		}
	}
	byPK := map[string]map[int]bool{}
	for i, c := range src {
		if byPK[prompts[i]] == nil {
			byPK[prompts[i]] = map[int]bool{}
		}
		byPK[prompts[i]][c] = true
	}
	act := []string{}
	for p, s := range byPK {
		if len(s) >= 2 {
			act = append(act, p)
		}
	}
	sort.Strings(act)
	pmap := map[string]int{}
	for i, p := range act {
		pmap[p] = i
	}
	emap := map[string]int{}
	for i, e := range trNonlowEfforts {
		emap[e] = i
	}
	cols := classes + len(act) + len(trNonlowEfforts)
	a := trNewMat(n, cols)
	reg := make([]float64, cols)
	for i := 0; i < classes; i++ {
		reg[i] = trRegSource
	}
	for i, p := range act {
		if len(byPK[p]) == 2 {
			reg[classes+i] = trRegPairPrompt
		} else {
			reg[classes+i] = trRegPrompt
		}
	}
	for i := range trNonlowEfforts {
		reg[classes+len(act)+i] = trRegEffort
	}
	for i, c := range src {
		a.a[i*cols+c] = 1
		if k, ok := pmap[prompts[i]]; ok {
			a.a[i*cols+classes+k] = 1
		}
		if k, ok := emap[efforts[i]]; ok {
			a.a[i*cols+classes+len(act)+k] = 1
		}
	}
	// Sorted source/prompt CoT cells, including per-effort vectors.
	type sp struct {
		c    int
		base string
	}
	groups := map[sp]map[string][]int{}
	for i, c := range src {
		k := sp{c, strings.Split(prompts[i], "::")[0]}
		if groups[k] == nil {
			groups[k] = map[string][]int{}
		}
		groups[k][efforts[i]] = append(groups[k][efforts[i]], i)
	}
	gkeys := make([]sp, 0, len(groups))
	for k := range groups {
		gkeys = append(gkeys, k)
	}
	sort.Slice(gkeys, func(i, j int) bool {
		if gkeys[i].base == gkeys[j].base {
			return firstLow(groups[gkeys[i]]) < firstLow(groups[gkeys[j]])
		}
		return gkeys[i].base < gkeys[j].base
	})
	cotDiffs := [][]float64{}
	cotByEF := map[string][][]float64{}
	for _, k := range gkeys {
		em := groups[k]
		if len(em["low"]) == 0 {
			continue
		}
		zl := trRows(z, em["low"]).meanCols()
		for _, ef := range trNonlowEfforts {
			if len(em[ef]) > 0 {
				df := trVecSub(trRows(z, em[ef]).meanCols(), zl)
				cotDiffs = append(cotDiffs, df)
				cotByEF[ef] = append(cotByEF[ef], df)
			}
		}
	}
	g := trTMul(a, a)
	for i, v := range reg {
		g.a[i*g.c+i] += v
	}
	ginv, e := trInv(g)
	if e != nil {
		return nil, nil, e
	}
	theta := trMul(ginv, trTMul(a, z))
	muHat := trNewMat(classes, d)
	copy(muHat.a, theta.a[:classes*d])
	nu := trNewMat(len(act), d)
	if len(act) > 0 {
		copy(nu.a, theta.a[classes*d:(classes+len(act))*d])
	}
	eta := trNewMat(len(trNonlowEfforts), d)
	copy(eta.a, theta.a[(classes+len(act))*d:])
	effN := make([]float64, classes)
	for c := 0; c < classes; c++ {
		if presentMask[c] {
			effN[c] = 1 / math.Max(ginv.at(c, c), 1e-9)
		}
	}
	zadj, zenv := z.clone(), z.clone()
	for i, p := range prompts {
		if k, ok := pmap[p]; ok {
			for j := 0; j < d; j++ {
				zadj.a[i*d+j] -= nu.at(k, j)
			}
		}
		if k, ok := emap[efforts[i]]; ok {
			for j := 0; j < d; j++ {
				zadj.a[i*d+j] -= eta.at(k, j)
				zenv.a[i*d+j] -= eta.at(k, j)
			}
		}
	}
	res := trMatSub(z, trMul(a, theta))
	diagEps := make([]float64, d)
	for i := 0; i < n; i++ {
		for j := 0; j < d; j++ {
			diagEps[j] += wr[i] * res.at(i, j) * res.at(i, j)
		}
	}
	multi4 := []int{}
	for i, p := range act {
		if len(byPK[p]) >= 4 {
			multi4 = append(multi4, i)
		}
	}
	diagNu := make([]float64, d)
	useNu := multi4
	if len(multi4) < 2 {
		useNu = trRange(len(act))
	}
	if len(useNu) > 0 {
		for _, i := range useNu {
			for j, v := range nu.row(i) {
				diagNu[j] += v * v / float64(len(useNu))
			}
		}
	}
	dvec, invSqrt := make([]float64, d), make([]float64, d)
	for j := 0; j < d; j++ {
		dvec[j] = .6*(diagEps[j]+diagNu[j]) + .35
		invSqrt[j] = 1 / math.Sqrt(dvec[j])
	}
	uparts := []*trMat{res.scaleRows(func() []float64 {
		v := make([]float64, n)
		for i := range v {
			v[i] = math.Sqrt(.4 * wr[i])
		}
		return v
	}())}
	if len(useNu) > 0 {
		un := trRows(nu, useNu)
		for i := range un.a {
			un.a[i] *= math.Sqrt(.4 / float64(len(useNu)))
		}
		uparts = append(uparts, un)
	}
	deltaRaw := make([]float64, d)
	if len(cotDiffs) > 0 {
		for _, v := range cotDiffs {
			for j, x := range v {
				deltaRaw[j] += x / float64(len(cotDiffs)) * float64(len(cotDiffs)) / (float64(len(cotDiffs)) + 2)
			}
		}
		if cotPen > 0 {
			for _, ef := range trNonlowEfforts {
				ls := cotByEF[ef]
				if len(ls) > 0 {
					de := make([]float64, d)
					for _, v := range ls {
						for j, x := range v {
							de[j] += x / float64(len(ls)) * float64(len(ls)) / (float64(len(ls)) + 2)
						}
					}
					for j := range de {
						de[j] *= math.Sqrt(cotPen)
					}
					uparts = append(uparts, trMatFromRows([][]float64{de}))
				}
			}
		}
	}
	ulr := trVCat(uparts...)
	for i := 0; i < ulr.r; i++ {
		for j := 0; j < d; j++ {
			ulr.a[i*d+j] *= invSqrt[j]
		}
	}
	sv, wt, e := trRightSVD(ulr)
	if e != nil {
		return nil, nil, e
	}
	damp := make([]float64, len(sv))
	for i, s := range sv {
		damp[i] = 1 - 1/math.Sqrt(1+s*s)
	}
	mw := trWhiten(muHat, invSqrt, wt, damp)
	muBar := make([]float64, d)
	for c := 0; c < classes; c++ {
		if presentMask[c] {
			for j, v := range mw.row(c) {
				muBar[j] += v / float64(present)
			}
		}
	}
	mc := mw.clone()
	for i := 0; i < mc.r; i++ {
		for j := 0; j < d; j++ {
			mc.a[i*d+j] -= muBar[j]
		}
	}
	deltaW := trWhiten(trMatFromRows([][]float64{deltaRaw}), invSqrt, wt, damp).row(0)
	seedRows := [][]float64{}
	for c := 0; c < classes; c++ {
		if presentMask[c] {
			seedRows = append(seedRows, mc.row(c))
		}
	}
	if len(cotDiffs) > 0 {
		seedRows = append(seedRows, deltaW)
	}
	seed := trMatFromRows(seedRows)
	sb, vtSeed, e := trRightSVD(seed)
	if e != nil {
		return nil, nil, e
	}
	rank := 0
	for _, s := range sb {
		if s > 1e-10 {
			rank++
		}
	}
	rank = max(2, min(min(present, d), rank))
	if rank > vtSeed.r {
		rank = vtSeed.r
	}
	vsub := trRows(vtSeed, trRange(rank))
	for i := 0; i < rank; i++ {
		mx, mj := 0.0, 0
		for j, v := range vsub.row(i) {
			if math.Abs(v) > mx {
				mx = math.Abs(v)
				mj = j
			}
		}
		if vsub.at(i, mj) < 0 {
			for j := 0; j < d; j++ {
				vsub.a[i*d+j] *= -1
			}
		}
	}
	msub := trMulT(mc, vsub)
	empVar := make([]float64, rank)
	for c := 0; c < classes; c++ {
		if presentMask[c] {
			for k, v := range msub.row(c) {
				empVar[k] += v * v / float64(present)
			}
		}
	}
	meanInvEff := 0.0
	for c := 0; c < classes; c++ {
		if presentMask[c] {
			meanInvEff += 1 / math.Max(effN[c], 1) / float64(present)
		}
	}
	lamB := make([]float64, rank)
	for k := range lamB {
		lamB[k] = math.Max(empVar[k]-.5*meanInvEff, .05)
	}
	pproj := vsub.clone()
	if wt.r > 0 {
		pproj = trMatSub(pproj, trMul(trScaleCols(trMulT(vsub, wt), damp), wt))
	}
	for i := 0; i < pproj.r; i++ {
		for j := 0; j < d; j++ {
			pproj.a[i*d+j] *= invSqrt[j]
		}
	}
	pp := trPackMat(pproj, 8)
	pq := trUnpackMat(pp)
	offset := trMulVec(vsub, muBar)
	zsub := trMulT(zadj, pq)
	for i := 0; i < n; i++ {
		for k := 0; k < rank; k++ {
			zsub.a[i*rank+k] -= offset[k]
		}
	}
	utr := trNormalizeRows(zsub)
	rawR := make([]float64, classes)
	hasR := make([]bool, classes)
	nbase := make([]float64, classes)
	poolVals := []float64{}
	for c, ixAll := range indices {
		if !presentMask[c] {
			continue
		}
		ix := []int{}
		for _, i := range ixAll {
			if efforts[i] == "low" || efforts[i] == "unknown" {
				ix = append(ix, i)
			}
		}
		if len(ix) == 0 {
			ix = ixAll
		}
		nbase[c] = float64(len(ix))
		if len(ix) >= 2 {
			su := make([]float64, rank)
			for _, i := range ix {
				for k, v := range utr.row(i) {
					su[k] += v
				}
			}
			vals := make([]float64, len(ix))
			for j, i := range ix {
				other := trVecSub(su, utr.row(i))
				vals[j] = trDot(utr.row(i), trVecScale(other, 1/math.Max(trNorm(other), 1e-9)))
			}
			rawR[c] = math.Max(.12, trMean(vals))
			hasR[c] = true
			poolVals = append(poolVals, rawR[c])
		}
	}
	rpool := trMean(poolVals)
	if len(poolVals) == 0 {
		rpool = .55
	}
	meb := trNewMat(classes, rank)
	for c := 0; c < classes; c++ {
		for k := 0; k < rank; k++ {
			sh := effN[c] * lamB[k] / (effN[c]*lamB[k] + 1)
			meb.a[c*rank+k] = sh * msub.at(c, k)
		}
	}
	munit := trNormalizeRows(meb)
	rc, kappa, rho := make([]float64, classes), make([]float64, classes), make([]float64, classes)
	for c := 0; c < classes; c++ {
		web := math.Max(nbase[c]-1, 0) / (math.Max(nbase[c]-1, 0) + 5)
		rv := rpool
		if hasR[c] {
			rv = web*rawR[c] + (1-web)*rpool
		}
		rc[c] = rv * .8
		kappa[c] = trBanerjee(rc[c], rank)
		nec := effN[c] * 10 / (effN[c] + 10)
		rho[c] = kappa[c] * math.Max(nec, 1.1)
	}
	cos := trMulT(munit, munit)
	for i := 0; i < classes; i++ {
		cos.a[i*classes+i] = -1
	}
	rhoSib := make([]float64, classes)
	for c := 0; c < classes; c++ {
		vals := append([]float64(nil), cos.row(c)...)
		sort.Float64s(vals)
		top := .5
		if classes >= 3 {
			top = .72*vals[classes-1] + .28*vals[classes-2]
		} else if classes == 2 {
			top = vals[classes-1]
		}
		raw := trBanerjee(math.Max(.12, .84*top*(rc[c]/.8)), rank)
		rhoSib[c] = math.Min(raw, .72*rho[c])
	}
	// Out-of-sample leave-one-out residual geometry and guard rings.
	zenvW := trWhiten(zenv, invSqrt, wt, damp)
	for i := 0; i < n; i++ {
		for j := 0; j < d; j++ {
			zenvW.a[i*d+j] -= muBar[j]
		}
	}
	pres := []int{}
	for c := 0; c < classes; c++ {
		if presentMask[c] {
			pres = append(pres, c)
		}
	}
	loo := make([]float64, classes)
	hasLoo := make([]bool, classes)
	if len(pres) >= 2 {
		sums := trNewMat(len(pres), d)
		for pc, c := range pres {
			for _, i := range indices[c] {
				for j, v := range zenvW.row(i) {
					sums.a[pc*d+j] += v
				}
			}
		}
		means := sums.clone()
		for pc, c := range pres {
			for j := 0; j < d; j++ {
				means.a[pc*d+j] /= cnt[c]
			}
		}
		ge := trMulT(means, means).addDiag(1e-8)
		zdot := trMulT(zenvW, means)
		zn2 := make([]float64, n)
		for i := 0; i < n; i++ {
			zn2[i] = trDot(zenvW.row(i), zenvW.row(i))
		}
		for loc, c := range pres {
			nc := int(cnt[c])
			if nc < 2 {
				continue
			}
			oth := []int{}
			for j := range pres {
				if j != loc {
					oth = append(oth, j)
				}
			}
			goth := trSubMatrix(ge, oth, oth)
			goInv, e := trInv(goth)
			if e != nil {
				return nil, nil, e
			}
			sumN2 := trDot(sums.row(loc), sums.row(loc))
			sumDotOth := make([]float64, len(oth))
			for j, o := range oth {
				sumDotOth[j] = ge.at(loc, o) * float64(nc)
			}
			cs := []float64{}
			for _, i := range indices[c] {
				ziN2 := zn2[i]
				ziDotSum := zdot.at(i, loc) * float64(nc)
				muN2 := math.Max((sumN2-2*ziDotSum+ziN2)/float64((nc-1)*(nc-1)), 1e-12)
				ziDotMu := (ziDotSum - ziN2) / float64(nc-1)
				pz, pmu := make([]float64, len(oth)), make([]float64, len(oth))
				for j, o := range oth {
					pz[j] = zdot.at(i, o)
					pmu[j] = (sumDotOth[j] - pz[j]) / float64(nc-1)
				}
				wmu, wz := trMulVec(goInv, pmu), trMulVec(goInv, pz)
				zin := math.Max(trDot(pz, wz), 0)
				muin := math.Max(trDot(pmu, wmu), 0)
				dotin := trDot(pz, wmu)
				rem := math.Max(muN2-muin, 1e-12)
				along := (ziDotMu - dotin) / math.Sqrt(rem)
				zsub2 := math.Max(zin+along*along, 1e-12)
				musub2 := math.Max(muin+rem, 1e-12)
				cs = append(cs, ziDotMu/math.Sqrt(zsub2*musub2))
			}
			loo[c] = min(.70, max(.15, trMean(cs)))
			hasLoo[c] = true
		}
	}
	looVals := []float64{}
	for c := range loo {
		if hasLoo[c] {
			looVals = append(looVals, loo[c])
		}
	}
	r1pool := trMean(looVals)
	if len(looVals) == 0 {
		r1pool = .42
	}
	r1, r3 := make([]float64, classes), make([]float64, classes)
	for c := 0; c < classes; c++ {
		w := math.Max(cnt[c]-1, 0) / (math.Max(cnt[c]-1, 0) + 8)
		v := r1pool
		if hasLoo[c] {
			v = w*loo[c] + (1-w)*r1pool
		}
		r1[c] = min(.66, max(.18, v))
		mu2 := r1[c] * r1[c] / math.Max(1-r1[c]*r1[c], .1)
		r3[c] = min(.76, max(.25, math.Sqrt(mu2/(mu2+.46))))
	}
	rh1, rh3 := make([]float64, classes), make([]float64, classes)
	for c := 0; c < classes; c++ {
		maxcos := .45
		if classes > 1 {
			maxcos = -1
			for _, v := range cos.row(c) {
				maxcos = math.Max(maxcos, v)
			}
		}
		mc := min(.92, max(.35, maxcos))
		rh1[c] = min(.44, max(.10, .68*r1[c]*mc))
		rh3[c] = min(.54, max(.12, .68*r3[c]*mc))
	}
	kap1, kap3, kh1, kh3 := make([]float64, classes), make([]float64, classes), make([]float64, classes), make([]float64, classes)
	for c := 0; c < classes; c++ {
		kap1[c] = trBanerjee(r1[c], rank)
		kap3[c] = trBanerjee(r3[c], rank)
		kh1[c] = trBanerjee(rh1[c], rank)
		kh3[c] = trBanerjee(rh3[c], rank)
	}
	if envKeys != nil {
		nenv := make([]float64, classes)
		need := false
		for c, ix := range indices {
			if presentMask[c] {
				s := map[string]bool{}
				for _, i := range ix {
					s[envKeys[i]] = true
				}
				nenv[c] = float64(len(s))
				if nenv[c] > 0 && nenv[c] < 6 {
					need = true
				}
			}
		}
		if need {
			well := []float64{}
			anyWell := false
			for c := 0; c < classes; c++ {
				if nenv[c] >= 9 {
					anyWell = true
				}
			}
			for c := 0; c < classes; c++ {
				if (anyWell && nenv[c] >= 9) || (!anyWell && presentMask[c]) {
					well = append(well, kappa[c])
				}
			}
			kp := trMedian(well)
			k1arr, k3arr := []float64{}, []float64{}
			for c := 0; c < classes; c++ {
				if (anyWell && nenv[c] >= 9) || (!anyWell && presentMask[c]) {
					k1arr = append(k1arr, kap1[c])
					k3arr = append(k3arr, kap3[c])
				}
			}
			k1p, k3p := trMedian(k1arr), trMedian(k3arr)
			for c := 0; c < classes; c++ {
				ne := nenv[c]
				if ne > 0 && ne < 6 {
					effN[c] = math.Min(effN[c], 2.2*ne)
					wk := math.Max(ne-3, 0) / (math.Max(ne-3, 0) + 5)
					kappa[c] = wk*math.Min(kappa[c], 1.05*kp) + (1-wk)*kp
					rho[c] = kappa[c] * math.Max(.45, ne*ne/(ne+12))
					rhoSib[c] = math.Min(rhoSib[c], .72*rho[c])
					kap1[c] = wk*math.Min(kap1[c], 1.05*k1p) + (1-wk)*k1p
					kap3[c] = wk*math.Min(kap3[c], 1.05*k3p) + (1-wk)*k3p
				}
			}
		}
	}
	spline := splines[rank]
	if spline == nil {
		spline = trBuildSpline(rank)
		splines[rank] = spline
	}
	open := &trOpenEst{kap1: kap1, ln1: trEvalSplineVec(spline, kap1), kap3: kap3, ln3: trEvalSplineVec(spline, kap3), kh1: kh1, lnh1: trEvalSplineVec(spline, kh1), kh3: kh3, lnh3: trEvalSplineVec(spline, kh3)}
	mu0p, scp := trPackF32(mu0), trPackF32(sc)
	openMap := map[string]any{"kap1": trPackF64(open.kap1), "ln1": trPackF64(open.ln1), "kap3": trPackF64(open.kap3), "ln3": trPackF64(open.ln3), "kh1": trPackF64(open.kh1), "lnh1": trPackF64(open.lnh1), "kh3": trPackF64(open.kh3), "lnh3": trPackF64(open.lnh3)}
	packed := map[string]any{"r": rank, "mu0": mu0p, "sc": scp, "P_proj": pp, "offset_sub": trPackF64(offset), "M_unit_base": trPackF64(munit.a), "kappa_c": trPackF64(kappa), "rho_c": trPackF64(rho), "rho_sib": trPackF64(rhoSib), "eff_n": trPackF64(effN), "open_est": openMap}
	dec := &trVMFDec{r: rank, spline: spline, mu0: trUnpackF64(mu0p), sc: trUnpackF64(scp), P: pq, offset: offset, MUnit: munit, kappa: kappa, rho: rho, rhoSib: rhoSib, effN: effN, open: open}
	return packed, dec, nil
}
func firstLow(m map[string][]int) int {
	if x := m["low"]; len(x) > 0 {
		return x[0]
	}
	return 0
}
func trSubMatrix(m *trMat, r, c []int) *trMat {
	o := trNewMat(len(r), len(c))
	for i, ri := range r {
		for j, cj := range c {
			o.a[i*o.c+j] = m.at(ri, cj)
		}
	}
	return o
}

// ---- Sparse ET + macro/subliminal clean refiner ----

type trSparseET struct {
	ix []int
	v  []float64
}

func trSparseDot(e trSparseET, w []float64) float64 {
	s := 0.0
	for i, k := range e.ix {
		if k >= 0 && k < len(w) {
			s += e.v[i] * w[k]
		}
	}
	return s
}
func trETOrig(e trSparseET) trSparseET {
	if len(e.ix) > 0 && e.ix[len(e.ix)-1] >= trETOrigDim {
		o := trSparseET{}
		for i, k := range e.ix {
			if k < trETOrigDim {
				o.ix = append(o.ix, k)
				o.v = append(o.v, e.v[i])
			}
		}
		return o
	}
	return e
}

type trPromptClass struct {
	p string
	c int
}
type trRefPair struct {
	a, b                   int
	w1, m1                 []float64
	wi                     []int
	wv                     []float64
	emid                   float64
	w2, m2, muA, muB, var2 []float64
	rel                    float64
}
type trRefDec struct {
	muC, scC, muG, scG []float64
	pairs              []trRefPair
}

func trSparseMap(wi []int, wv []float64) map[int]float64 {
	m := make(map[int]float64, len(wi))
	for i, k := range wi {
		m[k] = wv[i]
	}
	return m
}
func trMatrixCov(m *trMat, unbiased bool) *trMat {
	o := trNewMat(m.c, m.c)
	if m.r == 0 {
		return o
	}
	mean := m.meanCols()
	den := float64(m.r)
	if unbiased && m.r > 1 {
		den = float64(m.r - 1)
	}
	for i := 0; i < m.r; i++ {
		for j := 0; j < m.c; j++ {
			a := m.at(i, j) - mean[j]
			for k := 0; k < m.c; k++ {
				o.a[j*m.c+k] += a * (m.at(i, k) - mean[k]) / den
			}
		}
	}
	return o
}
func trColVar(m *trMat) []float64 {
	mean := m.meanCols()
	o := make([]float64, m.c)
	if m.r == 0 {
		return o
	}
	for i := 0; i < m.r; i++ {
		for j := 0; j < m.c; j++ {
			d := m.at(i, j) - mean[j]
			o[j] += d * d / float64(m.r)
		}
	}
	return o
}
func trUniqueSorted(in []int) []int {
	if len(in) == 0 {
		return []int{}
	}
	sort.Ints(in)
	o := in[:1]
	for _, v := range in[1:] {
		if v != o[len(o)-1] {
			o = append(o, v)
		}
	}
	return o
}
func trTopSparse(indices []int, values, importance []float64, keep int) ([]int, []float64) {
	if len(indices) <= keep {
		return indices, values
	}
	ix := trRange(len(indices))
	sort.Slice(ix, func(i, j int) bool { return importance[ix[i]] > importance[ix[j]] })
	ix = ix[:keep]
	sort.Slice(ix, func(i, j int) bool { return indices[ix[i]] < indices[ix[j]] })
	ii, vv := make([]int, keep), make([]float64, keep)
	for j, k := range ix {
		ii[j] = indices[k]
		vv[j] = values[k]
	}
	return ii, vv
}

func trFitCleanRefiner(xcdf, xgeom *trMat, etRows []trSparseET, src []int, classes int, prompts, efforts []string, munit *trMat) (map[string]any, *trRefDec, error) {
	indices := trSubsetIndices(src, classes)
	zcdf, muC, scC, _, _ := trBalancedStandardize(xcdf, src, classes, false)
	zg, muG, scG, _, _ := trBalancedStandardize(xgeom, src, classes, false)
	for j := range scC {
		scC[j] = scC[j] - 1e-8 + 1e-6
	}
	for i := 0; i < zcdf.r; i++ {
		for j := 0; j < zcdf.c; j++ {
			zcdf.a[i*zcdf.c+j] = (xcdf.at(i, j) - muC[j]) / scC[j]
		}
	}
	for j := range scG {
		scG[j] = scG[j] - 1e-8 + 1e-6
	}
	for i := 0; i < zg.r; i++ {
		for j := 0; j < zg.c; j++ {
			zg.a[i*zg.c+j] = (xgeom.at(i, j) - muG[j]) / scG[j]
		}
	}
	type sp struct {
		c int
		p string
	}
	bySP := map[sp]map[string][]int{}
	byPR := map[string]map[int][]int{}
	for i, c := range src {
		k := sp{c, prompts[i]}
		if bySP[k] == nil {
			bySP[k] = map[string][]int{}
		}
		bySP[k][efforts[i]] = append(bySP[k][efforts[i]], i)
		if efforts[i] == "low" || efforts[i] == "unknown" {
			if byPR[prompts[i]] == nil {
				byPR[prompts[i]] = map[int][]int{}
			}
			byPR[prompts[i]][c] = append(byPR[prompts[i]][c], i)
		}
	}
	keys := make([]sp, 0, len(bySP))
	for k := range bySP {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].p == keys[j].p {
			return firstLow(bySP[keys[i]]) < firstLow(bySP[keys[j]])
		}
		return keys[i].p < keys[j].p
	})
	cotSub, cotMG := [][]float64{}, [][]float64{}
	combineMG := func(ix []int) []float64 {
		return append(trMeanColsSelected(zcdf, ix, macroCols), trRows(zg, ix).meanCols()...)
	}
	for _, k := range keys {
		em := bySP[k]
		if len(em["low"]) == 0 {
			continue
		}
		ls := trMeanColsSelected(zcdf, em["low"], subliminalCols)
		lm := combineMG(em["low"])
		for _, ef := range trNonlowEfforts {
			if len(em[ef]) > 0 {
				cotSub = append(cotSub, trVecSub(trMeanColsSelected(zcdf, em[ef], subliminalCols), ls))
				cotMG = append(cotMG, trVecSub(combineMG(em[ef]), lm))
			}
		}
	}
	dsub := trMeanVectors(cotSub, len(subliminalCols))
	dmg := trMeanVectors(cotMG, len(macroCols)+xgeom.c)
	et := make([]trSparseET, len(etRows))
	for i, e := range etRows {
		et[i] = trETOrig(e)
	}
	cellET := map[trPromptClass]trSparseET{}
	for p, sm := range byPR {
		for c, ix := range sm {
			k := trPromptClass{p, c}
			if len(ix) == 1 {
				cellET[k] = et[ix[0]]
			} else {
				sum := map[int]float64{}
				for _, i := range ix {
					for j, id := range et[i].ix {
						sum[id] += et[i].v[j] / float64(len(ix))
					}
				}
				ids := make([]int, 0, len(sum))
				for id := range sum {
					ids = append(ids, id)
				}
				sort.Ints(ids)
				e := trSparseET{ix: ids, v: make([]float64, len(ids))}
				for j, id := range ids {
					e.v[j] = sum[id]
				}
				cellET[k] = e
			}
		}
	}
	cos := trMulT(munit, munit)
	bufD, bufS, wet := make([]float64, trETOrigDim), make([]float64, trETOrigDim), make([]float64, trETOrigDim)
	pairs := []trRefPair{}
	packedPairs := []any{}
	for a := 0; a < classes; a++ {
		if len(indices[a]) == 0 {
			continue
		}
		for b := a + 1; b < classes; b++ {
			if len(indices[b]) == 0 || cos.at(a, b) <= trSiblingCosThreshold {
				continue
			}
			shared := []string{}
			for p, sm := range byPR {
				if len(sm[a]) > 0 && len(sm[b]) > 0 {
					shared = append(shared, p)
				}
			}
			sort.Strings(shared)
			if len(shared) < trSiblingMinShared {
				continue
			}
			za, zb := trNewMat(len(shared), len(subliminalCols)), trNewMat(len(shared), len(subliminalCols))
			for i, p := range shared {
				copy(za.row(i), trMeanColsSelected(zcdf, byPR[p][a], subliminalCols))
				copy(zb.row(i), trMeanColsSelected(zcdf, byPR[p][b], subliminalCols))
			}
			pd1 := trMatSub(za, zb)
			cov := trMatrixCov(pd1, true)
			dv := trColVar(pd1)
			sw := trMatScale(cov, .3)
			for j := 0; j < sw.c; j++ {
				for k := 0; k < sw.c; k++ {
					if j == k {
						sw.a[j*sw.c+k] += .7*dv[j] + .6 + 6*dsub[j]*dsub[k]
					} else {
						sw.a[j*sw.c+k] += 6 * dsub[j] * dsub[k]
					}
				}
			}
			w1, e := trSolveVec(sw, pd1.meanCols())
			if e != nil {
				return nil, nil, e
			}
			std := math.Sqrt(trVar(trMulVec(pd1, w1))) + 1e-6
			for j := range w1 {
				w1[j] /= std
			}
			m1 := trVecScale(trVecAdd(za.meanCols(), zb.meanCols()), .5)
			invP := 1 / float64(len(shared))
			touched := []int{}
			for _, p := range shared {
				ea, eb := cellET[trPromptClass{p, a}], cellET[trPromptClass{p, b}]
				for i, k := range ea.ix {
					bufD[k] += ea.v[i] * invP
					bufS[k] += ea.v[i] * invP
					touched = append(touched, k)
				}
				for i, k := range eb.ix {
					bufD[k] -= eb.v[i] * invP
					bufS[k] += eb.v[i] * invP
					touched = append(touched, k)
				}
			}
			ut := trUniqueSorted(touched)
			wv := make([]float64, len(ut))
			imp := make([]float64, len(ut))
			for i, k := range ut {
				wv[i] = bufD[k] / (bufS[k] + .015)
				imp[i] = math.Abs(bufD[k] * wv[i])
				bufD[k], bufS[k] = 0, 0
			}
			ut, wv = trTopSparse(ut, wv, imp, 512)
			for i, k := range ut {
				wet[k] = wv[i]
			}
			sae, sbe := make([]float64, len(shared)), make([]float64, len(shared))
			for i, p := range shared {
				sae[i] = trSparseDot(cellET[trPromptClass{p, a}], wet)
				sbe[i] = trSparseDot(cellET[trPromptClass{p, b}], wet)
			}
			emid := .5 * (trMean(sae) + trMean(sbe))
			estd := math.Sqrt(trVar(trVecSub(sae, sbe))) + 1e-6
			for i := range wv {
				wv[i] /= estd
			}
			emid /= estd
			keepix, keepv := []int{}, []float64{}
			for i, k := range ut {
				wet[k] = 0
				if math.Abs(wv[i]) > 2e-4 {
					keepix = append(keepix, k)
					keepv = append(keepv, wv[i])
					wet[k] = wv[i]
				}
			}
			zam, zbm := trNewMat(len(shared), len(dmg)), trNewMat(len(shared), len(dmg))
			for i, p := range shared {
				copy(zam.row(i), combineMG(byPR[p][a]))
				copy(zbm.row(i), combineMG(byPR[p][b]))
			}
			pd2 := trMatSub(zam, zbm)
			dvar := trColVar(pd2)
			invd := make([]float64, len(dvar))
			for i, v := range dvar {
				invd[i] = 1 / (.8*v + .7)
			}
			md2 := pd2.meanCols()
			udmg := make([]float64, len(dmg))
			for i := range udmg {
				udmg[i] = dmg[i] * invd[i]
			}
			factor := 16 * trDot(udmg, md2) / (1 + 16*trDot(dmg, udmg))
			w2 := make([]float64, len(dmg))
			for i := range w2 {
				w2[i] = md2[i]*invd[i] - factor*udmg[i]
			}
			std2 := math.Sqrt(trVar(trMulVec(pd2, w2))) + 1e-6
			for i := range w2 {
				w2[i] /= std2
			}
			m2 := trVecScale(trVecAdd(zam.meanCols(), zbm.meanCols()), .5)
			ixa, ixb := []int{}, []int{}
			for _, p := range shared {
				ixa = append(ixa, byPR[p][a]...)
				ixb = append(ixb, byPR[p][b]...)
			}
			c2 := func(ix []int) *trMat {
				out := trNewMat(len(ix), 2)
				for i, gi := range ix {
					etsc := trSparseDot(et[gi], wet) - emid
					s1 := 0.0
					for j, col := range subliminalCols {
						s1 += (zcdf.at(gi, col) - m1[j]) * w1[j]
					}
					s1 = .55*s1 + .45*etsc
					mg := append(trSelectRowCols(zcdf, gi, macroCols), zg.row(gi)...)
					s2 := trDot(trVecSub(mg, m2), w2)
					out.a[i*2], out.a[i*2+1] = s1, s2
				}
				return out
			}
			ca, cb := c2(ixa), c2(ixb)
			for _, k := range keepix {
				wet[k] = 0
			}
			muA, muB := ca.meanCols(), cb.meanCols()
			var2 := make([]float64, 2)
			for j := 0; j < 2; j++ {
				var2[j] = .5*(trVar(column(ca, j))+trVar(column(cb, j))) + .3
			}
			rel := float64(len(shared)) / (float64(len(shared)) + 6)
			w1p, m1p, w2p, m2p := trPackF32(w1), trPackF32(m1), trPackF32(w2), trPackF32(m2)
			var wvp any = ""
			var wip any = ""
			if len(keepv) > 0 {
				wvp = trPackF32(keepv)
				wip = trPackI32(keepix)
			}
			pairs = append(pairs, trRefPair{a: a, b: b, w1: trUnpackF64(w1p), m1: trUnpackF64(m1p), wi: keepix, wv: trDecodeMaybeF32(wvp), emid: emid, w2: trUnpackF64(w2p), m2: trUnpackF64(m2p), muA: muA, muB: muB, var2: var2, rel: rel})
			packedPairs = append(packedPairs, map[string]any{"a": a, "b": b, "w1": w1p, "m1": m1p, "wi": wip, "wv": wvp, "emid": emid, "w2": w2p, "m2": m2p, "mu_a": trPackF64(muA), "mu_b": trPackF64(muB), "var2": trPackF64(var2), "rel": rel})
		}
	}
	mucp, sccp, mugp, scgp := trPackF32(muC), trPackF32(scC), trPackF32(muG), trPackF32(scG)
	packed := map[string]any{"mu_c": mucp, "sc_c": sccp, "mu_g": mugp, "sc_g": scgp, "pairs": packedPairs}
	dec := &trRefDec{muC: trUnpackF64(mucp), scC: trUnpackF64(sccp), muG: trUnpackF64(mugp), scG: trUnpackF64(scgp), pairs: pairs}
	return packed, dec, nil
}
func trDecodeMaybeF32(v any) []float64 {
	if s, ok := v.(string); ok && s == "" {
		return []float64{}
	}
	return trUnpackF64(v)
}
func trMeanColsSelected(m *trMat, ix, cols []int) []float64 {
	o := make([]float64, len(cols))
	if len(ix) == 0 {
		return o
	}
	for _, i := range ix {
		for j, c := range cols {
			o[j] += m.at(i, c) / float64(len(ix))
		}
	}
	return o
}
func trSelectRowCols(m *trMat, i int, cols []int) []float64 {
	o := make([]float64, len(cols))
	for j, c := range cols {
		o[j] = m.at(i, c)
	}
	return o
}
func trMeanVectors(v [][]float64, d int) []float64 {
	o := make([]float64, d)
	if len(v) == 0 {
		return o
	}
	for _, x := range v {
		for j := range o {
			o[j] += x[j] / float64(len(v))
		}
	}
	return o
}
func column(m *trMat, j int) []float64 {
	o := make([]float64, m.r)
	for i := range o {
		o[i] = m.at(i, j)
	}
	return o
}

// ---- Block-4 unpaired-covariance sibling expert ----

type trB4Scaler struct {
	mu, sc []float64
	uc     *trMat
	dmp    []float64
}
type trB4Pair struct {
	a, b                    int
	ws, mids                [][]float64
	wi                      []int
	wv                      []float64
	emid, bias, rel, vmfMid float64
}
type trB4Dec struct {
	scalers []trB4Scaler
	pairs   []trB4Pair
}
type trCell struct{ p, e string }

func trFitBlock4(blocks []*trMat, etRows []trSparseET, src []int, classes int, prompts, efforts, envKeys []string, lamCS []float64) (map[string]any, *trB4Dec, error) {
	nb := len(blocks)
	indices := trSubsetIndices(src, classes)
	present := make([]bool, classes)
	npres := 0
	for c, ix := range indices {
		present[c] = len(ix) > 0
		if len(ix) > 0 {
			npres++
		}
	}
	wt := make([]float64, len(src))
	for i, c := range src {
		wt[i] = 1 / (float64(npres) * float64(len(indices[c])))
	}
	zb := make([]*trMat, nb)
	scalers := make([]trB4Scaler, nb)
	for bi, x := range blocks {
		z, mu, sc, _, _ := trBalancedStandardize(x, src, classes, false)
		for j := range sc {
			sc[j] = sc[j] - 1e-8 + 1e-6
		}
		for i := 0; i < x.r; i++ {
			for j := 0; j < x.c; j++ {
				z.a[i*x.c+j] = (x.at(i, j) - mu[j]) / sc[j]
			}
		}
		zb[bi] = z
		scalers[bi] = trB4Scaler{mu: mu, sc: sc, uc: trNewMat(0, x.c), dmp: []float64{}}
	}
	cm0 := trMeansByClass(zb[0], src, classes)
	cm0 = trNormalizeRows(cm0)
	cos := trMulT(cm0, cm0)
	byPE := map[trCell]map[int][]int{}
	for i, c := range src {
		k := trCell{prompts[i], efforts[i]}
		if byPE[k] == nil {
			byPE[k] = map[int][]int{}
		}
		byPE[k][c] = append(byPE[k][c], i)
	}
	pairsOut := []trB4Pair{}
	packedPairs := []any{}
	wet1 := make([]float64, trETExtDim+8)
	for ac := 0; ac < classes; ac++ {
		if !present[ac] {
			continue
		}
		for bc := ac + 1; bc < classes; bc++ {
			if !present[bc] {
				continue
			}
			cosAB := cos.at(ac, bc)
			minN := min(len(indices[ac]), len(indices[bc]))
			cells := []trCell{}
			for k, sm := range byPE {
				if len(sm[ac]) > 0 && len(sm[bc]) > 0 {
					cells = append(cells, k)
				}
			}
			sort.Slice(cells, func(i, j int) bool {
				if cells[i].p == cells[j].p {
					return cells[i].e < cells[j].e
				}
				return cells[i].p < cells[j].p
			})
			pset := map[string]bool{}
			for _, k := range cells {
				pset[k.p] = true
			}
			mp := len(pset)
			multi := minN >= 42 && mp >= 15 && cosAB > .40
			twin := cosAB >= .72 && mp >= 12
			if !multi && !twin {
				continue
			}
			useNB := nb
			if !multi {
				useNB = min(4, nb)
			}
			allAB := append(append([]int{}, indices[ac]...), indices[bc]...)
			na := len(indices[ac])
			uenv := map[string]bool{}
			for _, i := range allAB {
				uenv[envKeys[i]] = true
			}
			evs := sortedKeys(uenv)
			abBlk := make([]int, len(allAB))
			cellBlk := make([]int, len(cells))
			nblks := 0
			evToBlk := map[string]int{}
			if len(evs) >= 4 {
				nblks = min(12, len(evs))
				for i, e := range evs {
					evToBlk[e] = i % nblks
				}
				for i, g := range allAB {
					abBlk[i] = evToBlk[envKeys[g]]
				}
				for i, k := range cells {
					g := byPE[k][ac][0]
					cellBlk[i] = evToBlk[envKeys[g]]
				}
			} else {
				ps := map[string]bool{}
				for _, i := range allAB {
					ps[prompts[i]] = true
				}
				pkeys := sortedKeys(ps)
				if len(pkeys) < 4 {
					continue
				}
				nblks = min(8, len(pkeys))
				for i, p := range pkeys {
					evToBlk[p] = i % nblks
				}
				for i, g := range allAB {
					abBlk[i] = evToBlk[prompts[g]]
				}
				for i, k := range cells {
					cellBlk[i] = evToBlk[k.p]
				}
			}
			oofValid := make([]bool, len(allAB))
			for b := 0; b < nblks; b++ {
				ca, cb := 0, 0
				for i := 0; i < na; i++ {
					if abBlk[i] != b {
						ca++
					}
				}
				for i := na; i < len(allAB); i++ {
					if abBlk[i] != b {
						cb++
					}
				}
				if ca >= 3 && cb >= 3 {
					for i, bv := range abBlk {
						if bv == b {
							oofValid[i] = true
						}
					}
				}
			}
			validA, validB := 0, 0
			for i, v := range oofValid {
				if v {
					if i < na {
						validA++
					} else {
						validB++
					}
				}
			}
			if validA < 6 || validB < 6 {
				continue
			}
			oof := trNewMat(len(allAB), useNB+2)
			wsFull, midsFull := make([][]float64, useNB), make([][]float64, useNB)
			failed := false
			for bi := 0; bi < useNB; bi++ {
				z1 := zb[bi]
				zab := trRows(z1, allAB)
				cd, cs := trNewMat(len(cells), z1.c), trNewMat(len(cells), z1.c)
				for ci, k := range cells {
					ma := trRows(z1, byPE[k][ac]).meanCols()
					mb := trRows(z1, byPE[k][bc]).meanCols()
					copy(cd.row(ci), trVecSub(ma, mb))
					copy(cs.row(ci), trVecScale(trVecAdd(ma, mb), .5))
				}
				gall := trMulT(zab, zab)
				lamC := .08
				if bi < len(lamCS) {
					lamC = lamCS[bi]
				}
				fit := func(exclude int) ([]float64, []float64, error) {
					la, lb := []int{}, []int{}
					for i := 0; i < na; i++ {
						if exclude < 0 || abBlk[i] != exclude {
							la = append(la, i)
						}
					}
					for i := na; i < len(allAB); i++ {
						if exclude < 0 || abBlk[i] != exclude {
							lb = append(lb, i)
						}
					}
					nna, nnb := len(la), len(lb)
					if nna == 0 || nnb == 0 {
						return nil, nil, errors.New("empty sibling fold")
					}
					sa, sb := 1/(2*math.Sqrt(float64(nna))), 1/(2*math.Sqrt(float64(nnb)))
					zaRows, zbRows := trRows(zab, la), trRows(zab, lb)
					ma, mb := zaRows.meanCols(), zbRows.meanCols()
					gaa := trCenterGram(trSubMatrix(gall, la, la))
					gbb := trCenterGram(trSubMatrix(gall, lb, lb))
					gab := trCenterCrossGram(trSubMatrix(gall, la, lb))
					tra, trb := math.Max(matrixTrace(gaa)/float64(nna), 0), math.Max(matrixTrace(gbb)/float64(nnb), 0)
					cmMask := make([]bool, len(cells))
					ncsub := 0
					for i := range cmMask {
						cmMask[i] = exclude < 0 || cellBlk[i] != exclude
						if cmMask[i] {
							ncsub++
						}
					}
					delta, mid := trVecSub(ma, mb), trVecScale(trVecAdd(ma, mb), .5)
					if ncsub >= 4 {
						dm, mm := make([]float64, z1.c), make([]float64, z1.c)
						for i, ok := range cmMask {
							if ok {
								for j := 0; j < z1.c; j++ {
									dm[j] += cd.at(i, j) / float64(ncsub)
									mm[j] += cs.at(i, j) / float64(ncsub)
								}
							}
						}
						if ncsub >= 12 {
							delta, mid = dm, mm
						} else {
							wf := float64(ncsub) / (float64(ncsub) + 6)
							for j := 0; j < z1.c; j++ {
								delta[j] = (1-wf)*delta[j] + wf*dm[j]
								mid[j] = (1-wf)*mid[j] + wf*mm[j]
							}
						}
					}
					lam := lamC*(tra+trb)/float64(z1.c) + .03
					g := trNewMat(nna+nnb, nna+nnb)
					for i := 0; i < nna; i++ {
						for j := 0; j < nna; j++ {
							g.a[i*g.c+j] = sa * sa * gaa.at(i, j)
						}
						for j := 0; j < nnb; j++ {
							g.a[i*g.c+nna+j] = sa * sb * gab.at(i, j)
							g.a[(nna+j)*g.c+i] = g.a[i*g.c+nna+j]
						}
					}
					for i := 0; i < nnb; i++ {
						for j := 0; j < nnb; j++ {
							g.a[(nna+i)*g.c+nna+j] = sb * sb * gbb.at(i, j)
						}
					}
					for i := 0; i < g.r; i++ {
						g.a[i*g.c+i] += lam
					}
					rhs := make([]float64, 0, g.r)
					md := trDot(ma, delta)
					for _, i := range la {
						rhs = append(rhs, sa*(trDot(zab.row(i), delta)-md))
					}
					md = trDot(mb, delta)
					for _, i := range lb {
						rhs = append(rhs, sb*(trDot(zab.row(i), delta)-md))
					}
					corr, e := trSolveVec(g, rhs)
					if e != nil {
						return nil, nil, e
					}
					utc := make([]float64, z1.c)
					sca := 0.0
					for _, v := range corr[:nna] {
						sca += v
					}
					for j := 0; j < z1.c; j++ {
						saVec, sbVec := 0.0, 0.0
						for ii, i := range la {
							saVec += corr[ii] * zab.at(i, j)
						}
						for ii, i := range lb {
							sbVec += corr[nna+ii] * zab.at(i, j)
						}
						utc[j] = sa*(saVec-sca*ma[j]) + sb*(sbVec-(sumFloat(corr[nna:]))*mb[j])
					}
					w := make([]float64, z1.c)
					for j := range w {
						w[j] = (delta[j] - utc[j]) / lam
					}
					return w, mid, nil
				}
				for b := 0; b < nblks; b++ {
					caN, cbN := 0, 0
					for i := 0; i < na; i++ {
						if abBlk[i] != b {
							caN++
						}
					}
					for i := na; i < len(allAB); i++ {
						if abBlk[i] != b {
							cbN++
						}
					}
					if caN >= 3 && cbN >= 3 {
						w, mid, e := fit(b)
						if e != nil {
							return nil, nil, e
						}
						for loc, bv := range abBlk {
							if bv == b {
								s := 0.0
								for j := 0; j < z1.c; j++ {
									s += (zab.at(loc, j) - mid[j]) * w[j]
								}
								oof.a[loc*oof.c+bi] = s
							}
						}
					}
				}
				w, mid, e := fit(-1)
				if e != nil {
					failed = true
					break
				}
				wsFull[bi], midsFull[bi] = w, mid
			}
			if failed {
				continue
			}
			fitET := func(exclude int) ([]int, []float64, float64, error) {
				cix := []int{}
				for i, b := range cellBlk {
					if exclude < 0 || b != exclude {
						cix = append(cix, i)
					}
				}
				if len(cix) == 0 {
					return []int{}, []float64{}, 0, nil
				}
				invC := 1 / float64(len(cix))
				bd, bs := make([]float64, trETOrigDim), make([]float64, trETOrigDim)
				touched := []int{}
				for _, ci := range cix {
					k := cells[ci]
					aa := byPE[k][ac]
					bb := byPE[k][bc]
					for _, gi := range aa {
						e := etRows[gi]
						for j, id := range e.ix {
							if id < trETOrigDim {
								v := e.v[j] * invC / float64(len(aa))
								bd[id] += v
								bs[id] += v
								touched = append(touched, id)
							}
						}
					}
					for _, gi := range bb {
						e := etRows[gi]
						for j, id := range e.ix {
							if id < trETOrigDim {
								v := e.v[j] * invC / float64(len(bb))
								bd[id] -= v
								bs[id] += v
								touched = append(touched, id)
							}
						}
					}
				}
				ut := trUniqueSorted(touched)
				if len(ut) == 0 {
					return ut, []float64{}, 0, nil
				}
				wv, imp := make([]float64, len(ut)), make([]float64, len(ut))
				for i, k := range ut {
					wv[i] = bd[k] / (bs[k] + .018)
					imp[i] = math.Abs(bd[k] * wv[i])
				}
				ut, wv = trTopSparse(ut, wv, imp, 1024)
				for i, k := range ut {
					wet1[k] = wv[i]
				}

				em := 0.0
				for _, ci := range cix {
					k := cells[ci]
					av, bv := 0.0, 0.0
					for _, gi := range byPE[k][ac] {
						av += trSparseDotOrig(etRows[gi], wet1) / float64(len(byPE[k][ac]))
					}
					for _, gi := range byPE[k][bc] {
						bv += trSparseDotOrig(etRows[gi], wet1) / float64(len(byPE[k][bc]))
					}
					em += .5 * (av + bv) / float64(len(cix))
				}

				return ut, wv, em, nil
			}
			for b := 0; b < nblks; b++ {
				caN, cbN := 0, 0
				for i := 0; i < na; i++ {
					if abBlk[i] != b {
						caN++
					}
				}
				for i := na; i < len(allAB); i++ {
					if abBlk[i] != b {
						cbN++
					}
				}
				if caN >= 3 && cbN >= 3 {
					ut, _, em, e := fitET(b)
					if e != nil {
						failed = true
						break
					}
					for loc, bv := range abBlk {
						if bv == b {
							e := etRows[allAB[loc]]
							oof.a[loc*oof.c+useNB] = trSparseDot(e, wet1) - em
							oof.a[loc*oof.c+useNB+1] = -0.0
						}
					}
					for _, k := range ut {
						if k < trETOrigDim {
							wet1[k] = 0
						}
					}
				}
			}
			if failed {
				continue
			}
			utFull, wvFull, emFull, e := fitET(-1)
			if e != nil {
				return nil, nil, e
			}
			for _, k := range utFull {
				if k < trETOrigDim {
					wet1[k] = 0
				}
			}
			vloc := []int{}
			for i, v := range oofValid {
				if v {
					vloc = append(vloc, i)
				}
			}
			xv := trRows(oof, vloc)
			yv := make([]float64, len(vloc))
			pos, neg := []int{}, []int{}
			for i, loc := range vloc {
				if loc < na {
					yv[i] = 1
					pos = append(pos, i)
				} else {
					yv[i] = -1
					neg = append(neg, i)
				}
			}
			sds := make([]float64, xv.c)
			for j := range sds {
				sds[j] = math.Max(math.Sqrt(.5*(trVar(columnSelect(xv, pos, j))+trVar(columnSelect(xv, neg, j)))), 1e-6)
			}
			xn := xv.clone()
			for i := 0; i < xn.r; i++ {
				for j := 0; j < xn.c; j++ {
					xn.a[i*xn.c+j] /= sds[j]
				}
			}
			dps := make([]float64, xn.c)
			maxDP := -math.MaxFloat64
			for j := range dps {
				dps[j] = trMean(columnSelect(xn, pos, j)) - trMean(columnSelect(xn, neg, j))
				maxDP = math.Max(maxDP, dps[j])
			}
			threshold := .72
			if multi {
				threshold = .42
			}
			if maxDP <= threshold {
				continue
			}
			cdim := useNB + 2
			l2 := .35
			if multi {
				l2 = .25
			}
			wsamp := make([]float64, len(yv))
			for i, y := range yv {
				if y > 0 {
					wsamp[i] = .5 / float64(len(pos))
				} else {
					wsamp[i] = .5 / float64(len(neg))
				}
			}
			obj := func(th []float64) (float64, []float64) {
				z := trMulVec(xn, th[:cdim])
				loss, g := 0.0, make([]float64, cdim+1)
				pe := make([]float64, len(yv))
				for i := range z {
					z[i] += th[cdim]
					yz := yv[i] * z[i]
					loss += wsamp[i] * trLogAdd(0, -yz)
					pe[i] = -yv[i] * (1 / (1 + math.Exp(yz))) * wsamp[i]
				}
				for i := 0; i < xn.r; i++ {
					for j := 0; j < cdim; j++ {
						g[j] += pe[i] * xn.at(i, j)
					}
				}
				for j := 0; j < cdim; j++ {
					loss += .5 * l2 * th[j] * th[j]
					g[j] += l2 * th[j]
				}
				loss += .12 * th[cdim] * th[cdim]
				for i := range pe {
					g[cdim] += pe[i]
				}
				g[cdim] += .24 * th[cdim]
				return loss, g
			}
			xinit := make([]float64, cdim+1)
			lo, hi := make([]float64, cdim+1), make([]float64, cdim+1)
			for j := 0; j < cdim; j++ {
				xinit[j] = math.Max(dps[j]*.2, 0)
				hi[j] = 3.5
			}
			blim := 0.0
			if multi {
				blim = .35
			}
			lo[cdim], hi[cdim] = -blim, blim
			th := trMinimize(obj, xinit, 200, 1e-9, 1e-5, lo, hi)
			sumth := 0.0
			for _, v := range th[:cdim] {
				sumth += v
				if math.IsNaN(v) || math.IsInf(v, 0) {
					sumth = -1
				}
			}
			if sumth < .15 {
				continue
			}
			comb := trMulVec(xn, th[:cdim])
			cp, cn := []float64{}, []float64{}
			for i, v := range comb {
				if yv[i] > 0 {
					cp = append(cp, v)
				} else {
					cn = append(cn, v)
				}
			}
			sdOOF := math.Max(math.Sqrt(.5*(trVar(cp)+trVar(cn))), 1e-6)
			dpOOF := (trMean(cp) - trMean(cn)) / sdOOF
			threshold = .85
			if multi {
				threshold = .45
			}
			if dpOOF <= threshold {
				continue
			}
			calMult := dpOOF / sdOOF
			wsOut, midsOut := make([][]float64, nb), make([][]float64, nb)
			for bi := 0; bi < nb; bi++ {
				wsOut[bi] = make([]float64, blocks[bi].c)
				midsOut[bi] = make([]float64, blocks[bi].c)
				if bi < useNB {
					sc := th[bi] / sds[bi] * calMult
					wsOut[bi] = trVecScale(wsFull[bi], sc)
					midsOut[bi] = midsFull[bi]
				}
			}
			set1, set2 := th[useNB]/sds[useNB]*calMult, th[useNB+1]/sds[useNB+1]*calMult
			wiK, wvK := []int{}, []float64{}
			for i, k := range utFull {
				v := wvFull[i] * set1
				if k >= trETOrigDim {
					v = wvFull[i] * set2
				}
				if math.Abs(v) > 1.5e-4 {
					wiK = append(wiK, k)
					wvK = append(wvK, v)
				}
			}
			rel := float64(mp) / (float64(mp) + 18)
			if multi {
				rel = float64(mp) / (float64(mp) + 6)
			}
			emidS := set1*emFull + set2*0
			wsp, midsp := make([]any, nb), make([]any, nb)
			for bi := 0; bi < nb; bi++ {
				wsp[bi] = trPackF32(wsOut[bi])
				midsp[bi] = trPackF32(midsOut[bi])
			}
			var wip any = ""
			var wvp any = ""
			if len(wiK) > 0 {
				wip = trPackI32(wiK)
				wvp = trPackF32(wvK)
			}
			pairsOut = append(pairsOut, trB4Pair{a: ac, b: bc, ws: decodeF32List(wsp), mids: decodeF32List(midsp), wi: wiK, wv: trDecodeMaybeF32(wvp), emid: emidS, bias: 0, rel: rel, vmfMid: 0})
			packedPairs = append(packedPairs, map[string]any{"a": ac, "b": bc, "ws": wsp, "mids": midsp, "wi": wip, "wv": wvp, "emid_s": emidS, "bias": 0.0, "rel": rel, "vmf_mid": 0.0})
		}
	}
	spacked := make([]any, nb)
	for i, s := range scalers {
		mup, scp := trPackF32(s.mu), trPackF32(s.sc)
		spacked[i] = map[string]any{"mu": mup, "sc": scp, "uc": trPackF32(s.uc.a), "dmp": trPackF64(s.dmp), "rc": len(s.dmp)}
		scalers[i].mu = trUnpackF64(mup)
		scalers[i].sc = trUnpackF64(scp)
	}
	return map[string]any{"scalers": spacked, "pairs": packedPairs}, &trB4Dec{scalers: scalers, pairs: pairsOut}, nil
}
func sortedKeys[V any](m map[string]V) []string {
	o := make([]string, 0, len(m))
	for k := range m {
		o = append(o, k)
	}
	sort.Strings(o)
	return o
}
func trCenterGram(g *trMat) *trMat {
	o := g.clone()
	rm := make([]float64, g.r)
	tot := 0.0
	for i := 0; i < g.r; i++ {
		for j := 0; j < g.c; j++ {
			rm[i] += g.at(i, j) / float64(g.c)
			tot += g.at(i, j) / float64(g.r*g.c)
		}
	}
	for i := 0; i < g.r; i++ {
		for j := 0; j < g.c; j++ {
			o.a[i*g.c+j] = g.at(i, j) - rm[i] - rm[j] + tot
		}
	}
	return o
}
func trCenterCrossGram(g *trMat) *trMat {
	o := trNewMat(g.r, g.c)
	rm, cm := make([]float64, g.r), make([]float64, g.c)
	tot := 0.0
	for i := 0; i < g.r; i++ {
		for j := 0; j < g.c; j++ {
			rm[i] += g.at(i, j) / float64(g.c)
			cm[j] += g.at(i, j) / float64(g.r)
			tot += g.at(i, j) / float64(g.r*g.c)
		}
	}
	for i := 0; i < g.r; i++ {
		for j := 0; j < g.c; j++ {
			o.a[i*g.c+j] = g.at(i, j) - rm[i] - cm[j] + tot
		}
	}
	return o
}
func matrixTrace(m *trMat) float64 {
	s := 0.0
	for i := 0; i < min(m.r, m.c); i++ {
		s += m.at(i, i)
	}
	return s
}
func sumFloat(a []float64) float64 {
	s := 0.0
	for _, v := range a {
		s += v
	}
	return s
}
func trSparseDotOrig(e trSparseET, w []float64) float64 {
	s := 0.0
	for i, k := range e.ix {
		if k < trETOrigDim {
			s += e.v[i] * w[k]
		}
	}
	return s
}
func columnSelect(m *trMat, ix []int, j int) []float64 {
	o := make([]float64, len(ix))
	for i, k := range ix {
		o[i] = m.at(k, j)
	}
	return o
}
func decodeF32List(v []any) [][]float64 {
	o := make([][]float64, len(v))
	for i, x := range v {
		o[i] = trUnpackF64(x)
	}
	return o
}

// ---- Inner out-of-fold contrastive heads and K-adaptive calibration ----

type trData struct {
	raw                                                                        [][]int
	src                                                                        []int
	prompts, efforts, env                                                      []string
	seqLen                                                                     []int
	ordersW                                                                    [][][]int
	et                                                                         []trSparseET
	hazard                                                                     []float64
	xcdf, xlex, xar, x1497, xchunk, xdyn, xgeom, xfreq, xpl, xh, ftaboo, fgram *trMat
}
type trFoldModels struct {
	pvs  []*trPairViewDec
	rank *trRankView
	krr  *trKRRDec
	vmfs []*trVMFDec
	ref  *trRefDec
	b4   *trB4Dec
}
type trVMFPre struct {
	vm                       *trVMFDec
	kapU, rb0, ps0, lnC, lnU []float64
	rb, rsb                  *trMat
	u                        *trMat
}
type trPrepared struct {
	pvT1, pvT3  [5]*trMat
	plCls       *trMat
	plPop       []float64
	krSup       *trMat
	vmf         []trVMFPre
	refZ, refZG *trMat
	refET       *trMat
	b4Score     *trMat
	models      *trFoldModels
	val         []int
	data        *trData
}
type trB4Evidence struct {
	a, b     int
	rel, llr float64
}
type trHeadSample struct {
	c int
	f *trMat
}

func trSubsetData(d *trData, ix []int) *trData {
	o := &trData{hazard: d.hazard}
	for _, i := range ix {
		o.raw = append(o.raw, d.raw[i])
		o.src = append(o.src, d.src[i])
		o.prompts = append(o.prompts, d.prompts[i])
		o.efforts = append(o.efforts, d.efforts[i])
		o.env = append(o.env, d.env[i])
		o.seqLen = append(o.seqLen, d.seqLen[i])
		o.ordersW = append(o.ordersW, d.ordersW[i])
		o.et = append(o.et, d.et[i])
	}
	o.xcdf = trRows(d.xcdf, ix)
	o.xlex = trRows(d.xlex, ix)
	o.xar = trRows(d.xar, ix)
	o.x1497 = trRows(d.x1497, ix)
	o.xchunk = trRows(d.xchunk, ix)
	o.xdyn = trRows(d.xdyn, ix)
	o.xgeom = trRows(d.xgeom, ix)
	o.xfreq = trRows(d.xfreq, ix)
	o.xpl = trRows(d.xpl, ix)
	o.xh = trRows(d.xh, ix)
	o.ftaboo = trRows(d.ftaboo, ix)
	o.fgram = trRows(d.fgram, ix)
	return o
}
func trViewInputs(d *trData) [5]*trMat {
	return [5]*trMat{trSliceCols(d.xcdf, 0, 195), trHCat(d.xlex, trSliceCols(d.xcdf, 96, 195), d.xfreq), d.xar, trHCat(d.x1497, d.xchunk), trHCat(d.xcdf, d.xdyn, d.xgeom, d.xpl)}
}
func trKRRInput(d *trData) *trMat {
	return trHCat(trSliceCols(d.xar, 0, 1088), d.x1497, d.xcdf, d.xgeom)
}
func trVMFInputs(d *trData) [6]*trMat {
	return [6]*trMat{d.xar, trCols(d.xcdf, stableCDFCols), trHCat(d.xdyn, d.xgeom), trHCat(d.xcdf, d.xpl, d.xh), d.xlex, trHCat(d.x1497, trSliceCols(d.xchunk, 355, d.xchunk.c))}
}
func trB4Inputs(d *trData) []*trMat {
	return []*trMat{trSliceCols(d.xcdf, 0, 96), trCols(d.xcdf, stableCDFCols), trSliceCols(d.x1497, 355, d.x1497.c), trHCat(d.x1497, d.xfreq), d.ftaboo, d.fgram}
}
func trFirstOrders(d *trData) [][]int {
	o := make([][]int, len(d.raw))
	for i := range o {
		o[i] = d.ordersW[i][0]
	}
	return o
}

func trFitFoldModels(sup *trData, classes int, splines map[int]*trSpline) (*trFoldModels, error) {
	fm := &trFoldModels{}
	views := trViewInputs(sup)
	cot := []float64{12, 16, 14, 12, 12}
	student := []bool{false, false, true, true, true}
	ranks := []int{96, 48, 96, 48, 96}
	for i := 0; i < 5; i++ {
		_, dec, e := trFitPairView(views[i], sup.src, classes, sup.prompts, sup.efforts, cot[i], student[i], 64, ranks[i])
		if e != nil {
			return nil, e
		}
		fm.pvs = append(fm.pvs, dec)
	}
	fm.rank = trFitPLRankView(trFirstOrders(sup), sup.src, classes, sup.hazard, 40)
	_, kr, e := trFitKRR(trKRRInput(sup), sup.src, classes, sup.prompts, sup.efforts, 144, 7)
	if e != nil {
		return nil, e
	}
	fm.krr = kr
	vinputs := trVMFInputs(sup)
	vcot := []float64{14, 8, 12, 16, 16, 12}
	for i := 0; i < 6; i++ {
		_, v, e := trFitVMF(vinputs[i], sup.src, classes, sup.prompts, sup.efforts, splines, vcot[i], sup.env)
		if e != nil {
			return nil, e
		}
		fm.vmfs = append(fm.vmfs, v)
	}
	_, ref, e := trFitCleanRefiner(sup.xcdf, sup.xgeom, sup.et, sup.src, classes, sup.prompts, sup.efforts, fm.vmfs[3].MUnit)
	if e != nil {
		return nil, e
	}
	fm.ref = ref
	_, b4, e := trFitBlock4(trB4Inputs(sup), sup.et, sup.src, classes, sup.prompts, sup.efforts, sup.env, []float64{.08, .10, .08, .08, .08, .40})
	if e != nil {
		return nil, e
	}
	fm.b4 = b4
	return fm, nil
}
func trCauchy(raw *trMat, r float64) *trMat {
	o := trNewMat(raw.r, raw.c)
	rs := math.Max(r, 1e-6)
	for i := 0; i < raw.r; i++ {
		rms := 0.0
		for j, v := range raw.row(i) {
			u := v / rs
			o.a[i*raw.c+j] = u
			rms += u * u / float64(raw.c)
		}
		den := math.Sqrt(1 + .65*rms)
		for j := 0; j < raw.c; j++ {
			o.a[i*raw.c+j] = 1.35 * o.at(i, j) / den
		}
	}
	return o
}
func trScorePVRows(pv *trPairViewDec, x *trMat) (*trMat, *trMat) {
	z := trNewMat(x.r, x.c)
	for i := 0; i < x.r; i++ {
		for j := 0; j < x.c; j++ {
			z.a[i*z.c+j] = (x.at(i, j) - pv.mu0[j]) / pv.sc[j]
		}
	}
	if pv.damp > 0 {
		p := trMulVec(z, pv.uCot)
		for i := range p {
			for j := 0; j < z.c; j++ {
				z.a[i*z.c+j] -= pv.damp * p[i] * pv.uCot[j]
			}
		}
	}
	h := trMulT(z, pv.Q1)
	r1, r3 := trMulT(h, pv.W1), trMulT(h, pv.W3)
	for i := 0; i < x.r; i++ {
		for p := 0; p < r1.c; p++ {
			r1.a[i*r1.c+p] += pv.b1[p]
			r3.a[i*r3.c+p] += pv.b3[p]
		}
	}
	return trCauchy(r1, pv.r1), trCauchy(r3, pv.r3)
}
func trScoreKRRRows(kr *trKRRDec, x *trMat) *trMat {
	z := trNewMat(x.r, x.c)
	for i := 0; i < x.r; i++ {
		for j := 0; j < x.c; j++ {
			z.a[i*z.c+j] = (x.at(i, j) - kr.mu[j]) / kr.sd[j]
		}
	}
	zq := trMulT(z, kr.P)
	d2 := trDist2(zq, kr.Zlm)
	rbf, lap := trKernel(d2, kr.bw, false), trKernel(d2, kr.bw, true)
	exr, exl := trMul(rbf, kr.HR), trMul(lap, kr.HL)
	ar, al := trMul(rbf, kr.alphaR), trMul(lap, kr.alphaL)
	out := trNewMat(x.r, ar.c)
	for i := 0; i < x.r; i++ {
		vr, vl := 0.0, 0.0
		for j := 0; j < rbf.c; j++ {
			vr += rbf.at(i, j) * exr.at(i, j)
			vl += lap.at(i, j) * exl.at(i, j)
		}
		vr, vl = math.Max(1-vr, 0), math.Max(1-vl, 0)
		for c := 0; c < out.c; c++ {
			out.a[i*out.c+c] = .45*ar.at(i, c)/math.Sqrt(vr+.08) + .55*al.at(i, c)/math.Sqrt(vl+.08)
		}
	}
	return out
}
func trPrepareVMF(vm *trVMFDec, x *trMat, classes int) trVMFPre {
	pre := trVMFPre{vm: vm, kapU: make([]float64, classes), lnC: make([]float64, classes), lnU: make([]float64, classes)}
	med := trMedian(vm.kappa)
	pre.rb = trNewMat(classes, vm.r)
	pre.rsb = trNewMat(classes, vm.r)
	pre.rb0 = trEvalSplineVec(vm.spline, vm.rho)
	pre.ps0 = trEvalSplineVec(vm.spline, vm.rhoSib)
	for c := 0; c < classes; c++ {
		pre.kapU[c] = math.Min(vm.kappa[c], med*1.25)
		pre.lnC[c] = -trEvalSpline(vm.spline, vm.kappa[c])
		pre.lnU[c] = -trEvalSpline(vm.spline, pre.kapU[c])
		for j := 0; j < vm.r; j++ {
			pre.rb.a[c*vm.r+j] = vm.MUnit.at(c, j) * vm.rho[c]
			pre.rsb.a[c*vm.r+j] = vm.MUnit.at(c, j) * vm.rhoSib[c]
		}
	}
	z := trNewMat(x.r, x.c)
	for i := 0; i < x.r; i++ {
		for j := 0; j < x.c; j++ {
			z.a[i*z.c+j] = (x.at(i, j) - vm.mu0[j]) / vm.sc[j]
		}
	}
	u := trMulT(z, vm.P)
	for i := 0; i < u.r; i++ {
		for j := 0; j < u.c; j++ {
			u.a[i*u.c+j] -= vm.offset[j]
		}
	}
	pre.u = trNormalizeRows(u)
	return pre
}

func trPrepareValidation(fm *trFoldModels, val *trData, classes int) (*trPrepared, error) {
	p := &trPrepared{models: fm, data: val}
	views := trViewInputs(val)
	for i := 0; i < 5; i++ {
		p.pvT1[i], p.pvT3[i] = trScorePVRows(fm.pvs[i], views[i])
	}
	pl := trNewMat(len(val.raw), classes)
	p.plPop = make([]float64, len(val.raw))
	for i := range val.raw {
		for _, o := range val.ordersW[i] {
			cs, pop := trScorePLRank(fm.rank.coefs, fm.rank.shared, o)
			for c, v := range cs {
				pl.a[i*classes+c] += v / float64(len(val.ordersW[i]))
			}
			p.plPop[i] += pop / float64(len(val.ordersW[i]))
		}
	}
	p.plCls = pl
	p.krSup = trScoreKRRRows(fm.krr, trKRRInput(val))
	vi := trVMFInputs(val)
	for i := 0; i < 6; i++ {
		p.vmf = append(p.vmf, trPrepareVMF(fm.vmfs[i], vi[i], classes))
	}
	p.refZ = trNewMat(val.xcdf.r, val.xcdf.c)
	p.refZG = trNewMat(val.xgeom.r, val.xgeom.c)
	for i := 0; i < val.xcdf.r; i++ {
		for j := 0; j < val.xcdf.c; j++ {
			p.refZ.a[i*p.refZ.c+j] = (val.xcdf.at(i, j) - fm.ref.muC[j]) / fm.ref.scC[j]
		}
	}
	for i := 0; i < val.xgeom.r; i++ {
		for j := 0; j < val.xgeom.c; j++ {
			p.refZG.a[i*p.refZG.c+j] = (val.xgeom.at(i, j) - fm.ref.muG[j]) / fm.ref.scG[j]
		}
	}
	covered := map[[2]int]bool{}
	for _, pm := range fm.b4.pairs {
		covered[[2]int{pm.a, pm.b}] = true
	}
	p.refET = trNewMat(len(val.raw), len(fm.ref.pairs))
	for pi, pm := range fm.ref.pairs {
		if covered[[2]int{pm.a, pm.b}] {
			continue
		}
		wm := trSparseMap(pm.wi, pm.wv)
		for r, e := range val.et {
			s := 0.0
			for i, k := range e.ix {
				if w, ok := wm[k]; ok {
					s += e.v[i] * w
				}
			}
			p.refET.a[r*p.refET.c+pi] = s
		}
	}
	p.b4Score = trNewMat(len(val.raw), len(fm.b4.pairs))
	if len(fm.b4.pairs) > 0 {
		rawB := trB4Inputs(val)
		zblocks := make([]*trMat, len(rawB))
		for bi, x := range rawB {
			s := fm.b4.scalers[bi]
			z := trNewMat(x.r, x.c)
			for i := 0; i < x.r; i++ {
				for j := 0; j < x.c; j++ {
					z.a[i*z.c+j] = (x.at(i, j) - s.mu[j]) / s.sc[j]
				}
			}
			if len(s.dmp) > 0 {
				z = trMatSub(z, trMul(trScaleCols(trMulT(z, s.uc), s.dmp), s.uc))
			}
			zblocks[bi] = z
		}
		for pi, pm := range fm.b4.pairs {
			wm := trSparseMap(pm.wi, pm.wv)
			for r := 0; r < len(val.raw); r++ {
				score := pm.bias - pm.emid
				if len(wm) > 0 {
					for i, k := range val.et[r].ix {
						if w, ok := wm[k]; ok {
							score += val.et[r].v[i] * w
						}
					}
				} else {
					score += pm.emid
				}
				for bi, z := range zblocks {
					score += trDot(trVecSub(z.row(r), pm.mids[bi]), pm.ws[bi])
				}
				p.b4Score.a[r*p.b4Score.c+pi] = score
			}
		}
	}
	return p, nil
}
func trAggPV(t1, t3 *trMat, ix []int) ([]float64, []float64) {
	k := len(ix)
	m, c := make([]float64, t1.c), make([]float64, t1.c)
	if k == 1 {
		for j := 0; j < t1.c; j++ {
			tb := .72*t1.at(ix[0], j) + .28*t3.at(ix[0], j)
			m[j] = tb
			c[j] = math.Tanh(tb)
		}
		return m, c
	}
	tb := trNewMat(k, t1.c)
	for i, loc := range ix {
		for j := 0; j < t1.c; j++ {
			if k == 2 {
				tb.a[i*t1.c+j] = .5*t1.at(loc, j) + .5*t3.at(loc, j)
			} else {
				tb.a[i*t1.c+j] = .3*t1.at(loc, j) + .7*t3.at(loc, j)
			}
		}
	}
	for j := 0; j < t1.c; j++ {
		th := make([]float64, k)
		vals := make([]float64, k)
		for i := 0; i < k; i++ {
			vals[i] = tb.at(i, j)
			th[i] = math.Tanh(vals[i])
		}
		mean := trMean(vals)
		if k >= 3 {
			sort.Float64s(vals)
			mean = .65*mean + .35*vals[k/2]
		}
		vf := 1 - .6*trVar(th)
		if k >= 3 {
			vf = 1 - .85*trVar(th)
		}
		m[j] = mean
		c[j] = trMean(th) * math.Max(.25, vf)
	}
	return m, c
}
func trMedianSortedCopy(v []float64) float64 { return trMedian(v) }
func trSoftmax(v []float64) []float64 {
	l := trLogSumExp(v)
	o := make([]float64, len(v))
	for i, x := range v {
		o[i] = math.Exp(x - l)
	}
	return o
}

func trEvalPackets(p *trPrepared, pkts [][]int, classes int) (*trMat, [][]trB4Evidence) {
	pairs := trAllPairs(classes)
	out := trNewMat(len(pkts), len(pairs)*13)
	evOut := make([][]trB4Evidence, len(pkts))
	covered := map[[2]int]bool{}
	for _, pm := range p.models.b4.pairs {
		covered[[2]int{pm.a, pm.b}] = true
	}
	for qi, ix := range pkts {
		kl := len(ix)
		features := make([][]float64, 13)
		for v := 0; v < 5; v++ {
			m, c := trAggPV(p.pvT1[v], p.pvT3[v], ix)
			features[2*v], features[2*v+1] = m, c
		}
		plg := make([]float64, classes)
		pop := 0.0
		for _, loc := range ix {
			for c := 0; c < classes; c++ {
				plg[c] += p.plCls.at(loc, c)
			}
			pop += p.plPop[loc]
		}
		for c := range plg {
			plg[c] -= pop
		}
		features[10] = make([]float64, len(pairs))
		for i, ab := range pairs {
			features[10][i] = plg[ab[0]] - plg[ab[1]]
		}
		kr := make([]float64, classes)
		for _, loc := range ix {
			for c := 0; c < classes; c++ {
				kr[c] += p.krSup.at(loc, c) / float64(kl)
			}
		}
		med := trMedianSortedCopy(kr)
		sd := math.Max(math.Sqrt(trVar(kr)), .12)
		features[12] = make([]float64, len(pairs))
		for i, ab := range pairs {
			features[12][i] = ((kr[ab[0]] - med) - (kr[ab[1]] - med)) / sd
		}
		coh := make([]float64, classes)
		for vi, pre := range p.vmf {
			su := make([]float64, pre.u.c)
			for _, loc := range ix {
				for j, v := range pre.u.row(loc) {
					su[j] += v
				}
			}
			sun := trNorm(su)
			llu0 := make([]float64, classes)
			lls := make([]float64, classes)
			llc := make([]float64, classes)
			for c := 0; c < classes; c++ {
				rb, rs := make([]float64, pre.u.c), make([]float64, pre.u.c)
				for j := range su {
					q := pre.vm.kappa[c] * su[j]
					rb[j] = pre.rb.at(c, j) + q
					rs[j] = pre.rsb.at(c, j) + q
				}
				llc[c] = float64(kl)*pre.lnC[c] + trEvalSpline(pre.vm.spline, trNorm(rb)) - pre.rb0[c]
				lls[c] = float64(kl)*pre.lnC[c] + trEvalSpline(pre.vm.spline, trNorm(rs)) - pre.ps0[c]
				llu0[c] = float64(kl)*pre.lnU[c] + trEvalSpline(pre.vm.spline, sun*pre.kapU[c])
			}
			au := math.Log(.2/float64(classes)) + trLogSumExp(llu0)
			bu := math.Log(.8/float64(classes)) + trLogSumExp(lls)
			mx := math.Max(au, bu)
			mix := mx + math.Log(math.Exp(au-mx)+math.Exp(bu-mx))
			for c := 0; c < classes; c++ {
				coh[c] += trVMFWeights[vi] * (llc[c] - mix)
			}
		}
		rvmf0 := trVecScale(coh, .38)
		rvmf := append([]float64(nil), rvmf0...)
		if len(p.models.ref.pairs) > 0 {
			q0 := trSoftmax(rvmf0)
			adj := make([]float64, classes)
			zc, zg := make([]float64, p.refZ.c), make([]float64, p.refZG.c)
			etm := make([]float64, p.refET.c)
			for _, loc := range ix {
				for j, v := range p.refZ.row(loc) {
					zc[j] += v / float64(kl)
				}
				for j, v := range p.refZG.row(loc) {
					zg[j] += v / float64(kl)
				}
				for j, v := range p.refET.row(loc) {
					etm[j] += v / float64(kl)
				}
			}
			zsub := trSelectSlice(zc, subliminalCols)
			zmg := append(trSelectSlice(zc, macroCols), zg...)
			for pi, pm := range p.models.ref.pairs {
				a, b := pm.a, pm.b
				if covered[[2]int{a, b}] || q0[a]+q0[b] < .01 {
					continue
				}
				s1 := .55*trDot(trVecSub(zsub, pm.m1), pm.w1) + .45*(etm[pi]-pm.emid)
				s2 := trDot(trVecSub(zmg, pm.m2), pm.w2)
				q2 := []float64{s1, s2}
				lla, llb := 0.0, 0.0
				for j := 0; j < 2; j++ {
					vk := pm.var2[j] / float64(kl)
					lla += (q2[j] - pm.muA[j]) * (q2[j] - pm.muA[j]) / vk
					llb += (q2[j] - pm.muB[j]) * (q2[j] - pm.muB[j]) / vk
				}
				lam := min(6, max(-6, .65*pm.rel*(-.5*lla+.5*llb)))
				adj[a] += q0[b] * lam
				adj[b] -= q0[a] * lam
			}
			rvmf = trVecAdd(rvmf0, adj)
		}
		features[11] = make([]float64, len(pairs))
		for i, ab := range pairs {
			features[11][i] = rvmf[ab[0]] - rvmf[ab[1]]
		}
		for pi := range pairs {
			for j := 0; j < 13; j++ {
				out.a[qi*out.c+pi*13+j] = features[j][pi]
			}
		}
		if len(p.models.b4.pairs) > 0 {
			gain := float64(kl) / (1 + float64(kl-1)*.12)
			means := make([]float64, p.b4Score.c)
			for _, loc := range ix {
				for j, v := range p.b4Score.row(loc) {
					means[j] += v / float64(kl)
				}
			}
			ev := []trB4Evidence{}
			for pi, pm := range p.models.b4.pairs {
				llr := min(9.5, max(-9.5, pm.rel*gain*means[pi]))
				ev = append(ev, trB4Evidence{a: pm.a, b: pm.b, rel: pm.rel, llr: llr})
			}
			evOut[qi] = ev
		}
	}
	return out, evOut
}
func trSelectSlice(v []float64, cols []int) []float64 {
	o := make([]float64, len(cols))
	for i, c := range cols {
		o[i] = v[c]
	}
	return o
}

type trFold struct{ sup, val []int }
type trPacketSet struct {
	blocks []*trMat
	b4     [][]trB4Evidence
	y      []int
}

func trRawKey(v []int) string {
	b := make([]byte, 2*len(v))
	for i, x := range v {
		binary.LittleEndian.PutUint16(b[2*i:], uint16(x))
	}
	return string(b)
}
func trMakeFolds(d *trData, classes int) []trFold {
	splits := []trFold{}
	uenv := map[string]bool{}
	for _, e := range d.env {
		uenv[e] = true
	}
	evs := sortedKeys(uenv)
	if len(evs) >= 8 {
		ef := map[string]int{}
		for i, e := range evs {
			ef[e] = i % 4
		}
		for f := 0; f < 4; f++ {
			val := []int{}
			vseq := map[string]bool{}
			for i, e := range d.env {
				if ef[e] == f {
					val = append(val, i)
					vseq[trRawKey(d.raw[i])] = true
				}
			}
			sup := []int{}
			for i, e := range d.env {
				if ef[e] != f && !vseq[trRawKey(d.raw[i])] {
					sup = append(sup, i)
				}
			}
			if len(sup) >= classes && len(val) >= classes {
				splits = append(splits, trFold{sup, val})
			}
		}
	}
	if len(splits) > 0 {
		return splits
	}
	rowsByPK := map[string][]int{}
	for i, p := range d.prompts {
		rowsByPK[p] = append(rowsByPK[p], i)
	}
	totals := make([]int, classes)
	for _, c := range d.src {
		totals[c]++
	}
	pks := sortedKeys(rowsByPK)
	sort.Slice(pks, func(i, j int) bool {
		minTotal := func(p string) int {
			m := math.MaxInt
			for _, ix := range rowsByPK[p] {
				for _, c := range []int{d.src[ix]} {
					m = min(m, totals[c])
				}
			}
			return m
		}
		mi, mj := minTotal(pks[i]), minTotal(pks[j])
		if mi != mj {
			return mi < mj
		}
		if len(rowsByPK[pks[i]]) != len(rowsByPK[pks[j]]) {
			return len(rowsByPK[pks[i]]) > len(rowsByPK[pks[j]])
		}
		return pks[i] < pks[j]
	})
	foldCls := make([][]int, 2)
	foldTot := make([]int, 2)
	for i := range foldCls {
		foldCls[i] = make([]int, classes)
	}
	pkFold := map[string]int{}
	for _, p := range pks {
		part := map[int]bool{}
		for _, i := range rowsByPK[p] {
			part[d.src[i]] = true
		}
		best := 0
		bestSum, bestTot := math.MaxInt, math.MaxInt
		for f := 0; f < 2; f++ {
			s := 0
			for c := range part {
				s += foldCls[f][c]
			}
			if s < bestSum || (s == bestSum && (foldTot[f] < bestTot || (foldTot[f] == bestTot && f < best))) {
				best, bestSum, bestTot = f, s, foldTot[f]
			}
		}
		pkFold[p] = best
		for _, i := range rowsByPK[p] {
			foldCls[best][d.src[i]]++
			foldTot[best]++
		}
	}
	for f := 0; f < 2; f++ {
		val := []int{}
		vseq := map[string]bool{}
		for i, p := range d.prompts {
			if pkFold[p] == f {
				val = append(val, i)
				vseq[trRawKey(d.raw[i])] = true
			}
		}
		sup := []int{}
		for i, p := range d.prompts {
			if pkFold[p] != f && !vseq[trRawKey(d.raw[i])] {
				sup = append(sup, i)
			}
		}
		if len(sup) >= classes && len(val) >= classes {
			splits = append(splits, trFold{sup, val})
		}
	}
	return splits
}
func (s *trPacketSet) add(f *trMat, b4 [][]trB4Evidence, y []int) {
	if f.r == 0 {
		return
	}
	s.blocks = append(s.blocks, f)
	s.b4 = append(s.b4, b4...)
	s.y = append(s.y, y...)
}
func trAllPacketRows(s *trPacketSet) *trMat {
	if len(s.blocks) == 0 {
		return trNewMat(0, 0)
	}
	return trVCat(s.blocks...)
}
func trOrientedRow(f *trMat, row, c int, inc [][]int, sgn [][]float64) *trMat {
	o := trNewMat(len(inc[c]), 13)
	for i, p := range inc[c] {
		for j := 0; j < 13; j++ {
			o.a[i*13+j] = f.at(row, p*13+j) * sgn[c][i]
		}
	}
	return o
}
func trPairIncidence(classes int) ([][2]int, [][]int, [][]float64) {
	pairs := trAllPairs(classes)
	inc, sgn := make([][]int, classes), make([][]float64, classes)
	for c := 0; c < classes; c++ {
		for p, ab := range pairs {
			if ab[0] == c {
				inc[c] = append(inc[c], p)
				sgn[c] = append(sgn[c], 1)
			} else if ab[1] == c {
				inc[c] = append(inc[c], p)
				sgn[c] = append(sgn[c], -1)
			}
		}
	}
	return pairs, inc, sgn
}

func trFitInnerHeads(d *trData, classes int) ([]float64, []float64, float64, float64, float64, map[string]any, error) {
	def1 := []float64{1.1, 1.1, .7, .7, .6, .5, .4, .4, .8, .8, 1.1, 2.4, .9}
	def3 := []float64{1.4, 1.4, .7, .6, .7, .6, .4, .4, .9, .9, 1.2, 2.8, 1.1}
	splits := trMakeFolds(d, classes)
	if len(splits) == 0 || classes < 2 {
		return def1, def3, 1.06, 1.09, 1.12, map[string]any{}, nil
	}
	_, inc, sgn := trPairIncidence(classes)
	k1, k3nat, k3aug := []trHeadSample{}, []trHeadSample{}, []trHeadSample{}
	set1, set2, set3 := &trPacketSet{}, &trPacketSet{}, &trPacketSet{}
	splines := map[int]*trSpline{}
	for fi, fold := range splits {
		sup := trSubsetData(d, fold.sup)
		ys := sup.src
		scnt := make([]int, classes)
		for _, c := range ys {
			scnt[c]++
		}
		present := map[int]bool{}
		for c, n := range scnt {
			if n > 0 {
				present[c] = true
			}
		}
		if len(present) < max(2, classes/2) {
			continue
		}
		fm, e := trFitFoldModels(sup, classes, splines)
		if e != nil {
			return nil, nil, 0, 0, 0, nil, e
		}
		valAll := trSubsetData(d, fold.val)
		prepared, e := trPrepareValidation(fm, valAll, classes)
		if e != nil {
			return nil, nil, 0, 0, 0, nil, e
		}
		validLoc := []int{}
		for loc, gi := range fold.val {
			if present[d.src[gi]] {
				validLoc = append(validLoc, loc)
			}
		}
		if len(validLoc) == 0 {
			continue
		}
		byAll, byShort := map[int][]int{}, map[int][]int{}
		for _, loc := range validLoc {
			c := d.src[fold.val[loc]]
			byAll[c] = append(byAll[c], loc)
			if d.seqLen[fold.val[loc]] < 600 {
				byShort[c] = append(byShort[c], loc)
			}
		}
		useShort := map[int]bool{}
		for c, ls := range byShort {
			if len(ls) >= 3 {
				useShort[c] = true
			}
		}
		evalLoc := []int{}
		for _, loc := range validLoc {
			c := d.src[fold.val[loc]]
			if !useShort[c] || d.seqLen[fold.val[loc]] < 600 {
				evalLoc = append(evalLoc, loc)
			}
		}
		pkt1 := make([][]int, len(evalLoc))
		for i, loc := range evalLoc {
			pkt1[i] = []int{loc}
		}
		f1, b41 := trEvalPackets(prepared, pkt1, classes)
		y1 := make([]int, len(evalLoc))
		for i, loc := range evalLoc {
			c := d.src[fold.val[loc]]
			y1[i] = c
			k1 = append(k1, trHeadSample{c: c, f: trOrientedRow(f1, i, c, inc, sgn)})
		}
		set1.add(f1, b41, y1)
		type envGroup struct {
			c              int
			env, prov, eff string
		}
		byEnv := map[envGroup][]int{}
		type efGroup struct {
			c   int
			eff string
		}
		byEF := map[efGroup][]int{}
		byCls := map[int][]int{}
		for _, loc := range evalLoc {
			gi := fold.val[loc]
			c := d.src[gi]
			parts := strings.Split(d.prompts[gi], "::")
			prov := parts[len(parts)-1]
			k := envGroup{c, d.env[gi], prov, d.efforts[gi]}
			byEnv[k] = append(byEnv[k], loc)
			byEF[efGroup{c, d.efforts[gi]}] = append(byEF[efGroup{c, d.efforts[gi]}], loc)
			byCls[c] = append(byCls[c], loc)
		}
		envKeys := make([]envGroup, 0, len(byEnv))
		for k := range byEnv {
			envKeys = append(envKeys, k)
		}
		sort.Slice(envKeys, func(i, j int) bool {
			a, b := envKeys[i], envKeys[j]
			if a.c != b.c {
				return a.c < b.c
			}
			if a.env != b.env {
				return a.env < b.env
			}
			if a.prov != b.prov {
				return a.prov < b.prov
			}
			return a.eff < b.eff
		})
		nat2, nat3 := [][]int{}, [][]int{}
		nat2c, nat3c := []int{}, []int{}
		for _, k := range envKeys {
			ls := byEnv[k]
			sort.Slice(ls, func(i, j int) bool {
				pi, pj := d.prompts[fold.val[ls[i]]], d.prompts[fold.val[ls[j]]]
				if pi == pj {
					return ls[i] < ls[j]
				}
				return pi < pj
			})
			for st := 0; st < len(ls)-1; st += 2 {
				nat2 = append(nat2, []int{ls[st], ls[st+1]})
				nat2c = append(nat2c, k.c)
			}
			for st := 0; st < len(ls)-2; st += 3 {
				nat3 = append(nat3, []int{ls[st], ls[st+1], ls[st+2]})
				nat3c = append(nat3c, k.c)
			}
		}
		efKeys := make([]efGroup, 0, len(byEF))
		for k := range byEF {
			efKeys = append(efKeys, k)
		}
		sort.Slice(efKeys, func(i, j int) bool {
			if efKeys[i].c == efKeys[j].c {
				return efKeys[i].eff < efKeys[j].eff
			}
			return efKeys[i].c < efKeys[j].c
		})
		if len(nat2) < classes {
			nat2, nat2c = [][]int{}, []int{}
			for _, k := range efKeys {
				ls := byEF[k]
				for st := 0; st < len(ls)-1; st += 2 {
					nat2 = append(nat2, []int{ls[st], ls[st+1]})
					nat2c = append(nat2c, k.c)
				}
			}
		}
		if len(nat3) < classes {
			nat3, nat3c = [][]int{}, []int{}
			for _, k := range efKeys {
				ls := byEF[k]
				for st := 0; st < len(ls)-2; st += 3 {
					nat3 = append(nat3, []int{ls[st], ls[st+1], ls[st+2]})
					nat3c = append(nat3c, k.c)
				}
			}
		}
		if len(nat2) > 0 {
			f2, b42 := trEvalPackets(prepared, nat2, classes)
			set2.add(f2, b42, nat2c)
		}
		nat3set := map[int]bool{}
		for _, c := range nat3c {
			nat3set[c] = true
		}
		aug3, aug3c := [][]int{}, []int{}
		if len(nat3set) < len(byCls) {
			seed := fmt.Sprintf("v6_port_oof|%d|%d|%d", fi, len(fold.sup), len(fold.val))
			hash := sha256.Sum256([]byte(seed))
			rng := rand.New(rand.NewSource(int64(binary.BigEndian.Uint64(hash[:8]))))
			cls := make([]int, 0, len(byCls))
			for c := range byCls {
				cls = append(cls, c)
			}
			sort.Ints(cls)
			for _, c := range cls {
				if !nat3set[c] {
					pool := byCls[c]
					for q := 0; q < 4; q++ {
						sel := make([]int, 3)
						for j := 0; j < 3; j++ {
							sel[j] = pool[rng.Intn(len(pool))]
						}
						if len(pool) >= 3 { // Sample without replacement, matching replace=False.
							perm := rng.Perm(len(pool))
							for j := 0; j < 3; j++ {
								sel[j] = pool[perm[j]]
							}
						}
						aug3 = append(aug3, sel)
						aug3c = append(aug3c, c)
					}
				}
			}
		}
		all3 := append(append([][]int{}, nat3...), aug3...)
		if len(all3) > 0 {
			f3, b43 := trEvalPackets(prepared, all3, classes)
			if len(nat3) > 0 {
				set3.add(trRows(f3, trRange(len(nat3))), b43[:len(nat3)], nat3c)
				for i, c := range nat3c {
					k3nat = append(k3nat, trHeadSample{c: c, f: trOrientedRow(f3, i, c, inc, sgn)})
				}
			}
			for i, c := range aug3c {
				k3aug = append(k3aug, trHeadSample{c: c, f: trOrientedRow(f3, len(nat3)+i, c, inc, sgn)})
			}
		}
	}
	th1 := trSolveNonNegHead(k1, nil, .012, def1, classes)
	th3 := trSolveNonNegHead(k3nat, k3aug, .009, def3, classes)
	th2 := make([]float64, 13)
	for i := range th2 {
		th2[i] = .45*th1[i] + .55*th3[i]
	}
	tau1, acc1, ok1, tot1, nll1 := trFitTau(set1, th1, 1.35, classes)
	tau3, acc3, ok3, tot3, nll3 := trFitTau(set3, th3, 1.85, classes)
	tau2, acc2, ok2, tot2, nll2 := trFitTau(set2, th2, .5*(tau1+tau3), classes)
	cal := trCalibrationMap(tau1, tau2, tau3, acc1, acc2, acc3, ok1, ok2, ok3, tot1, tot2, tot3, nll1, nll2, nll3)
	return th1, th3, tau1, tau2, tau3, cal, nil
}

func trSolveNonNegHead(nat, aug []trHeadSample, l2 float64, fallback []float64, classes int) []float64 {
	if len(nat) < classes && len(aug) == 0 {
		return append([]float64(nil), fallback...)
	}
	cn, ca := map[int]int{}, map[int]int{}
	for _, s := range nat {
		cn[s.c]++
	}
	for _, s := range aug {
		ca[s.c]++
	}
	all := map[int]bool{}
	for c := range cn {
		all[c] = true
	}
	for c := range ca {
		all[c] = true
	}
	if len(all) < 2 {
		return append([]float64(nil), fallback...)
	}
	samples := append(append([]trHeadSample{}, nat...), aug...)
	weights := make([]float64, len(samples))
	flat := trNewMat(0, 13)
	for i, s := range samples {
		if i < len(nat) {
			om := 1.0
			if ca[s.c] > 0 {
				om = .5
			}
			weights[i] = om / (float64(len(all)) * float64(cn[s.c]))
		} else {
			om := 1.0
			if cn[s.c] > 0 {
				om = .5
			}
			weights[i] = om / (float64(len(all)) * float64(ca[s.c]))
		}
		flat = trVCat([]*trMat{flat, s.f}...)
	}
	pw := make([]float64, flat.r)
	row := 0
	for i, s := range samples {
		for j := 0; j < s.f.r; j++ {
			pw[row] = weights[i] / float64(max(classes-1, 1))
			row++
		}
	}
	scale := make([]float64, 13)
	for i := 0; i < flat.r; i++ {
		for j := 0; j < 13; j++ {
			scale[j] += pw[i] * flat.at(i, j) * flat.at(i, j)
		}
	}
	for j := range scale {
		scale[j] = math.Max(math.Sqrt(scale[j]), 1e-6)
	}
	des := flat.clone()
	for i := 0; i < des.r; i++ {
		for j := 0; j < 13; j++ {
			des.a[i*13+j] /= scale[j]
		}
	}
	nrowsPer := 0
	if len(samples) > 0 {
		nrowsPer = samples[0].f.r
	}
	obj := func(th []float64) (float64, []float64) {
		loss, g := 0.0, make([]float64, 13)
		row = 0
		for si := range samples {
			logits := make([]float64, nrowsPer)
			probs := make([]float64, nrowsPer)
			for k := 0; k < nrowsPer; k++ {
				for j := 0; j < 13; j++ {
					logits[k] += des.at(row, j) * th[j]
				}
				lse := trLogSumExp([]float64{0, -logits[k]})
				loss += weights[si] * lse
				probs[k] = math.Exp(-logits[k] - lse)
				for j := 0; j < 13; j++ {
					g[j] -= weights[si] * probs[k] * des.at(row, j)
				}
				row++
			}
		}
		for j := 0; j < 13; j++ {
			loss += .5 * l2 * th[j] * th[j]
			g[j] += l2 * th[j]
		}
		return loss, g
	}
	x0 := make([]float64, 13)
	lo := make([]float64, 13)
	for i := range x0 {
		x0[i] = .2
	}
	th := trMinimize(obj, x0, 200, 1e-9, 1e-5, lo, nil)
	sum := 0.0
	for i := range th {
		if !isFinite(th[i]) {
			return fallback
		}
		sum += th[i]
		th[i] /= scale[i]
	}
	if sum < 1e-3 {
		return fallback
	}
	return th
}
func trFitTau(set *trPacketSet, theta []float64, def float64, classes int) (float64, *float64, int, int, *float64) {
	if len(set.blocks) == 0 || len(set.y) < classes {
		return def, nil, 0, 0, nil
	}
	f := trAllPacketRows(set)
	pairs := trAllPairs(classes)
	rc := trNewMat(len(set.y), classes)
	for q := range set.y {
		pl := make([]float64, len(pairs))
		for p := range pairs {
			pl[p] = trDot(f.row(q)[p*13:(p+1)*13], theta)
		}
		lm := trNewMat(classes, classes)
		for p, ab := range pairs {
			lm.a[ab[0]*classes+ab[1]] = pl[p]
			lm.a[ab[1]*classes+ab[0]] = -pl[p]
		}
		for _, ev := range set.b4[q] {
			a, b := ev.a, ev.b
			if ev.rel >= .70 {
				pidx := pairIndex(a, b, classes)
				ldeb := 0.0
				sgn := 1.0
				if a > b {
					sgn = -1
				}
				for j := 0; j < 13; j++ {
					ldeb += f.at(q, pidx*13+j) * trDebiasedSibMask[j] * theta[j]
				}
				lo := sgn*.25*ldeb + 1.2*ev.llr
				lm.a[a*classes+b] = lo
				lm.a[b*classes+a] = -lo
			} else {
				lm.a[a*classes+b] += ev.llr
				lm.a[b*classes+a] -= ev.llr
			}
		}
		for c := 0; c < classes; c++ {
			v := make([]float64, classes)
			for j := 0; j < classes; j++ {
				v[j] = -lm.at(c, j)
			}
			rc.a[q*classes+c] = -trLogSumExp(v)
		}
	}
	cnt := map[int]int{}
	for _, c := range set.y {
		cnt[c]++
	}
	wy := make([]float64, len(set.y))
	for i, c := range set.y {
		wy[i] = 1 / float64(len(cnt)*cnt[c])
	}
	obj := func(tau float64) float64 {
		loss := .004 * math.Log(tau) * math.Log(tau)
		for i, c := range set.y {
			sc := trVecScale(rc.row(i), tau)
			loss += wy[i] * (trLogSumExp(sc) - sc[c])
		}
		return loss
	}
	tau := trMinScalar(obj, .85, 3)
	if !isFinite(tau) {
		tau = def
	}
	nll := 0.0
	correct := 0
	for i, c := range set.y {
		sc := trVecScale(rc.row(i), tau)
		nll += wy[i] * (trLogSumExp(sc) - sc[c])
		pred := 0
		for j := 1; j < classes; j++ {
			if rc.at(i, j) > rc.at(i, pred) {
				pred = j
			}
		}
		if pred == c {
			correct++
		}
	}
	acc := float64(correct) / float64(len(set.y))
	return tau, &acc, correct, len(set.y), &nll
}
func pairIndex(a, b, classes int) int {
	if a > b {
		a, b = b, a
	}
	return a*classes - a*(a+1)/2 + (b - a - 1)
}
func trRound4(x float64) float64 { return math.Round(x*10000) / 10000 }
func trCalEntry(tau float64, acc *float64, ok, total int, nll *float64) map[string]any {
	var av, nv any
	var fb bool
	if acc == nil {
		av = nil
		nv = nil
		fb = true
	} else {
		av = trRound4(*acc)
		nv = trRound4(*nll)
	}
	return map[string]any{"beta": trRound4(tau), "cv_accuracy": av, "cv_correct": ok, "cv_samples": total, "cv_nll": nv, "fallback": fb}
}
func trCalibrationMap(t1, t2, t3 float64, a1, a2, a3 *float64, o1, o2, o3, n1, n2, n3 int, l1, l2, l3 *float64) map[string]any {
	return map[string]any{"1": trCalEntry(t1, a1, o1, n1, l1), "2": trCalEntry(t2, a2, o2, n2, l2), "3": trCalEntry(t3, a3, o3, n3, l3)}
}

// ---- Full v6 feature extraction, final fit and portable export ----

func trResolvePrompt(row map[string]any) string {
	base := trString(row["prompt_key"])
	if base == "" {
		base = trString(row["prompt_bundle_sha256"])
	}
	if base == "" {
		cid := trString(row["challenge_id"])
		if p := CanonicalSuitePromptKeys[cid]; p != "" {
			base = p
		} else {
			cond := trString(row["condition_id"])
			if cond == "" {
				cond = trString(row["environment"])
			}
			if cond == "" {
				cond = "manual"
			}
			base = cond + "::" + cid
		}
	}
	prov := strings.TrimSpace(trString(row["provider"]))
	if prov == "" {
		prov = "default"
	}
	ver := strings.TrimSpace(trString(row["cli_version"]))
	if ver != "" {
		return base + "::" + prov + "_" + ver
	}
	return base + "::" + prov
}
func trResolveEffort(row map[string]any) string {
	ef := strings.ToLower(strings.TrimSpace(trString(row["reasoning_effort"])))
	if ef == "" {
		ef = strings.ToLower(strings.TrimSpace(trString(row["effort"])))
	}
	if ef == "" {
		ef = "unknown"
	}
	if !trValidEfforts[ef] {
		return "unknown"
	}
	return ef
}

type trItem struct {
	nums                []int
	src                 int
	prompt, effort, env string
	order               int
}

func trCompareInts(a, b []int) int {
	n := min(len(a), len(b))
	for i := 0; i < n; i++ {
		if a[i] < b[i] {
			return -1
		}
		if a[i] > b[i] {
			return 1
		}
	}
	if len(a) < len(b) {
		return -1
	}
	if len(a) > len(b) {
		return 1
	}
	return 0
}
func trMatrixRows(vectors [][]float64) *trMat {
	if len(vectors) == 0 {
		return trNewMat(0, 0)
	}
	m := trNewMat(len(vectors), len(vectors[0]))
	for i, v := range vectors {
		if len(v) != m.c {
			panic("inconsistent portable feature dimensions")
		}
		copy(m.row(i), v)
	}
	return m
}

func trFitV6PortableBank(rows []map[string]any, modelIDs []string) (map[string]any, map[string]any, error) {
	classes := len(modelIDs)
	if classes < 2 {
		return nil, nil, errors.New("Absolute-Dominance v6 requires at least 2 candidate models in a bank")
	}
	smap := map[string]int{}
	for i, s := range modelIDs {
		smap[s] = i
	}
	items := []trItem{}
	for ri, row := range rows {
		c, ok := smap[trString(row["source"])]
		if !ok {
			continue
		}
		nums, err := trInts(row["numbers"])
		if err != nil {
			return nil, nil, fmt.Errorf("row %d numbers: %w", ri, err)
		}
		filtered := make([]int, 0, len(nums))
		for _, v := range nums {
			if v >= 1 && v <= 355 {
				filtered = append(filtered, v)
			}
		}
		if len(filtered) < 20 {
			continue
		}
		pk := trResolvePrompt(row)
		ev := trString(row["condition_id"])
		if ev == "" {
			ev = trString(row["environment"])
		}
		if ev == "" {
			ev = pk
		}
		items = append(items, trItem{nums: filtered, src: c, prompt: pk, effort: trResolveEffort(row), env: ev, order: ri})
	}
	if len(items) == 0 {
		return nil, nil, errors.New("No valid reference sequences to fit v6 bank")
	}
	sort.SliceStable(items, func(i, j int) bool {
		if c := trCompareInts(items[i].nums, items[j].nums); c != 0 {
			return c < 0
		}
		if items[i].prompt != items[j].prompt {
			return items[i].prompt < items[j].prompt
		}
		return items[i].effort < items[j].effort
	})
	d := &trData{}
	for _, it := range items {
		d.raw = append(d.raw, it.nums)
		d.src = append(d.src, it.src)
		d.prompts = append(d.prompts, it.prompt)
		d.efforts = append(d.efforts, it.effort)
		d.env = append(d.env, it.env)
	}
	pure := make([]pureTuple, len(items))
	pureCache := map[string]pureTuple{}
	for i, seq := range d.raw {
		k := trRawKey(seq)
		if p, ok := pureCache[k]; ok {
			pure[i] = p
		} else {
			p := extractPurePortableTuple(seq)
			pure[i] = p
			if len(pureCache) < 8192 {
				pureCache[k] = p
			}
		}
	}
	orders := make([][]int, len(items))
	vh, vpl, vdyn, vfreq, vgeom, v1497, vchunk := make([][]float64, len(items)), make([][]float64, len(items)), make([][]float64, len(items)), make([][]float64, len(items)), make([][]float64, len(items)), make([][]float64, len(items)), make([][]float64, len(items))
	arrs := make([][]int, len(items))
	for i, p := range pure {
		arrs[i] = p.arr
		d.seqLen = append(d.seqLen, len(p.arr))
		orders[i] = p.order
		vh[i] = p.fh
		vpl[i] = p.fpl
		vdyn[i] = p.fdyn
		d.et = append(d.et, trSparseET{ix: p.etIdx, v: p.etVal})
		vfreq[i] = p.ffreq
		vgeom[i] = p.fgeom
		v1497[i] = p.f1497
		vchunk[i] = p.fchunk
	}
	d.xh = trMatrixRows(vh)
	d.xpl = trMatrixRows(vpl)
	d.xdyn = trMatrixRows(vdyn)
	d.xfreq = trMatrixRows(vfreq)
	d.xgeom = trMatrixRows(vgeom)
	d.x1497 = trMatrixRows(v1497)
	d.xchunk = trMatrixRows(vchunk)
	vtab, vgram := make([][]float64, len(items)), make([][]float64, len(items))
	for i, a := range arrs {
		vtab[i] = extractTabooFast(a)
		vgram[i] = extractSeqGrammar(a)
	}
	d.ftaboo = trMatrixRows(vtab)
	d.fgram = trMatrixRows(vgram)
	indices := trSubsetIndices(d.src, classes)
	missing := []string{}
	for c, ix := range indices {
		if len(ix) == 0 {
			missing = append(missing, modelIDs[c])
		}
	}
	if len(missing) > 0 {
		return nil, nil, fmt.Errorf("Candidates missing valid sequences: %v", missing)
	}
	bal := make([]float64, len(d.src))
	for i, c := range d.src {
		bal[i] = 1 / float64(len(indices[c])) / float64(classes)
	}
	d.hazard = trFitPooledHazard(orders, bal)
	arb0, ara0, arm := trFitPooledARLaw(arrs, d.src, classes)
	varx := make([][]float64, len(arrs))
	states := make([]arState, len(arrs))
	for i, a := range arrs {
		states[i] = precomputeARState(a)
		varx[i] = extractARFisherFromState(states[i], arb0, ara0, matrix{r: 355, c: 355, a: arm.a})
	}
	d.xar = trMatrixRows(varx)
	vcdf, vlex := make([][]float64, len(arrs)), make([][]float64, len(arrs))
	for i, p := range pure {
		c, l, o := extractWindowedCDFLexOrders(p.arr, p.order, p.marg99, d.hazard)
		vcdf[i], vlex[i] = c, l
		d.ordersW = append(d.ordersW, o)
	}
	d.xcdf = trMatrixRows(vcdf)
	d.xlex = trMatrixRows(vlex)
	th1, th3, tau1, tau2, tau3, cal, e := trFitInnerHeads(d, classes)
	if e != nil {
		return nil, nil, e
	}
	viewInputs := trViewInputs(d)
	cot := []float64{12, 16, 14, 12, 12}
	student := []bool{false, false, true, true, true}
	ranks := []int{96, 48, 96, 48, 96}
	pvPacked := make([]any, 5)
	for i := 0; i < 5; i++ {
		p, _, e := trFitPairView(viewInputs[i], d.src, classes, d.prompts, d.efforts, cot[i], student[i], 64, ranks[i])
		if e != nil {
			return nil, nil, e
		}
		pvPacked[i] = p
	}
	rank := trFitPLRankView(trFirstOrders(d), d.src, classes, d.hazard, 80)
	krPacked, _, e := trFitKRR(trKRRInput(d), d.src, classes, d.prompts, d.efforts, 144, 7)
	if e != nil {
		return nil, nil, e
	}
	splines := map[int]*trSpline{}
	vinputs := trVMFInputs(d)
	vcot := []float64{14, 8, 12, 16, 16, 12}
	vmPacked := make([]any, 6)
	vmDec := make([]*trVMFDec, 6)
	for i := 0; i < 6; i++ {
		p, v, e := trFitVMF(vinputs[i], d.src, classes, d.prompts, d.efforts, splines, vcot[i], d.env)
		if e != nil {
			return nil, nil, e
		}
		vmPacked[i], vmDec[i] = p, v
	}
	refPacked, _, e := trFitCleanRefiner(d.xcdf, d.xgeom, d.et, d.src, classes, d.prompts, d.efforts, vmDec[3].MUnit)
	if e != nil {
		return nil, nil, e
	}
	b4Packed, _, e := trFitBlock4(trB4Inputs(d), d.et, d.src, classes, d.prompts, d.efforts, d.env, []float64{.08, .10, .08, .08, .08, .40})
	if e != nil {
		return nil, nil, e
	}
	spOut := map[string]any{}
	for r, s := range splines {
		spOut[strconv.Itoa(r)] = trSplinePacked(s)
	}
	portable := map[string]any{"schema": "absolute_dominance_v6.portable.1", "M": classes, "present_sources": append([]string(nil), modelIDs...), "hazard": trPackF64(d.hazard), "ar_b0": trPackF64(arb0), "ar_a0": trPackF64(ara0), "rv_coefs": trPackF32(rank.coefs.a), "rv_shared": trPackF64(rank.shared), "psi_splines": spOut, "pvs": pvPacked, "vmfs": vmPacked, "kr_mm": krPacked, "ref_et": refPacked, "sref_b4": b4Packed, "theta_1": trPackF64(th1), "theta_3": trPackF64(th3), "tau_1": tau1, "tau_2": tau2, "tau_3": tau3}
	return portable, cal, nil
}

// BankSummary returns the JSON-ready summary printed by bank_builder.py.
// output should be the destination bank path; it is not accessed or written.
func BankSummary(bank map[string]any, output string) map[string]any {
	models, _ := bank["models"].([]any)
	method, _ := bank["method"].(map[string]any)
	total := 0
	for _, v := range models {
		if m, ok := v.(map[string]any); ok {
			switch n := m["response_count"].(type) {
			case int:
				total += n
			case float64:
				total += int(n)
			}
		}
	}
	return map[string]any{"output": output, "schema": bank["schema"], "method": method["name"], "model_count": len(models), "total_responses": total, "calibration": bank["calibration"]}
}
