package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

var astraPair = []string{"gpt-6.2-astra", "gpt-6.3-astra"}

func astraReferences(root string) ([]map[string]any, error) {
	rows := make([]map[string]any, 0)
	for _, family := range []struct{ id, title string }{{"gpt", "GPT"}, {"claude", "Claude"}} {
		references, err := ReadRows(trainingPath(root, family.id+"_reference.jsonl"))
		if err != nil {
			return nil, err
		}
		for _, row := range references {
			row["family_id"], row["family_name"] = family.id, family.title
			rows = append(rows, row)
		}
	}
	return rows, nil
}

func astraNumbersKey(row map[string]any) string {
	data, _ := json.Marshal(row["numbers"])
	return string(data)
}

func astraSplit(rows []map[string]any, fold int, excluded string) ([]map[string]any, [][][]map[string]any, error) {
	environments := make(map[string]bool)
	for number := 1 + fold; number <= 12; number += 3 {
		environments[fmt.Sprintf("environment-%02d", number)] = true
	}
	for _, effort := range []string{"xhigh", "max", "ultra"} {
		for number := 1 + fold; number <= 6; number += 3 {
			environments[fmt.Sprintf("web-%s-%02d", effort, number)] = true
		}
	}
	held := make([]map[string]any, 0)
	blocked := make(map[string]bool)
	for _, row := range rows {
		if environments[stringValue(row["condition_id"])] {
			held = append(held, row)
			blocked[astraNumbersKey(row)] = true
		}
	}
	train := make([]map[string]any, 0)
	for _, row := range rows {
		if !environments[stringValue(row["condition_id"])] && stringValue(row["source"]) != excluded && !blocked[astraNumbersKey(row)] {
			train = append(train, row)
		}
	}
	groups := make(map[string][]map[string]any)
	groupOrder := make([]string, 0)
	for _, row := range held {
		source := stringValue(row["source"])
		if source != astraPair[0] && source != astraPair[1] || excluded != "" && source != excluded {
			continue
		}
		key := strings.Join([]string{source, stringValue(row["condition_id"]), stringValue(row["reasoning_effort"]), stringValue(row["provider"]), stringValue(row["cli_version"])}, "\x00")
		if _, exists := groups[key]; !exists {
			groupOrder = append(groupOrder, key)
		}
		groups[key] = append(groups[key], row)
	}
	packets := make([][][]map[string]any, 0)
	for _, key := range groupOrder {
		group := groups[key]
		sort.Slice(group, func(i, j int) bool {
			return stringValue(group[i]["challenge_id"]) < stringValue(group[j]["challenge_id"])
		})
		if len(group) != 3 {
			return nil, nil, fmt.Errorf("评估分组 %q 包含 %d 条而非 3 条回答", key, len(group))
		}
		seen := make(map[string]bool)
		for _, row := range group {
			challengeID := stringValue(row["challenge_id"])
			if seen[challengeID] {
				return nil, nil, fmt.Errorf("评估分组 %q 包含重复挑战", key)
			}
			seen[challengeID] = true
			packets = append(packets, [][]map[string]any{{row}})
		}
		packets = append(packets, [][]map[string]any{group})
	}
	return train, packets, nil
}

func astraScore(bank map[string]any, packet [][]map[string]any) (map[string]any, error) {
	rows := packet[0]
	outputs := make([]map[string]any, len(rows))
	for index, row := range rows {
		outputs[index] = map[string]any{"text": row["text"], "expected_count": row["requested_count"]}
	}
	result, err := AnalyzeGlobalOutputs(outputs, bank)
	if err != nil {
		return nil, err
	}
	if intValue(result["used_outputs"]) != len(rows) {
		return nil, fmt.Errorf("评估回答未全部计入")
	}
	probabilities := make(map[string]any)
	for _, item := range objectSlice(result["results"]) {
		probabilities[stringValue(item["model"])] = item["probability"]
	}
	ids := make([]any, len(rows))
	for index, row := range rows {
		ids[index] = row["row_id"]
	}
	score := map[string]any{
		"source": rows[0]["source"], "k": len(rows), "ids": ids, "env": rows[0]["condition_id"],
		"effort": rows[0]["reasoning_effort"], "probabilities": probabilities,
	}
	for _, key := range []string{"prediction", "accepted_model", "reject_reason", "decision_checks", "unknown_probability", "rival_dominance_ratio", "unknown_dominance_ratio", "thresholds"} {
		score[key] = result[key]
	}
	return score, nil
}

// EvaluateAstra reproduces the offline three-fold Astra diagnostic without
// making inference requests or modifying the active banks.
func EvaluateAstra(root string, jobs int) ([]map[string]any, error) {
	if jobs < 1 {
		jobs = 1
	}
	references, err := astraReferences(root)
	if err != nil {
		return nil, err
	}
	type evaluationJob struct {
		fold     int
		excluded string
	}
	jobList := make([]evaluationJob, 0, 9)
	for _, excluded := range append([]string{""}, astraPair...) {
		for fold := 0; fold < 3; fold++ {
			jobList = append(jobList, evaluationJob{fold, excluded})
		}
	}
	results := make([][]map[string]any, len(jobList))
	errorsByJob := make([]error, len(jobList))
	sem := make(chan struct{}, jobs)
	var workers sync.WaitGroup
	for index, job := range jobList {
		workers.Add(1)
		go func(index int, job evaluationJob) {
			defer workers.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			train, packets, err := astraSplit(references, job.fold, job.excluded)
			if err != nil {
				errorsByJob[index] = err
				return
			}
			bank, err := BuildBank(train)
			if err != nil {
				errorsByJob[index] = err
				return
			}
			for _, packet := range packets {
				score, err := astraScore(bank, packet)
				if err != nil {
					errorsByJob[index] = err
					return
				}
				score["fold"] = job.fold
				if job.excluded == "" {
					score["excluded"] = nil
				} else {
					score["excluded"] = job.excluded
				}
				results[index] = append(results[index], score)
			}
		}(index, job)
	}
	workers.Wait()
	records := make([]map[string]any, 0)
	for index, jobResults := range results {
		if errorsByJob[index] != nil {
			return nil, fmt.Errorf("fold=%d excluded=%q：%w", jobList[index].fold, jobList[index].excluded, errorsByJob[index])
		}
		records = append(records, jobResults...)
	}
	return records, nil
}

// trainingPath prefers private local training files while retaining pre-upgrade data.
func trainingPath(project, name string) string {
	local := filepath.Join(project, "data", "local", name)
	if _, err := os.Stat(local); !errors.Is(err, os.ErrNotExist) {
		return local
	}
	return filepath.Join(project, "data", name)
}
