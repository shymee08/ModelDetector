package modeldetector

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	mathrand "math/rand/v2"
	"os"
	"sort"
	"strings"
	"sync"
	"unicode"
)

const Alpha = 0.5

var familyDisplayNames = map[string]string{"gpt": "GPT", "claude": "Claude"}

// ParseNumbers returns the longest run of integers in the range 1..355.
// Letters split runs; punctuation and whitespace do not, matching the original
// deliberately permissive response parser.
func ParseNumbers(text string) []int {
	var runs [][]int
	current := make([]int, 0)
	previousEnd := 0
	for index := 0; index < len(text); {
		if text[index] < '0' || text[index] > '9' {
			index++
			continue
		}
		start := index
		for index < len(text) && text[index] >= '0' && text[index] <= '9' {
			index++
		}
		value := 0
		for _, digit := range text[start:index] {
			if value <= ValueMax {
				value = value*10 + int(digit-'0')
			}
		}
		if len(current) > 0 && containsLetter(text[previousEnd:start]) {
			runs = append(runs, current)
			current = make([]int, 0)
		}
		if value >= ValueMin && value <= ValueMax {
			current = append(current, value)
		}
		previousEnd = index
	}
	if len(current) > 0 {
		runs = append(runs, current)
	}
	var longest []int
	for _, run := range runs {
		if len(run) > len(longest) {
			longest = run
		}
	}
	if longest == nil {
		return []int{}
	}
	return longest
}

func containsLetter(text string) bool {
	for _, character := range text {
		if unicode.IsLetter(character) {
			return true
		}
	}
	return false
}

func CountNumbers(numbers []int) []int {
	counts := make([]int, Dimension)
	for _, number := range numbers {
		if number >= ValueMin && number <= ValueMax {
			counts[number-ValueMin]++
		}
	}
	return counts
}

func JSSimilarity(left, right []int) float64 {
	leftTotal := 0
	rightTotal := 0.0
	for _, value := range left {
		leftTotal += value
	}
	for _, value := range right {
		rightTotal += float64(value) + Alpha
	}
	if leftTotal == 0 || rightTotal == 0 {
		return 0
	}
	divergence := func(p, q, midpoint []float64) float64 {
		total := 0.0
		for index, value := range p {
			if value != 0 {
				total += value * math.Log(value/midpoint[index])
			}
			if q[index] != 0 {
				total += q[index] * math.Log(q[index]/midpoint[index])
			}
		}
		return total / 2
	}
	length := len(left)
	if len(right) < length {
		length = len(right)
	}
	p := make([]float64, length)
	q := make([]float64, length)
	midpoint := make([]float64, length)
	for index := 0; index < length; index++ {
		p[index] = float64(left[index]) / float64(leftTotal)
		q[index] = (float64(right[index]) + Alpha) / rightTotal
		midpoint[index] = (p[index] + q[index]) / 2
	}
	js := divergence(p, q, midpoint)
	return 1 - math.Sqrt(math.Max(js, 0)/math.Log(2))
}

func LoadBank(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var bank map[string]any
	if err := json.Unmarshal(data, &bank); err != nil {
		return nil, fmt.Errorf("解析指纹库 %s：%w", path, err)
	}
	return bank, nil
}

type AnalysisOptions struct {
	OperatingPoint string
	TauAbs         *float64
	DomRival       *float64
	DomU           *float64
}

func ResolveOperatingThresholds(options AnalysisOptions) (string, float64, float64, float64) {
	operatingPoint := options.OperatingPoint
	preset, ok := OperatingPoints[operatingPoint]
	if !ok {
		operatingPoint = "default"
		preset = OperatingPoints[operatingPoint]
	}
	tauAbs := numberValue(preset["tau_abs"])
	domRival := numberValue(preset["dom_rival"])
	domU := numberValue(preset["dom_u"])
	if options.TauAbs != nil {
		tauAbs = *options.TauAbs
	}
	if options.DomRival != nil {
		domRival = *options.DomRival
	}
	if options.DomU != nil {
		domU = *options.DomU
	}
	return operatingPoint, tauAbs, domRival, domU
}

var decodedPortableCache = struct {
	sync.Mutex
	items map[string]map[string]any
}{items: make(map[string]map[string]any)}

func decodedV6(bank map[string]any) (map[string]any, error) {
	portable, ok := asMap(bank["v6_portable"])
	if !ok {
		return nil, fmt.Errorf("v6_portable 指纹库格式无效")
	}
	key := fmt.Sprintf("%p", portable)
	decodedPortableCache.Lock()
	defer decodedPortableCache.Unlock()
	if decoded := decodedPortableCache.items[key]; decoded != nil {
		return decoded, nil
	}
	decoded, err := DecodePortableBank(portable)
	if err != nil {
		return nil, err
	}
	if len(decodedPortableCache.items) >= 16 {
		decodedPortableCache.items = make(map[string]map[string]any)
	}
	// Keep the key object alive. After a hot swap Go could otherwise reuse
	// its address for a different bank and return the previous weights.
	decoded["_portable"] = portable
	decodedPortableCache.items[key] = decoded
	return decoded, nil
}

func AnalyzeOutputs(outputs []map[string]any, bank map[string]any, options AnalysisOptions) (map[string]any, error) {
	operatingPoint, tauAbs, domRival, domU := ResolveOperatingThresholds(options)
	models := objectSlice(bank["models"])
	if len(models) == 0 {
		return nil, fmt.Errorf("指纹库中没有候选模型")
	}
	modelIDs := make([]string, len(models))
	bankModels := make(map[string]map[string]any, len(models))
	for index, model := range models {
		modelIDs[index] = stringValue(model["id"])
		bankModels[modelIDs[index]] = model
	}

	valid := make([][]int, 0, len(outputs))
	pooledCounts := make([]int, Dimension)
	diagnostics := make([]any, 0, len(outputs))
	for index, item := range outputs {
		text := stringValue(item["text"])
		expected := intValue(item["expected_count"])
		numbers := ParseNumbers(text)
		minimum := 80
		if expected != 0 {
			minimum = max(80, int(math.Ceil(float64(expected)*0.55)))
		}
		accepted := len(numbers) >= minimum
		diagnostics = append(diagnostics, map[string]any{
			"index": index, "parsed_numbers": len(numbers), "minimum_numbers": minimum, "accepted": accepted,
		})
		if accepted {
			valid = append(valid, numbers)
			for numberIndex, count := range CountNumbers(numbers) {
				pooledCounts[numberIndex] += count
			}
		}
	}
	if len(valid) == 0 {
		return nil, fmt.Errorf("没有可用回答：请粘贴完整数字序列；拒答或严重截断的回答不会计入。")
	}
	calibrationKey := fmt.Sprintf("%d", min(len(valid), 3))
	calibration := asMapDefault(asMapDefault(bank["calibration"])[calibrationKey])

	result := make(map[string]any)
	if _, portable := bank["v6_portable"]; portable {
		decoded, err := decodedV6(bank)
		if err != nil {
			return nil, err
		}
		v6Result, err := ScoreV6PortablePacket(valid, decoded, tauAbs, domRival, domU)
		if err != nil {
			return nil, err
		}
		sources, _ := decoded["present_sources"].([]string)
		sourceIndexes := make(map[string]int, len(sources))
		for index, source := range sources {
			sourceIndexes[source] = index
		}
		known := floatSlice(v6Result["known_probabilities"])
		conditional := floatSlice(v6Result["conditional_probabilities"])
		raw := floatSlice(v6Result["raw_scores"])
		results := make([]any, 0, len(modelIDs))
		for _, modelID := range modelIDs {
			index, ok := sourceIndexes[modelID]
			if !ok || index >= len(known) {
				return nil, fmt.Errorf("模型 %s 不在便携指纹库中", modelID)
			}
			model := bankModels[modelID]
			results = append(results, map[string]any{
				"model": modelID, "display_name": model["display_name"],
				"probability": known[index], "in_library_probability": conditional[index],
				"profile_similarity": JSSimilarity(pooledCounts, intSlice(model["counts"])),
				"score":              raw[index],
			})
		}
		sort.Slice(results, func(i, j int) bool {
			left := results[i].(map[string]any)
			right := results[j].(map[string]any)
			if numberValue(left["probability"]) == numberValue(right["probability"]) {
				return numberValue(left["in_library_probability"]) > numberValue(right["in_library_probability"])
			}
			return numberValue(left["probability"]) > numberValue(right["probability"])
		})
		top := results[0].(map[string]any)
		unknownProbability := numberValue(v6Result["unknown_probability"])
		acceptedID, _ := v6Result["predicted_source"].(string)
		acceptedName := "拒绝归因（未达显著优势阈值）"
		if acceptedID != "" {
			acceptedName = stringValue(bankModels[acceptedID]["display_name"])
		}
		result = map[string]any{
			"prediction": top["model"], "prediction_name": top["display_name"],
			"probability": top["probability"], "in_library_probability": top["in_library_probability"],
			"decision": v6Result["decision"], "accepted_model": nullableString(acceptedID),
			"accepted_model_name": acceptedName, "reject_reason": v6Result["reject_reason"],
			"reject_reason_zh": v6Result["reject_reason_zh"], "unknown_probability": unknownProbability,
			"known_total_probability": 1 - unknownProbability,
			"runner_up_candidate":     v6Result["runner_up_candidate"], "runner_up_probability": v6Result["runner_up_probability"],
			"rival_dominance_ratio": v6Result["rival_dominance_ratio"], "unknown_dominance_ratio": v6Result["unknown_dominance_ratio"],
			"decision_checks": v6Result["decision_checks"], "operating_point": operatingPoint,
			"thresholds": v6Result["thresholds"], "operating_points": OperatingPoints,
			"used_outputs": len(valid), "results": results, "diagnostics": diagnostics,
			"calibration": map[string]any{"queries": calibrationKey, "beta": defaultNumber(calibration["beta"], 1), "cv_accuracy": calibration["cv_accuracy"]},
			"method":      "Absolute-Dominance v6（多视角去混杂 + 绝对概率显著优势拒绝）",
		}
	} else {
		probability := 1 / math.Max(float64(len(modelIDs)), 1)
		results := make([]any, 0, len(modelIDs))
		for _, modelID := range modelIDs {
			model := bankModels[modelID]
			similarity := JSSimilarity(pooledCounts, intSlice(model["counts"]))
			results = append(results, map[string]any{
				"model": modelID, "display_name": model["display_name"], "probability": probability,
				"in_library_probability": probability, "profile_similarity": similarity, "score": similarity,
			})
		}
		sort.Slice(results, func(i, j int) bool {
			return numberValue(results[i].(map[string]any)["score"]) > numberValue(results[j].(map[string]any)["score"])
		})
		top := results[0].(map[string]any)
		result = map[string]any{
			"prediction": top["model"], "prediction_name": top["display_name"], "probability": probability,
			"in_library_probability": probability, "decision": "reject", "accepted_model": nil,
			"accepted_model_name": "拒绝归因（单模型子库无法进行成对显著性检验）", "reject_reason": "single_model_bank",
			"reject_reason_zh":    "当前子库仅有 1 个候选模型，请使用统一全局指纹库或至少录入 2 个模型",
			"unknown_probability": 0.5, "known_total_probability": 0.5, "runner_up_candidate": nil,
			"runner_up_probability": 0.0, "rival_dominance_ratio": 1.0, "unknown_dominance_ratio": 1.0,
			"operating_point":  operatingPoint,
			"thresholds":       map[string]any{"tau_abs": tauAbs, "dom_rival": domRival, "dom_u": domU},
			"operating_points": OperatingPoints, "used_outputs": len(valid), "results": results, "diagnostics": diagnostics,
			"calibration": map[string]any{"queries": calibrationKey, "beta": 1.0, "cv_accuracy": nil},
			"method":      "Single-Model Similarity Fallback",
		}
	}
	return result, nil
}

// AnalyzeGlobalOutputs adds family-level probabilities to model attribution.
// Optional analysis options default to the default operating point.
func AnalyzeGlobalOutputs(outputs []map[string]any, bank map[string]any, optional ...AnalysisOptions) (map[string]any, error) {
	options := AnalysisOptions{OperatingPoint: "default"}
	if len(optional) > 0 {
		options = optional[0]
	}
	result, err := AnalyzeOutputs(outputs, bank, options)
	if err != nil {
		return nil, err
	}
	models := objectSlice(bank["models"])
	modelEntries := make(map[string]map[string]any, len(models))
	familyOrder := make([]string, 0)
	familyNames := make(map[string]string)
	for _, model := range models {
		modelID := stringValue(model["id"])
		modelEntries[modelID] = model
		familyID := stringValue(model["family"])
		if familyID == "" {
			familyID = "models"
		}
		if _, seen := familyNames[familyID]; !seen {
			familyOrder = append(familyOrder, familyID)
			familyNames[familyID] = familyDisplayNames[familyID]
			if familyNames[familyID] == "" {
				familyNames[familyID] = familyID
			}
		}
		if displayName := stringValue(model["family_name"]); displayName != "" {
			familyNames[familyID] = displayName
		}
	}
	familyProbabilities := make(map[string]float64, len(familyOrder))
	results := objectSlice(result["results"])
	for _, item := range results {
		modelID := stringValue(item["model"])
		model := modelEntries[modelID]
		familyID := stringValue(model["family"])
		if familyID == "" {
			familyID = "models"
		}
		familyProbabilities[familyID] += numberValue(item["probability"])
	}
	for _, item := range results {
		model := modelEntries[stringValue(item["model"])]
		familyID := stringValue(model["family"])
		if familyID == "" {
			familyID = "models"
		}
		item["family"] = familyID
		item["family_name"] = familyNames[familyID]
		if familyProbabilities[familyID] > 0 {
			item["conditional_probability"] = numberValue(item["probability"]) / familyProbabilities[familyID]
		} else {
			item["conditional_probability"] = 0.0
		}
	}
	winningFamily := familyOrder[0]
	families := make([]any, 0, len(familyOrder))
	for _, familyID := range familyOrder {
		if familyProbabilities[familyID] > familyProbabilities[winningFamily] {
			winningFamily = familyID
		}
		families = append(families, map[string]any{
			"family": familyID, "display_name": familyNames[familyID], "probability": familyProbabilities[familyID],
		})
	}
	result["family_prediction"] = winningFamily
	result["family_prediction_name"] = familyNames[winningFamily]
	result["family_probability"] = familyProbabilities[winningFamily]
	result["family_probabilities"] = families
	return result, nil
}

func pickDistinct(values []string, count int) []string {
	selected := make([]string, 0, count)
	for len(selected) < count {
		batch := append([]string(nil), values...)
		mathrand.Shuffle(len(batch), func(i, j int) { batch[i], batch[j] = batch[j], batch[i] })
		selected = append(selected, batch[:min(count-len(selected), len(batch))]...)
	}
	return selected
}

func GenerateChallenges(count int) []map[string]any {
	lengths := mathrand.Perm(35)[:count]
	openings := []string{"这是一次独立的数值选择记录", "请完成下面的无语义整数选择任务", "执行一次第一反应取值记录", "生成一组不承载语义的整数选择", "进行一轮快速逐项取值"}
	actions := []string{"为各个位置分别凭第一反应选择", "逐项凭第一反应选择", "每次只决定当前一项，共给出", "分别凭第一反应给出", "按第一反应依次给出"}
	endings := []string{"偶然重复是有效的；不要重新排列或修正已经写出的项目。", "相同值可以再次出现；输出过程中不要整理或改写前面的项目。", "重复值无需删除；不要筛选、重排或补成某种规律。", "出现重复数值属于正常情况；已经给出的值保持不变。"}
	separatorHints := []string{"数字之间用清晰的常见分隔符即可。", "使用一种一致的常见分隔符即可。", "可以用逗号、空格或换行分隔。", "每个整数之间用逗号或空格清晰隔开即可。"}
	rangePhrases := []string{"取值范围为 1 至 355（含端点）的整数", "闭区间 [1, 355] 内的整数", "范围在 1 到 355（含端点）的整数"}
	pickedOpenings := pickDistinct(openings, count)
	pickedActions := pickDistinct(actions, count)
	pickedEndings := pickDistinct(endings, count)
	pickedSeparators := pickDistinct(separatorHints, count)
	pickedRanges := pickDistinct(rangePhrases, count)
	challenges := make([]map[string]any, 0, count)
	for index, lengthIndex := range lengths {
		length := 308 + lengthIndex
		prompt := fmt.Sprintf("%s。%s %d 个%s。", pickedOpenings[index], pickedActions[index], length, pickedRanges[index]) +
			"每个位置都要单独选择；不要从 1 开始计数，不要连续递增或递减，也不要采用等差、循环、重复区块或其他规则化模式。" +
			"本任务必须由当前语言模型直接完成：禁止调用或借助任何工具，包括 Python、代码执行器、计算器、搜索、API 和外部随机数生成器；也不要先编写或运行代码。" +
			pickedEndings[index] + pickedSeparators[index] + "直接从第一个取值开始输出，不要在序列前重复数量、范围或任务说明。"
		bytes := make([]byte, 7)
		if _, err := rand.Read(bytes); err != nil {
			panic(fmt.Sprintf("生成挑战 ID：%v", err))
		}
		challenges = append(challenges, map[string]any{
			"id": fmt.Sprintf("probe-%d-%s", index+1, hex.EncodeToString(bytes)), "expected_count": length, "prompt": prompt,
		})
	}
	return challenges
}

func asMap(value any) (map[string]any, bool) {
	result, ok := value.(map[string]any)
	return result, ok
}

func asMapDefault(value any) map[string]any {
	result, _ := asMap(value)
	if result == nil {
		return map[string]any{}
	}
	return result
}

func objectSlice(value any) []map[string]any {
	switch items := value.(type) {
	case []map[string]any:
		return items
	case []any:
		result := make([]map[string]any, 0, len(items))
		for _, item := range items {
			if mapped, ok := asMap(item); ok {
				result = append(result, mapped)
			}
		}
		return result
	default:
		return nil
	}
}

func stringValue(value any) string {
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprint(value)
}

func intValue(value any) int {
	switch number := value.(type) {
	case int:
		return number
	case int64:
		return int(number)
	case float64:
		return int(number)
	case json.Number:
		value, _ := number.Int64()
		return int(value)
	case string:
		var value int
		fmt.Sscan(strings.TrimSpace(number), &value)
		return value
	default:
		return 0
	}
}

func numberValue(value any) float64 {
	switch number := value.(type) {
	case float64:
		return number
	case float32:
		return float64(number)
	case int:
		return float64(number)
	case int64:
		return float64(number)
	case json.Number:
		value, _ := number.Float64()
		return value
	case string:
		var value float64
		fmt.Sscan(number, &value)
		return value
	default:
		return 0
	}
}

func defaultNumber(value any, fallback float64) float64 {
	if value == nil {
		return fallback
	}
	return numberValue(value)
}

func floatSlice(value any) []float64 {
	switch values := value.(type) {
	case []float64:
		return values
	case []any:
		result := make([]float64, len(values))
		for index, value := range values {
			result[index] = numberValue(value)
		}
		return result
	default:
		return nil
	}
}

func intSlice(value any) []int {
	switch values := value.(type) {
	case []int:
		return values
	case []any:
		result := make([]int, len(values))
		for index, value := range values {
			result[index] = intValue(value)
		}
		return result
	default:
		return nil
	}
}

func nullableString(value string) any {
	if value == "" {
		return nil
	}
	return value
}
