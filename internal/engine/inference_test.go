package engine

import (
	"encoding/json"
	"math"
	"os"
	"testing"
)

func testSequence(n, offset int) []int {
	out := make([]int, n)
	state := uint32(0x9e3779b9 + offset)
	for i := range out {
		state = state*1664525 + 1013904223
		out[i] = int(state%355) + 1
	}
	return out
}

func TestTensorCodecs(t *testing.T) {
	input := []float64{0, -1.25, math.Pi, 1e-100}
	encoded := PackF64(input)
	decoded, err := unpackF64(encoded)
	if err != nil {
		t.Fatal(err)
	}
	for i := range input {
		if math.Float64bits(input[i]) != math.Float64bits(decoded[i]) {
			t.Fatalf("f64 value %d changed: %g != %g", i, decoded[i], input[i])
		}
	}
	f32, err := unpackF64(PackF32(input))
	if err != nil {
		t.Fatal(err)
	}
	for i := range input {
		if f32[i] != float64(float32(input[i])) {
			t.Fatalf("f32 value %d changed", i)
		}
	}
	m := newMatrix(2, 3)
	copy(m.a, []float64{-2, 0, 0.5, 1, -0.25, 3})
	for _, bits := range []int{8, 16} {
		packed := packMatInt(m, bits)
		got, err := unpackMatI16(packed)
		if err != nil {
			t.Fatal(err)
		}
		if got.r != m.r || got.c != m.c {
			t.Fatalf("shape changed for int%d", bits)
		}
		for i, want := range m.a {
			tolerance := 0.03
			if bits == 16 {
				tolerance = 0.0002
			}
			if math.Abs(got.a[i]-want) > tolerance {
				t.Fatalf("int%d value %d: got %g want %g", bits, i, got.a[i], want)
			}
		}
	}
}

func TestFeatureDimensions(t *testing.T) {
	arr := testSequence(90, 0)
	p := extractPurePortableTuple(arr)
	checks := []struct {
		name string
		got  []float64
		want int
	}{
		{"fh", p.fh, 222},
		{"fpl", p.fpl, 383},
		{"fdyn", p.fdyn, 539},
		{"ffreq", p.ffreq, 372},
		{"fgeom", p.fgeom, 436},
		{"marg99", p.marg99, 99},
		{"f1497", p.f1497, 1497},
		{"fchunk", p.fchunk, 1065},
		{"taboo", extractTabooFast(arr), 323},
		{"grammar", extractSeqGrammar(arr), 1401},
	}
	for _, check := range checks {
		if len(check.got) != check.want {
			t.Errorf("%s has dimension %d, want %d", check.name, len(check.got), check.want)
		}
	}
	fc := fastExtractCDF225(p.order, p.marg99, tables().hCum)
	if len(fc) != 225 {
		t.Fatalf("cdf dimension %d", len(fc))
	}
	if len(fastFullResidual(p.order, tables().hCum)) != 1065 {
		t.Fatal("full residual dimension mismatch")
	}
	longArr := testSequence(700, 9)
	longOrder := distinctOrder(longArr)
	longCDF, longLex, windowOrders := extractWindowedCDFLexOrders(longArr, longOrder, precomputeCDFMarg99(longArr), tables().hCum)
	if len(longCDF) != 225 || len(longLex) != 1065 || len(windowOrders) < 2 {
		t.Fatalf("long-sequence window branch returned cdf=%d lex=%d windows=%d", len(longCDF), len(longLex), len(windowOrders))
	}
	for _, idx := range p.etIdx {
		if idx < 0 || idx >= ETExtDim {
			t.Fatalf("sparse event index %d outside extended tensor", idx)
		}
	}
}

func TestSelectiveDecision(t *testing.T) {
	accepted := EvaluateSelectiveDecision([]float64{0.7, 0.1}, 0.2, []string{"a", "b"}, AcceptTauAbs, AcceptDomRival, AcceptDomU)
	if accepted["decision"] != "accept" || accepted["predicted_source"] != "a" {
		t.Fatalf("unexpected accept decision: %#v", accepted)
	}
	rejected := EvaluateSelectiveDecision([]float64{0.3, 0.2}, 0.5, []string{"a", "b"}, AcceptTauAbs, AcceptDomRival, AcceptDomU)
	if rejected["decision"] != "reject" || rejected["reject_reason"] != "outside_library_or_incompatible" || rejected["predicted_source"] != nil {
		t.Fatalf("unexpected reject decision: %#v", rejected)
	}
}

func TestPythonPortableParity(t *testing.T) {
	raw, err := os.ReadFile("../../data/unified_bank.json")
	if err != nil {
		t.Fatal(err)
	}
	var bank map[string]any
	if err := json.Unmarshal(raw, &bank); err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodePortableBank(bank["v6_portable"].(map[string]any))
	if err != nil {
		t.Fatal(err)
	}
	sequences := [][]int{testSequence(72, 1), testSequence(72, 2), testSequence(72, 3)}
	result, err := ScoreV6PortablePacket(sequences, decoded, 0.46, 1.65, 1.4)
	if err != nil {
		t.Fatal(err)
	}
	// Golden values produced by v6_portable.py with the same three sequences.
	known := []float64{1.4777897831925602e-07, 0.0005513510667864661, 1.5487856107055344e-06, 5.629102507030718e-09, 7.765175260767032e-09, 1.8809504843844394e-05, 7.563196306967053e-08, 3.7172876118473775e-08, 2.9711967280350005e-05, 2.071969884755255e-06, 3.395596551585793e-07, 0.022175161278760923, 1.3531384671752947e-05, 4.293732302976595e-06, 6.267565451044325e-12, 5.3351511857817165e-08, 4.156061571111785e-12, 2.885115424962864e-09, 3.102393518010622e-12, 8.633836165884609e-09, 4.996836494359145e-08, 0.00016726636605675905, 9.64010001115714e-07}
	conditional := []float64{6.4348424525153205e-06, 0.024007861545317408, 6.743984503724382e-05, 2.451119110023094e-07, 3.3812440705373647e-07, 0.0008190353029676549, 3.2932949751241466e-06, 1.618644302794448e-06, 0.0012937687794152884, 9.02212204089862e-05, 1.4785681353510721e-05, 0.9655884132564155, 0.0005892064589795935, 0.00018696496089748622, 2.7291294537961405e-10, 2.3231218493532e-06, 1.809702688245803e-10, 1.2562858011408184e-07, 1.3508967067680548e-10, 3.759491107610202e-07, 2.1758071390043116e-06, 0.007283395280042686, 4.197655546398128e-05}
	rawScores := []float64{-12.39131165561652, -4.1669023933804885, -10.04180299755735, -15.659079406589488, -15.337380396474579, -7.5449118255706065, -13.061150437666969, -13.771450064698431, -7.087724241062887, -9.750774354538772, -11.559379777112458, -0.4725460642951557, -7.874262366645747, -9.022117789043328, -22.459396708487446, -13.410127107603458, -22.870216814289677, -16.327464515615613, -23.162610786252817, -15.231340501934017, -13.47563931936784, -5.3596865963728195, -10.515927754269898}
	for field, expected := range map[string][]float64{"known_probabilities": known, "conditional_probabilities": conditional, "raw_scores": rawScores} {
		actual := result[field].([]float64)
		for index, want := range expected {
			tolerance := 1e-10
			if field == "raw_scores" {
				tolerance = 1e-8
			}
			if math.Abs(actual[index]-want) > tolerance {
				t.Errorf("%s[%d] = %.17g, Python = %.17g (difference %.3g)", field, index, actual[index], want, actual[index]-want)
			}
		}
	}
	if difference := math.Abs(result["unknown_probability"].(float64) - 0.9770345615436955); difference > 1e-10 {
		t.Errorf("unknown probability differs from Python by %.3g", difference)
	}
}

func TestPythonPortableParityK124(t *testing.T) {
	raw, err := os.ReadFile("../../data/unified_bank.json")
	if err != nil {
		t.Fatal(err)
	}
	var bank map[string]any
	if err := json.Unmarshal(raw, &bank); err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodePortableBank(bank["v6_portable"].(map[string]any))
	if err != nil {
		t.Fatal(err)
	}
	sequences := [][]int{testSequence(72, 1), testSequence(72, 2), testSequence(72, 3), testSequence(72, 4)}
	cases := []struct {
		k                             int
		known, conditional, rawScores []float64
		unknown                       float64
	}{
		{
			k:           1,
			known:       []float64{5.465914702336858e-06, 2.152369358885407e-05, 4.621214170743829e-06, 1.2182882038732695e-05, 4.689058507467021e-07, 1.6394747910905126e-05, 6.310194720388069e-07, 4.6968586838655046e-08, 2.5490715846467442e-05, 4.5591057653287485e-06, 0.0006696771950295502, 0.9199516341408477, 0.0015630955927548621, 0.03825816849548498, 1.163248064763034e-07, 2.014852763206125e-06, 8.427114010712965e-08, 3.0312882451467453e-05, 6.895580245281164e-07, 1.2673056758423786e-06, 2.778655901447834e-06, 2.537177473033602e-06, 3.0748855089171897e-06},
			conditional: []float64{5.690242044790224e-06, 2.2407050400204217e-05, 4.810874044760449e-06, 1.2682881343515721e-05, 4.881502790056852e-07, 1.706760697097678e-05, 6.569172272925199e-07, 4.8896230945468675e-08, 2.653688375330053e-05, 4.7462166399025436e-06, 0.0006971615071060588, 0.9577074932259183, 0.001627246809782335, 0.03982832714835526, 1.2109890854691838e-07, 2.0975446071918372e-06, 8.772972333340382e-08, 3.15569575482727e-05, 7.178582684092827e-07, 1.3193173389984545e-06, 2.892695093039621e-06, 2.6413061158781088e-06, 3.201082299779816e-06},
			rawScores:   []float64{-12.19090344966797, -10.820280576182205, -12.358777453831848, -11.389403077040836, -14.646788207282265, -11.092473897713626, -14.349853489819468, -16.947711197780585, -10.65112063050067, -12.372308431717158, -7.3826391340984765, -0.1573585558607039, -6.535011443574686, -3.3373225600254766, -16.040803876817417, -13.188888809558248, -16.363150751990197, -10.47786214634422, -14.261139362706999, -13.652541800133257, -12.867467609821583, -12.95838269985169, -12.766167264225095},
			unknown:     0.039423163494204876,
		},
		{
			k:           2,
			known:       []float64{1.5095296156998793e-05, 0.0032074176223743736, 0.00011893546732321119, 1.433736888849821e-06, 1.009075229238578e-06, 4.732936151103697e-06, 2.953365968038544e-06, 1.5257111072984796e-05, 0.00011600187379779964, 6.861225576836058e-07, 5.523911974040473e-06, 0.241676925452714, 0.00020846770173588757, 0.00029187392576017073, 7.569204545612347e-10, 1.149808682397937e-06, 1.0150121593350546e-09, 4.842928756530012e-07, 3.171956072279789e-09, 1.8743486580648908e-07, 3.669598555297869e-05, 0.0004988635697794735, 4.83499996812869e-05},
			conditional: []float64{6.130018482839632e-05, 0.013024937770581304, 0.00048298264927940717, 5.822233321406904e-06, 4.09773332134342e-06, 1.921988530904969e-05, 1.1993264512582595e-05, 6.195729576910038e-05, 0.00047106967828176703, 2.7862613070652866e-06, 2.2431943133985886e-05, 0.9814209701438121, 0.000846562300881787, 0.0011852649599983273, 3.073763063832619e-09, 4.669234973280684e-06, 4.1218424814713204e-09, 1.9666552070156146e-06, 1.2880932674391672e-08, 7.61150480104778e-07, 0.0001490179903369968, 0.0020258250459999723, 0.00019634354212663907},
			rawScores:   []float64{-9.866938889140261, -4.5081006583033485, -7.802741017032638, -12.221037826885535, -12.572287774842625, -11.026776310969755, -11.498376545635674, -9.856276377412142, -7.827715727244211, -12.958021083347205, -10.872235771413902, -0.18596497723253666, -7.241537950151551, -6.905000123712101, -19.767574461537365, -12.44172650624637, -19.47417675856911, -13.306387511937634, -18.334728895542554, -14.255645947937712, -8.978654708049342, -6.368989420536041, -8.702855856341907},
			unknown:     0.7537479503649693,
		},
		{
			k:           4,
			known:       []float64{4.4485377215039135e-08, 1.2673713737734712e-05, 7.49849624569443e-07, 8.71316331683964e-09, 5.377150930521556e-09, 3.092902076194579e-06, 7.721925700635527e-09, 2.7192968063256885e-09, 2.3197996977485894e-06, 4.923689616326204e-07, 2.847539245050003e-06, 0.030556119569067362, 7.368021951883324e-06, 3.6972121726114685e-07, 1.8583706901818792e-11, 4.99679978674188e-09, 1.5474252863149637e-12, 5.35829051030997e-10, 2.2970335004475923e-12, 1.2463445027822216e-09, 1.006024127050822e-07, 2.3491302697455178e-05, 1.6151655998036953e-07},
			conditional: []float64{1.453302081550515e-06, 0.0004140402017271953, 2.4496994033990747e-05, 2.8465215263976035e-07, 1.7566726707436697e-07, 0.00010104266405649111, 2.52269203879384e-07, 8.88372754463405e-08, 7.578602094844142e-05, 1.6085304466961845e-05, 9.302685446778455e-05, 0.9982442535930484, 0.00024070744837838246, 1.2078499684102121e-05, 6.071150030443586e-10, 1.6324149610016392e-07, 5.055315994679624e-11, 1.7505111206639904e-08, 7.504226729279438e-11, 4.0717088931643096e-08, 3.2866012372234483e-06, 0.0007674422753237462, 5.276618239959388e-06},
			rawScores:   []float64{-13.52940274009156, -7.877277930300788, -10.704690587499734, -15.159728366237408, -15.64240460626698, -9.287698160983432, -15.280499497334652, -16.32418995355521, -9.575327149597332, -11.125334915894271, -9.370352795844019, -0.0894877366047952, -8.419658716067968, -11.411814018575402, -21.310033328525126, -15.715765608485349, -23.795726108172946, -17.94850337677855, -23.400700044299438, -17.10434840421918, -12.71338703282313, -7.260177739704626, -12.239955597368956},
			unknown:     0.969390137274435,
		},
	}
	for _, tc := range cases {
		result, err := ScoreV6PortablePacket(sequences[:tc.k], decoded, 0.46, 1.65, 1.4)
		if err != nil {
			t.Fatalf("K=%d: %v", tc.k, err)
		}
		for field, expected := range map[string][]float64{"known_probabilities": tc.known, "conditional_probabilities": tc.conditional, "raw_scores": tc.rawScores} {
			actual := result[field].([]float64)
			for index, want := range expected {
				tolerance := 1e-10
				if field == "raw_scores" {
					tolerance = 1e-8
				}
				if math.Abs(actual[index]-want) > tolerance {
					t.Errorf("K=%d %s[%d] = %.17g, Python = %.17g (difference %.3g)", tc.k, field, index, actual[index], want, actual[index]-want)
				}
			}
		}
		if difference := math.Abs(result["unknown_probability"].(float64) - tc.unknown); difference > 1e-10 {
			t.Errorf("K=%d unknown probability differs from Python by %.3g", tc.k, difference)
		}
	}
}

func TestRealPortableBankK123Plus(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping full portable-bank inference in short mode")
	}
	raw, err := os.ReadFile("../../data/unified_bank.json")
	if err != nil {
		t.Fatal(err)
	}
	var portable map[string]any
	if err := json.Unmarshal(raw, &portable); err != nil {
		t.Fatal(err)
	}
	portableV6, ok := portable["v6_portable"].(map[string]any)
	if !ok {
		t.Fatal("bank has no v6_portable object")
	}
	decoded, err := DecodePortableBank(portableV6)
	if err != nil {
		t.Fatal(err)
	}
	M := decoded["M"].(int)
	if _, err := ScoreV6PortablePacket(nil, decoded, AcceptTauAbs, AcceptDomRival, AcceptDomU); err == nil {
		t.Fatal("empty packet was accepted")
	}
	if _, err := ScoreV6PortablePacket([][]int{{0, 356}}, decoded, AcceptTauAbs, AcceptDomRival, AcceptDomU); err == nil {
		t.Fatal("packet without in-range values was accepted")
	}
	sequences := [][]int{testSequence(72, 1), testSequence(72, 2), testSequence(72, 3), testSequence(72, 4)}
	for k := 1; k <= 4; k++ {
		result, err := ScoreV6PortablePacket(sequences[:k], decoded, AcceptTauAbs, AcceptDomRival, AcceptDomU)
		if err != nil {
			t.Fatalf("K=%d: %v", k, err)
		}
		for _, field := range []string{"known_probabilities", "conditional_probabilities", "raw_scores"} {
			values, ok := result[field].([]float64)
			if !ok || len(values) != M {
				t.Fatalf("K=%d field %s has invalid shape", k, field)
			}
			for _, value := range values {
				if math.IsNaN(value) || math.IsInf(value, 0) {
					t.Fatalf("K=%d field %s contains %g", k, field, value)
				}
			}
		}
		for _, field := range []string{"known_probabilities", "conditional_probabilities"} {
			values := result[field].([]float64)
			total := sum(values)
			if field == "known_probabilities" {
				total += result["unknown_probability"].(float64)
			}
			if math.Abs(total-1) > 1e-12 {
				t.Fatalf("K=%d %s sums to %.17g", k, field, total)
			}
		}
		if _, ok := result["decision_checks"].(map[string]any); !ok {
			t.Fatalf("K=%d lacks decision checks", k)
		}
		if _, err := json.Marshal(result); err != nil {
			t.Fatalf("K=%d result is not JSON serializable: %v", k, err)
		}
	}
}
