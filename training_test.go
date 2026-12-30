package modeldetector

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestReadRowsAndNumberParsing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rows.jsonl")
	long := "1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20"
	lines := []any{
		map[string]any{"source": "a", "text": long, "condition_id": "train"},
		map[string]any{"source": "b", "text": long, "strict_valid": false},
		map[string]any{"source": "c", "text": "1 2 3"},
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	enc := json.NewEncoder(f)
	for _, line := range lines {
		if err := enc.Encode(line); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	rows, err := ReadRows(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("got %d admitted rows, want 1", len(rows))
	}
	nums := rows[0]["numbers"].([]int)
	if len(nums) != 20 || nums[19] != 20 {
		t.Fatalf("unexpected numbers: %v", nums)
	}
	counts := rows[0]["counts"].([]int)
	if len(counts) != 355 || counts[0] != 1 || counts[19] != 1 || counts[20] != 0 {
		t.Fatalf("unexpected counts")
	}
	missing, err := ReadRows(filepath.Join(dir, "missing.jsonl"))
	if err != nil || len(missing) != 0 {
		t.Fatalf("missing file: rows=%v err=%v", missing, err)
	}

	got := trParseNumbers("1 2 999 3,4a5 6 7 8")
	want := []int{1, 2, 3, 4}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("longest run = %v, want %v", got, want)
	}
	got = trParseNumbers("1 2 3λ4 5 6 7 8")
	want = []int{4, 5, 6, 7, 8}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Unicode alphabetic split = %v, want %v", got, want)
	}
	got = trParseNumbers("١ ٢ ٣ ٤")
	want = []int{1, 2, 3, 4}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Unicode decimal digits = %v, want %v", got, want)
	}
}

func TestBuildBankSingleModelAndHeldOutRejection(t *testing.T) {
	row := map[string]any{
		"source": "model-a", "numbers": []int{1, 2, 3},
		"counts":   append([]int{1, 1, 1}, make([]int, 352)...),
		"provider": "p2", "family_id": "family-a",
	}
	bank, err := BuildBank([]map[string]any{row})
	if err != nil {
		t.Fatal(err)
	}
	if bank["schema"] != "single-model-subbank-v6" {
		t.Fatalf("schema = %v", bank["schema"])
	}
	models := bank["models"].([]any)
	entry := models[0].(map[string]any)
	if entry["response_count"] != 1 || entry["valid_number_count"] != 3 {
		t.Fatalf("bad model entry: %#v", entry)
	}
	cal := bank["calibration"].(map[string]any)
	if cal["1"].(map[string]any)["fallback"] != true {
		t.Fatal("single-model calibration is not fallback")
	}
	summary := BankSummary(bank, "bank.json")
	if summary["model_count"] != 1 || summary["total_responses"] != 1 || summary["output"] != "bank.json" {
		t.Fatalf("bad summary: %#v", summary)
	}

	held := map[string]any{"source": "model-a", "split": "test"}
	if _, err := BuildBank([]map[string]any{held}); err == nil {
		t.Fatal("held-out row was accepted")
	}
}

func TestPortableTrainingCodecs(t *testing.T) {
	v := []float64{0, -1.25, math.Pi, math.Inf(1)}
	decoded := trUnpackF64(trPackF64(v))
	if !reflect.DeepEqual(decoded, v) {
		t.Fatalf("f64 round trip: %v", decoded)
	}
	f32 := []float64{1.0 / 3, -2.5}
	decoded = trUnpackF64(trPackF32(f32))
	if decoded[0] != float64(float32(f32[0])) || decoded[1] != -2.5 {
		t.Fatalf("f32 round trip: %v", decoded)
	}
	for _, bits := range []int{8, 16} {
		m := trMatFromRows([][]float64{{0, 1, -1}, {.25, -.5, 2}})
		packed := trPackMat(m, bits)
		q := trUnpackMat(packed)
		if q.r != 2 || q.c != 3 || q.at(0, 0) != 0 {
			t.Fatalf("bad int%d matrix shape", bits)
		}
		if math.Abs(q.at(0, 1)-1) > 1e-5 || math.Abs(q.at(1, 2)-2) > 1e-4 {
			t.Fatalf("bad int%d endpoints: %v", bits, q.a)
		}
	}
}

func TestPLAnalyticGradient(t *testing.T) {
	orders := [][]int{{0, 1, 3}, {2, 1}, {3, 0, 2, 1}}
	weights := []float64{.5, .3, .2}
	packed := trPackOrders(orders, weights)
	prior := make([]float64, 355)
	for i := range prior {
		prior[i] = math.Log(1 + float64(i%7))
	}
	beta := make([]float64, 355)
	for i := range beta {
		beta[i] = .01 * math.Sin(float64(i)*.37)
	}
	f, grad := trPLLossGrad(beta, packed, prior, trPLRankL2)
	if !isFinite(f) {
		t.Fatalf("non-finite objective: %v", f)
	}
	for _, j := range []int{0, 1, 2, 3, 17, 354} {
		h := 1e-6
		xp, xm := append([]float64(nil), beta...), append([]float64(nil), beta...)
		xp[j] += h
		xm[j] -= h
		fp, _ := trPLLossGrad(xp, packed, prior, trPLRankL2)
		fm, _ := trPLLossGrad(xm, packed, prior, trPLRankL2)
		numeric := (fp - fm) / (2 * h)
		if math.Abs(numeric-grad[j]) > 2e-5*math.Max(1, math.Abs(numeric)) {
			t.Errorf("gradient[%d] = %.9g, numeric %.9g", j, grad[j], numeric)
		}
	}
}

func TestARAnalyticGradient(t *testing.T) {
	states := []*trARState{trPrecomputeAR([]int{1, 2, 4, 2, 5, 1, 7})}
	weights := []float64{1}
	obsTok, obsDyn := make([]float64, 355), make([]float64, 20)
	st := states[0]
	l := len(st.z)
	for i, z := range st.z {
		obsTok[z] += 1 / float64(l)
		if i > 0 {
			for k := 0; k < 11; k++ {
				obsDyn[k] += trMarkovBasis(st.z[i-1], z, k) / float64(l)
			}
		}
		lag, occ := st.lag[i][z], st.occ[i][z]
		if lag >= 1 {
			obsDyn[10+int(lag)] += 1 / float64(l)
		}
		if occ >= 1 {
			obsDyn[17] += 1 / float64(l)
		}
		if occ >= 2 {
			obsDyn[18] += 1 / float64(l)
		}
		if i >= 2 && z >= st.apLo[i-2] && z < st.apHi[i-2] {
			obsDyn[19] += 1 / float64(l)
		}
	}
	binit := make([]float64, 355)
	theta := make([]float64, 375)
	for i := range theta {
		theta[i] = .002 * math.Sin(float64(i+1)*.31)
	}
	theta[374] = .2
	fun := func(x []float64) (float64, []float64) {
		return trPooledARObjectiveComplete(x, binit, states, weights, obsTok, obsDyn)
	}
	f, grad := fun(theta)
	if !isFinite(f) {
		t.Fatalf("non-finite AR objective: %v", f)
	}
	for _, j := range []int{0, 1, 4, 355, 360, 366, 372, 374} {
		h := 1e-5
		xp, xm := append([]float64(nil), theta...), append([]float64(nil), theta...)
		xp[j] += h
		xm[j] -= h
		fp, _ := fun(xp)
		fm, _ := fun(xm)
		numeric := (fp - fm) / (2 * h)
		if math.Abs(numeric-grad[j]) > 3e-5*math.Max(1, math.Abs(numeric)) {
			t.Errorf("AR gradient[%d] = %.9g, numeric %.9g", j, grad[j], numeric)
		}
	}
}

func TestTrainingComponentSmoke(t *testing.T) {
	x := trMatFromRows([][]float64{
		{0, .2, .4, .1}, {.1, .1, .5, .2}, {.2, .3, .3, .1},
		{2, 2.2, 2.4, 2.1}, {2.1, 2.1, 2.5, 2.2}, {2.2, 2.3, 2.3, 2.1},
	})
	y := []int{0, 0, 0, 1, 1, 1}
	prompts := []string{"p::x", "p::x", "p::x", "p::x", "p::x", "p::x"}
	efforts := []string{"unknown", "unknown", "unknown", "unknown", "unknown", "unknown"}
	pairPacked, pair, err := trFitPairView(x, y, 2, prompts, efforts, 12, false, 64, 3)
	if err != nil {
		t.Fatal(err)
	}
	if pairPacked["Q"] == nil || pair.W1.r != 1 || pair.W1.c == 0 {
		t.Fatalf("bad pair view")
	}
	krPacked, kr, err := trFitKRR(x, y, 2, prompts, efforts, 3, 2)
	if err != nil {
		t.Fatal(err)
	}
	if krPacked["n_lm"] != 4 || kr.Zlm.r != 4 || kr.alphaR.c != 2 {
		t.Fatalf("bad KRR")
	}
	splines := map[int]*trSpline{}
	vmPacked, vm, err := trFitVMF(x, y, 2, prompts, efforts, splines, 12, []string{"e", "e", "e", "f", "f", "f"})
	if err != nil {
		t.Fatal(err)
	}
	if vmPacked["r"].(int) < 1 || vm.MUnit.r != 2 || len(vm.open.kap1) != 2 {
		t.Fatalf("bad vMF")
	}
	for i, v := range vm.kappa {
		if !isFinite(v) || v <= 0 {
			t.Fatalf("kappa[%d] = %v", i, v)
		}
	}
}

func TestCleanRefinerCreatesSparseETPair(t *testing.T) {
	const classes, promptsPerClass = 2, 4
	n := classes * promptsPerClass
	xcdf, xgeom := trNewMat(n, 225), trNewMat(n, 2)
	src, prompts, efforts := make([]int, n), make([]string, n), make([]string, n)
	et := make([]trSparseET, n)
	for i := 0; i < n; i++ {
		c, p := i/promptsPerClass, i%promptsPerClass
		src[i], prompts[i], efforts[i] = c, "p"+string(rune('a'+p)), "unknown"
		for j := 0; j < 225; j++ {
			base := math.Sin(float64(j+1)*.17+float64(p)) + float64(c)*.4
			if j < len(subliminalCols) {
				base += float64(c) * .2
			}
			xcdf.set(i, j, base)
		}
		xgeom.set(i, 0, float64(c)*.3+float64(p)*.01)
		xgeom.set(i, 1, math.Cos(float64(p)))
		et[i] = trSparseET{ix: []int{10 + p, 100 + c}, v: []float64{1 + .1*float64(c), .5}}
	}
	munit := trMatFromRows([][]float64{{1}, {1}})
	packed, dec, err := trFitCleanRefiner(xcdf, xgeom, et, src, classes, prompts, efforts, munit)
	if err != nil {
		t.Fatal(err)
	}
	if len(dec.pairs) != 1 || len(dec.pairs[0].wi) == 0 {
		t.Fatalf("refiner did not fit sparse ET pair: %#v", dec.pairs)
	}
	if len(packed["pairs"].([]any)) != 1 {
		t.Fatal("refiner pair was not exported")
	}
}

func TestBuildBankFullPortableSmoke(t *testing.T) {
	if testing.Short() {
		t.Skip("full v6 fit")
	}
	seqs := [][]int{
		{1, 2, 4, 7, 11, 16, 22, 29, 37, 46, 56, 67, 79, 92, 106, 121, 137, 154, 172, 191},
		{2, 3, 5, 8, 12, 17, 23, 30, 38, 47, 57, 68, 80, 93, 107, 122, 138, 155, 173, 192},
		{200, 193, 181, 165, 146, 124, 99, 81, 70, 52, 43, 31, 28, 19, 15, 9, 6, 4, 3, 1},
		{201, 194, 182, 166, 147, 125, 100, 82, 71, 53, 44, 32, 29, 20, 16, 10, 7, 5, 4, 2},
		{3, 4, 6, 9, 13, 18, 24, 31, 39, 48, 58, 69, 81, 94, 108, 123, 139, 156, 174, 193},
		{4, 5, 7, 10, 14, 19, 25, 32, 40, 49, 59, 70, 82, 95, 109, 124, 140, 157, 175, 194},
		{202, 195, 183, 167, 148, 126, 101, 83, 72, 54, 45, 33, 30, 21, 17, 11, 8, 6, 5, 3},
		{203, 196, 184, 168, 149, 127, 102, 84, 73, 55, 46, 34, 31, 22, 18, 12, 9, 7, 6, 4},
		{5, 6, 8, 11, 15, 20, 26, 33, 41, 50, 60, 71, 83, 96, 110, 125, 141, 158, 176, 195},
		{6, 7, 9, 12, 16, 21, 27, 34, 42, 51, 61, 72, 84, 97, 111, 126, 142, 159, 177, 196},
		{204, 197, 185, 169, 150, 128, 103, 85, 74, 56, 47, 35, 32, 23, 19, 13, 10, 8, 7, 5},
		{205, 198, 186, 170, 151, 129, 104, 86, 75, 57, 48, 36, 33, 24, 20, 14, 11, 9, 8, 6},
	}
	rows := make([]map[string]any, len(seqs))
	for i, seq := range seqs {
		source := "model-a"
		if i >= len(seqs)/2 {
			source = "model-b"
		}
		counts := make([]int, 355)
		for _, v := range seq {
			counts[v-1]++
		}
		prompt := "prompt-a"
		if (i < 8 && i%4 >= 2) || (i >= 8 && i%2 == 1) {
			prompt = "prompt-b"
		}
		rows[i] = map[string]any{"source": source, "numbers": seq, "counts": counts, "prompt_key": prompt, "provider": "test", "reasoning_effort": "unknown"}
	}
	bank, err := BuildBank(rows)
	if err != nil {
		t.Fatal(err)
	}
	if bank["schema"] != "absolute-dominance-v6-bank" {
		t.Fatalf("schema = %v", bank["schema"])
	}
	portable := bank["v6_portable"].(map[string]any)
	if portable["schema"] != "absolute_dominance_v6.portable.1" || portable["M"] != 2 {
		t.Fatalf("bad portable header")
	}
	if len(portable["pvs"].([]any)) != 5 || len(portable["vmfs"].([]any)) != 6 {
		t.Fatal("missing pair views or vMF channels")
	}
	cal := bank["calibration"].(map[string]any)
	for _, k := range []string{"1", "2", "3"} {
		entry, ok := cal[k].(map[string]any)
		if !ok || entry["cv_samples"].(int) == 0 || entry["fallback"].(bool) {
			t.Fatalf("OOF calibration %s did not run: %#v", k, cal[k])
		}
	}
	if _, ok := portable["kr_mm"].(map[string]any); !ok {
		t.Fatal("missing KRR")
	}
	if _, ok := portable["ref_et"].(map[string]any); !ok {
		t.Fatal("missing refiner")
	}
	if _, ok := portable["sref_b4"].(map[string]any); !ok {
		t.Fatal("missing sibling expert")
	}
	if _, err := DecodePortableBank(portable); err != nil {
		t.Fatalf("exported portable bank does not decode: %v", err)
	}
}
