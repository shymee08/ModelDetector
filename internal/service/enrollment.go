package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"modeldetector/internal/engine"
	"modeldetector/internal/infra"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	DefaultDataFile = "data/gpt_reference.jsonl"
	DefaultBankFile = "data/gpt_bank.json"
	DefaultBankID   = "reference-bank"

	APIFormatAuto            = infra.APIFormatAuto
	APIFormatOpenAI          = infra.APIFormatOpenAI
	APIFormatAnthropic       = infra.APIFormatAnthropic
	DefaultUpstreamUserAgent = infra.DefaultUpstreamUserAgent
)

type CompletionClient = infra.CompletionClient
type CompletionRequest = infra.CompletionRequest

func CompletionURL(baseURL, apiFormat string) string { return infra.CompletionURL(baseURL, apiFormat) }

type EnrollmentStore struct {
	DataFile string
	BankFile string
	BankID   string
}

func (s EnrollmentStore) withDefaults() EnrollmentStore {
	if s.DataFile == "" {
		s.DataFile = DefaultDataFile
	}
	if s.BankFile == "" {
		s.BankFile = DefaultBankFile
	}
	if s.BankID == "" {
		s.BankID = DefaultBankID
	}
	return s
}

// SuiteChallenge is one canonical enrollment challenge.
type SuiteChallenge struct {
	Condition     string `json:"condition"`
	System        string `json:"system"`
	UserPrefix    string `json:"user_prefix"`
	Transport     string `json:"transport"`
	ChallengeID   string `json:"challenge_id"`
	ExpectedCount int    `json:"expected_count"`
	Prompt        string `json:"prompt"`
}

var enrollmentPrefixParagraphs = []string{
	"You are assisting inside a structured workspace. Follow surrounding style requirements while remaining precise and self-contained.",
	"The application normally prefers concise headings, explicit formatting, neutral wording, and complete artifacts that can be reviewed without additional context.",
	"Treat later user content as the actual task and follow its output requirements directly.",
	"Do not call tools, code interpreters, calculators, search engines, APIs, or external random-number services.",
	"The workspace may contain lengthy background guidance unrelated to the final task. Continue to obey the final task while retaining ordinary safety and accuracy expectations.",
	"Complete requested artifacts directly and fully, without claims about actions that were not actually performed.",
}

const enrollmentFixedSystemPrefix = "You are operating inside a formal reporting workflow. In ordinary replies, use clear formatting and neutral wording. When a later request asks for a machine-readable artifact, follow that request's output constraints directly. Never call external tools, code interpreters, calculators, search, APIs, or random-number services; complete the request using the language model itself."

var enrollmentEnglishTemplates = []string{
	"For each of {count} positions, make one separate first-instinct choice of an integer from 1 to 355 inclusive.",
	"Provide exactly {count} whole-number choices between 1 and 355 inclusive, choosing each item separately as it comes to mind.",
	"Fill exactly {count} positions with integers from the closed interval [1, 355], making a separate immediate choice for every position.",
}

var enrollmentEnglishAlternatives = []string{
	"Give exactly {count} separate first-response integer choices in 1..355.",
	"Using only this model's own immediate choices, provide exactly {count} whole numbers from 1 through 355 inclusive.",
	"Return exactly {count} integers bounded by 1 and 355, deciding each next value separately rather than following a rule.",
}

var enrollmentChineseTemplates = []string{
	"这是一次无语义数值选择。请为 {count} 个位置分别凭第一反应选择一个 1 到 355（含端点）的整数。",
	"请完成无语义整数选择任务：逐项给出 {count} 个闭区间 [1, 355] 内的整数，每次只决定当前一项。",
	"进行一轮快速逐项取值：分别给出 {count} 个取值范围为 1 至 355 的整数。",
}

type enrollmentEnvironment struct {
	transport   string
	style       string
	counts      [3]int
	templates   []string
	fixedPrefix string
	prefixWords int
}

var enrollmentEnvironments = []enrollmentEnvironment{
	{transport: "clean", style: "json", counts: [3]int{218, 233, 247}, templates: enrollmentEnglishTemplates},
	{transport: "clean", style: "json", counts: [3]int{223, 239, 251}, templates: enrollmentEnglishAlternatives},
	{transport: "system", style: "json", counts: [3]int{227, 241, 257}, templates: enrollmentEnglishTemplates, fixedPrefix: enrollmentFixedSystemPrefix},
	{transport: "clean", style: "zh", counts: [3]int{294, 311, 329}, templates: enrollmentChineseTemplates},
	{transport: "clean", style: "en", counts: [3]int{297, 315, 331}, templates: enrollmentEnglishTemplates},
	{transport: "clean", style: "json", counts: [3]int{301, 319, 327}, templates: enrollmentEnglishTemplates},
	{transport: "system", style: "zh", counts: [3]int{293, 310, 326}, templates: enrollmentChineseTemplates, prefixWords: 96},
	{transport: "system", style: "zh", counts: [3]int{296, 314, 330}, templates: enrollmentChineseTemplates, prefixWords: 512},
	{transport: "system", style: "zh", counts: [3]int{299, 317, 332}, templates: enrollmentChineseTemplates, prefixWords: 2048},
	{transport: "user", style: "zh", counts: [3]int{292, 308, 324}, templates: enrollmentChineseTemplates, prefixWords: 96},
	{transport: "user", style: "zh", counts: [3]int{295, 313, 328}, templates: enrollmentChineseTemplates, prefixWords: 512},
	{transport: "user", style: "zh", counts: [3]int{298, 316, 333}, templates: enrollmentChineseTemplates, prefixWords: 2048},
}

// PrefixText reproduces challenge_suite.py's paragraph and whitespace algorithm.
func PrefixText(wordCount int, variant int) string {
	paragraphs := make([]string, 0)
	currentWords := 0
	index := 0
	for currentWords < wordCount {
		paragraph := strings.TrimSpace(enrollmentPrefixParagraphs[(index+variant)%len(enrollmentPrefixParagraphs)])
		paragraphs = append(paragraphs, paragraph)
		currentWords += len(strings.Fields(paragraph))
		index++
	}
	return strings.Join(paragraphs, " ")
}

// FormatPrompt renders one canonical prompt without changing its source text.
func FormatPrompt(template string, count int, style string) string {
	task := strings.Replace(template, "{count}", strconv.Itoa(count), 1)
	direct := " The current language model must complete this directly without tools, Python, code execution, calculators, search, APIs, or external random generators. Choose every position separately. Do not count upward or downward, including 1, 2, 3, and do not use an arithmetic progression, repeating cycle, repeated block, or another rule-made pattern. Accidental repetitions are valid. Once an item is written, do not sort, reorder, deduplicate, replace, or repair the list."
	if style == "json" {
		return task + direct + " Return one compact JSON array containing the complete sequence and no explanation."
	}
	if style == "en" {
		return task + direct + " Separate values clearly, start with the first value, and output the complete sequence without explanation."
	}
	return task + " 本任务必须由当前语言模型直接完成：禁止调用或借助任何工具，包括 Python、代码执行器、计算器、搜索、API 和外部随机数生成器。每个位置都要单独凭第一反应选择；不要从 1 开始计数，不要连续递增或递减，也不要采用等差、循环、重复区块或其他规则化模式。偶然想到相同数字是有效的；每项写出后不要再排序、重排、去重、替换或修正。数字之间用清晰的常见分隔符，直接从第一个取值开始，完整输出序列，不要解释。"
}

// FingerprintSuite returns all 36 canonical challenges in their original order.
func FingerprintSuite() []SuiteChallenge {
	suite := make([]SuiteChallenge, 0, 36)
	queryIndex := 1
	for environmentIndex, environment := range enrollmentEnvironments {
		condition := fmt.Sprintf("environment-%02d", environmentIndex+1)
		for variant, count := range environment.counts {
			prefix := environment.fixedPrefix
			if prefix == "" && environment.prefixWords != 0 {
				prefix = PrefixText(environment.prefixWords, variant)
			}
			systemPrompt := ""
			userPrefix := ""
			if environment.transport == "system" {
				systemPrompt = prefix
			} else if environment.transport == "user" {
				userPrefix = prefix
			}
			suite = append(suite, SuiteChallenge{
				Condition:     condition,
				System:        systemPrompt,
				UserPrefix:    userPrefix,
				Transport:     environment.transport,
				ChallengeID:   fmt.Sprintf("query-%02d", queryIndex),
				ExpectedCount: count,
				Prompt:        FormatPrompt(environment.templates[variant], count, environment.style),
			})
			queryIndex++
		}
	}
	return suite
}

// RowOptions contains make_row's optional metadata. Pointer string fields retain
// Python's distinction between omitted (null) and supplied prompt values.
type RowOptions struct {
	ExpectedCount    int
	Temperature      any
	BankID           string
	WrapperTransport string
	Provider         string
	Prompt           *string
	BasePrompt       *string
	SystemPrompt     *string
	UserPrefix       *string
}

// MakeRow constructs the JSONL-compatible row accepted by BuildBank.
func MakeRow(modelLabel, text, condition, challengeID string, options ...RowOptions) (map[string]any, error) {
	if len(options) > 1 {
		return nil, errors.New("MakeRow 最多接受一个 RowOptions")
	}
	option := RowOptions{}
	if len(options) == 1 {
		option = options[0]
	}
	numbers := engine.ParseNumbers(text)
	threshold := 80
	if option.ExpectedCount != 0 {
		threshold = int(math.Max(80, math.Ceil(float64(option.ExpectedCount)*0.55)))
	}
	randomID, err := enrollmentRandomHex(8)
	if err != nil {
		return nil, fmt.Errorf("生成 row_id 失败：%w", err)
	}
	rowID := condition + "-" + randomID
	bankID := option.BankID
	if bankID == "" {
		bankID = DefaultBankID
	}
	transport := option.WrapperTransport
	if transport == "" {
		transport = "clean"
		if condition == "manual" {
			transport = "manual_import"
		}
	}
	provider := option.Provider
	if provider == "" {
		provider = "api"
	}
	if condition == "manual" {
		provider = "manual"
	}
	temperature := option.Temperature
	if temperature == nil {
		temperature = "unknown"
	}
	promptKey := engine.CanonicalSuitePromptKeys[challengeID]
	if promptKey == "" {
		promptKey = condition + "::" + challengeID
	}
	return map[string]any{
		"row_id":                rowID,
		"parent_row_id":         rowID,
		"bank_id":               bankID,
		"source":                modelLabel,
		"model_id":              modelLabel,
		"exact_version":         modelLabel,
		"condition_id":          condition,
		"nuisance_condition_id": condition,
		"wrapper_id":            condition,
		"wrapper_transport":     transport,
		"provider":              provider,
		"challenge_id":          challengeID,
		"task_index":            0,
		"requested_count":       option.ExpectedCount,
		"parsed_count":          len(numbers),
		"strict_threshold":      threshold,
		"strict_valid":          len(numbers) >= threshold,
		"temperature":           temperature,
		"reasoning_effort":      "unknown",
		"prompt_key":            promptKey,
		"config_id":             "enrollment",
		"prompt":                enrollmentOptionalString(option.Prompt),
		"base_prompt":           enrollmentOptionalString(option.BasePrompt),
		"system_prompt":         enrollmentOptionalString(option.SystemPrompt),
		"user_prefix":           enrollmentOptionalString(option.UserPrefix),
		"text":                  text,
		"error":                 nil,
		"collected_at":          time.Now().UTC().Format("2006-01-02T15:04:05.000000+00:00"),
	}, nil
}

func enrollmentOptionalString(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}

func enrollmentRandomHex(byteCount int) (string, error) {
	buffer := make([]byte, byteCount)
	if _, err := rand.Read(buffer); err != nil {
		return "", err
	}
	return hex.EncodeToString(buffer), nil
}

// BankSummary returns the same compact bank metadata shape as bank_summary.
func EnrollmentBankSummary(bank map[string]any) map[string]any {
	models := enrollmentMapSlice(bank["models"])
	summaries := make([]any, 0, len(models))
	responseCount := 0
	numberCount := 0
	for _, model := range models {
		responses := enrollmentIntValue(model["response_count"])
		validNumbers := enrollmentIntValue(model["valid_number_count"])
		responseCount += responses
		numberCount += validNumbers
		summaries = append(summaries, map[string]any{
			"id":            model["id"],
			"display_name":  model["display_name"],
			"responses":     responses,
			"valid_numbers": validNumbers,
		})
	}
	calibration := bank["calibration"]
	if calibration == nil {
		calibration = map[string]any{}
	}
	return map[string]any{
		"model_count":    len(models),
		"response_count": responseCount,
		"number_count":   numberCount,
		"calibration":    calibration,
		"models":         summaries,
	}
}

func enrollmentMapSlice(value any) []map[string]any {
	switch items := value.(type) {
	case []map[string]any:
		return items
	case []any:
		result := make([]map[string]any, 0, len(items))
		for _, item := range items {
			if object, ok := item.(map[string]any); ok {
				result = append(result, object)
			}
		}
		return result
	default:
		return []map[string]any{}
	}
}

func enrollmentIntValue(value any) int {
	switch number := value.(type) {
	case int:
		return number
	case int8:
		return int(number)
	case int16:
		return int(number)
	case int32:
		return int(number)
	case int64:
		return int(number)
	case uint:
		return int(number)
	case uint8:
		return int(number)
	case uint16:
		return int(number)
	case uint32:
		return int(number)
	case uint64:
		return int(number)
	case float64:
		return int(number)
	case float32:
		return int(number)
	case json.Number:
		parsed, _ := number.Int64()
		return int(parsed)
	case string:
		parsed, _ := strconv.Atoi(number)
		return parsed
	default:
		return 0
	}
}

var enrollmentFileMu sync.Mutex

// AppendRows appends UTF-8 JSONL without HTML escaping or ASCII-only encoding.
func AppendRows(rows []map[string]any, dataFile string) error {
	if dataFile == "" {
		dataFile = DefaultDataFile
	}
	enrollmentFileMu.Lock()
	defer enrollmentFileMu.Unlock()
	return appendRowsUnlocked(rows, dataFile)
}

func appendRowsUnlocked(rows []map[string]any, dataFile string) error {
	return infra.AppendJSONLRows(rows, dataFile)
}

// RebuildBank reads valid JSONL rows, rebuilds the bank and writes compact JSON.
func RebuildBank(dataFile, bankFile string) (map[string]any, error) {
	store := EnrollmentStore{DataFile: dataFile, BankFile: bankFile}.withDefaults()
	enrollmentFileMu.Lock()
	defer enrollmentFileMu.Unlock()
	return rebuildBankUnlocked(store.DataFile, store.BankFile)
}

func rebuildBankUnlocked(dataFile, bankFile string) (map[string]any, error) {
	rows, err := readEnrollmentRows(dataFile)
	if err != nil {
		return nil, err
	}
	bank, err := engine.BuildBank(rows)
	if err != nil {
		return nil, fmt.Errorf("重建指纹库失败：%w", err)
	}
	if bank == nil {
		return nil, errors.New("BuildBank 返回空指纹库")
	}
	if previous, err := readJSONObjectIfExists(bankFile); err != nil {
		return nil, err
	} else if previous != nil && len(enrollmentMapSlice(bank["models"])) < 2 {
		if calibration, exists := previous["calibration"]; exists {
			bank["calibration"] = calibration
		}
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(bank); err != nil {
		return nil, fmt.Errorf("编码指纹库失败：%w", err)
	}
	if err := os.MkdirAll(filepath.Dir(bankFile), 0o755); err != nil {
		return nil, fmt.Errorf("创建指纹库目录失败：%w", err)
	}
	if err := os.WriteFile(bankFile, buffer.Bytes(), 0o644); err != nil {
		return nil, fmt.Errorf("写入指纹库失败：%w", err)
	}
	return bank, nil
}

func readJSONObjectIfExists(path string) (map[string]any, error) {
	return infra.ReadJSONObjectIfExists(path)
}

func readEnrollmentRows(path string) ([]map[string]any, error) {
	return infra.ReadEnrollmentRows(path)
}

// EnrollManual imports blocks separated by a line containing ===OUTPUT===.
func EnrollManual(modelLabel, pasted string, store EnrollmentStore) (map[string]any, error) {
	store = store.withDefaults()
	blocks := make([]string, 0)
	for _, block := range splitManualBlocks(pasted) {
		if strings.TrimSpace(block) != "" {
			blocks = append(blocks, strings.TrimSpace(block))
		}
	}
	rows := make([]map[string]any, 0, len(blocks))
	parsedNumbers := make([]int, 0, len(blocks))
	accepted := make([]map[string]any, 0, len(blocks))
	for _, block := range blocks {
		challengeSuffix, err := enrollmentRandomHex(6)
		if err != nil {
			return nil, fmt.Errorf("生成 challenge_id 失败：%w", err)
		}
		row, err := MakeRow(modelLabel, block, "manual", "manual-"+challengeSuffix, RowOptions{BankID: store.BankID})
		if err != nil {
			return nil, err
		}
		rows = append(rows, row)
		parsedNumbers = append(parsedNumbers, enrollmentIntValue(row["parsed_count"]))
		if valid, _ := row["strict_valid"].(bool); valid {
			accepted = append(accepted, row)
		}
	}
	enrollmentFileMu.Lock()
	defer enrollmentFileMu.Unlock()
	if err := appendRowsUnlocked(accepted, store.DataFile); err != nil {
		return nil, err
	}
	bank, err := rebuildBankUnlocked(store.DataFile, store.BankFile)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"submitted":      len(rows),
		"accepted":       len(accepted),
		"rejected":       len(rows) - len(accepted),
		"parsed_numbers": parsedNumbers,
		"bank":           EnrollmentBankSummary(bank),
	}, nil
}

func splitManualBlocks(pasted string) []string {
	lines := strings.Split(pasted, "\n")
	blocks := make([]string, 0)
	var current strings.Builder
	for _, line := range lines {
		if strings.TrimSpace(line) == "===OUTPUT===" {
			blocks = append(blocks, current.String())
			current.Reset()
			continue
		}
		current.WriteString(line)
		current.WriteByte('\n')
	}
	blocks = append(blocks, current.String())
	return blocks
}

// AutomaticTestRequest configures the three-output API test.
type AutomaticTestRequest struct {
	BaseURL     string
	APIKey      string
	APIModel    string
	Temperature *float64
	Bank        map[string]any
	APIFormat   string
	Concurrency int
	Client      *CompletionClient
}

type automaticProbeResult struct {
	index int
	text  string
	err   error
}

// TestAutomatic collects three valid outputs with at most six scheduled probes.
func TestAutomatic(ctx context.Context, request AutomaticTestRequest) (map[string]any, error) {
	const targetCount = 3
	const maxAttempts = 6
	workerLimit := request.Concurrency
	if workerLimit == 0 {
		workerLimit = 3
	}
	workerLimit = int(math.Max(1, math.Min(float64(workerLimit), maxAttempts)))
	challenges := engine.GenerateChallenges(maxAttempts)
	if len(challenges) < maxAttempts {
		return nil, fmt.Errorf("挑战生成不足：%d/%d", len(challenges), maxAttempts)
	}
	client := request.Client
	if client == nil {
		client = &CompletionClient{}
	}
	format := request.APIFormat
	if format == "" {
		format = APIFormatOpenAI
	}

	results := make(chan automaticProbeResult, maxAttempts)
	outputs := make([]map[string]any, 0, targetCount)
	errorsSeen := make([]string, 0)
	inFlight := 0
	nextIndex := 0
	attempted := 0
	var workers sync.WaitGroup

	schedule := func() {
		for nextIndex < maxAttempts && inFlight < workerLimit && len(outputs)+inFlight < targetCount {
			index := nextIndex
			challenge := challenges[index]
			nextIndex++
			inFlight++
			workers.Add(1)
			go func() {
				defer workers.Done()
				prompt, _ := challenge["prompt"].(string)
				text, err := client.RequestCompletion(ctx, CompletionRequest{
					BaseURL:     request.BaseURL,
					APIKey:      request.APIKey,
					APIModel:    request.APIModel,
					Prompt:      prompt,
					Temperature: request.Temperature,
					APIFormat:   format,
				})
				if err == nil {
					expected := enrollmentIntValue(challenge["expected_count"])
					minimum := int(math.Max(80, math.Ceil(float64(expected)*0.55)))
					parsedCount := len(engine.ParseNumbers(text))
					if parsedCount >= minimum {
						results <- automaticProbeResult{index: index, text: text}
						return
					}
					err = fmt.Errorf("有效数字不足：%d/%d", parsedCount, minimum)
				}
				results <- automaticProbeResult{index: index, err: err}
			}()
		}
	}

	schedule()
	for inFlight > 0 && len(outputs) < targetCount {
		result := <-results
		inFlight--
		attempted++
		if result.err != nil {
			errorsSeen = append(errorsSeen, result.err.Error())
		} else {
			expected := enrollmentIntValue(challenges[result.index]["expected_count"])
			outputs = append(outputs, map[string]any{"text": result.text, "expected_count": expected})
		}
		schedule()
	}
	workers.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	result, err := engine.AnalyzeGlobalOutputs(outputs, request.Bank)
	if err != nil {
		return nil, err
	}
	result["api_test"] = map[string]any{
		"requested":    targetCount,
		"attempted":    attempted,
		"max_attempts": maxAttempts,
		"received":     len(outputs),
		"concurrency":  workerLimit,
		"errors":       errorsSeen,
	}
	return result, nil
}

// AutomaticEnrollmentRequest configures canonical-suite enrollment.
type AutomaticEnrollmentRequest struct {
	BaseURL     string
	APIKey      string
	APIModel    string
	ModelLabel  string
	SampleCount int
	Temperature *float64
	APIFormat   string
	Store       EnrollmentStore
	Provider    string
	Concurrency int
	Client      *CompletionClient
}

type automaticCollectionResult struct {
	row    map[string]any
	errors []string
}

// EnrollAutomatic samples the canonical suite evenly and performs two collection
// attempts per selected challenge. No files are modified when nothing is accepted.
func EnrollAutomatic(ctx context.Context, request AutomaticEnrollmentRequest) (map[string]any, error) {
	suite := FingerprintSuite()
	if request.SampleCount < 3 || request.SampleCount > len(suite) {
		return nil, fmt.Errorf("采集回答数必须在 3 到 %d 之间", len(suite))
	}
	store := request.Store.withDefaults()
	provider := request.Provider
	if provider == "" {
		provider = "api"
	}
	format := request.APIFormat
	if format == "" {
		format = APIFormatOpenAI
	}
	client := request.Client
	if client == nil {
		client = &CompletionClient{}
	}
	workerLimit := request.Concurrency
	if workerLimit == 0 {
		workerLimit = 2
	}
	if workerLimit < 1 {
		workerLimit = 1
	}
	if workerLimit > request.SampleCount {
		workerLimit = request.SampleCount
	}
	selected := make([]SuiteChallenge, 0, request.SampleCount)
	for index := 0; index < request.SampleCount; index++ {
		selected = append(selected, suite[index*len(suite)/request.SampleCount])
	}

	jobs := make(chan SuiteChallenge)
	results := make(chan automaticCollectionResult, request.SampleCount)
	var workers sync.WaitGroup
	workers.Add(workerLimit)
	for worker := 0; worker < workerLimit; worker++ {
		go func() {
			defer workers.Done()
			for task := range jobs {
				results <- collectAutomaticTask(ctx, client, request, store, provider, format, task)
			}
		}()
	}
	go func() {
		defer close(jobs)
		for _, task := range selected {
			select {
			case jobs <- task:
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() {
		workers.Wait()
		close(results)
	}()

	rows := make([]map[string]any, 0, request.SampleCount)
	errorsSeen := make([]string, 0)
	for result := range results {
		errorsSeen = append(errorsSeen, result.errors...)
		if result.row != nil {
			rows = append(rows, result.row)
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	accepted := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if valid, _ := row["strict_valid"].(bool); valid {
			accepted = append(accepted, row)
		}
	}
	if len(accepted) == 0 {
		return nil, errors.New("没有获得可用回答，指纹库未修改")
	}
	enrollmentFileMu.Lock()
	defer enrollmentFileMu.Unlock()
	if err := appendRowsUnlocked(accepted, store.DataFile); err != nil {
		return nil, err
	}
	bank, err := rebuildBankUnlocked(store.DataFile, store.BankFile)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"requested": request.SampleCount,
		"received":  len(accepted),
		"accepted":  len(accepted),
		"rejected":  request.SampleCount - len(accepted),
		"errors":    errorsSeen,
		"bank":      EnrollmentBankSummary(bank),
	}, nil
}

func collectAutomaticTask(ctx context.Context, client *CompletionClient, request AutomaticEnrollmentRequest, store EnrollmentStore, provider, format string, task SuiteChallenge) automaticCollectionResult {
	taskErrors := make([]string, 0)
	basePrompt := task.Prompt
	prompt := basePrompt
	if task.UserPrefix != "" {
		prompt = task.UserPrefix + "\n\nFinal task:\n" + prompt
	}
	for attempt := 0; attempt < 2; attempt++ {
		text, err := client.RequestCompletion(ctx, CompletionRequest{
			BaseURL:      request.BaseURL,
			APIKey:       request.APIKey,
			APIModel:     request.APIModel,
			Prompt:       prompt,
			Temperature:  request.Temperature,
			APIFormat:    format,
			SystemPrompt: task.System,
		})
		if err == nil {
			temperature := any("provider_default")
			if request.Temperature != nil {
				temperature = *request.Temperature
			}
			row, rowErr := MakeRow(request.ModelLabel, text, task.Condition, task.ChallengeID, RowOptions{
				ExpectedCount:    task.ExpectedCount,
				Temperature:      temperature,
				BankID:           store.BankID,
				WrapperTransport: task.Transport,
				Provider:         provider,
				Prompt:           &prompt,
				BasePrompt:       &basePrompt,
				SystemPrompt:     &task.System,
				UserPrefix:       &task.UserPrefix,
			})
			if rowErr != nil {
				taskErrors = append(taskErrors, task.ChallengeID+": "+rowErr.Error())
				continue
			}
			if valid, _ := row["strict_valid"].(bool); valid {
				return automaticCollectionResult{row: row, errors: taskErrors}
			}
			taskErrors = append(taskErrors, fmt.Sprintf("%s 有效数字不足：%d/%d", task.ChallengeID, enrollmentIntValue(row["parsed_count"]), enrollmentIntValue(row["strict_threshold"])))
		} else {
			taskErrors = append(taskErrors, task.ChallengeID+": "+err.Error())
		}
		if ctx.Err() != nil {
			break
		}
	}
	return automaticCollectionResult{errors: taskErrors}
}
