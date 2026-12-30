package infra

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"modeldetector/internal/engine"
	"os"
	"path/filepath"
)

func AtomicWrite(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".pending-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), path)
}

func ReadBounded(r io.Reader, limit int) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r, int64(limit)+1))
	if len(raw) > limit {
		return nil, errors.New("指纹库文件超过大小限制")
	}
	return raw, err
}

func ReadBankFile(path string, limit int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return ReadBounded(f, limit)
}

func AppendJSONLRows(rows []map[string]any, dataFile string) error {
	if err := os.MkdirAll(filepath.Dir(dataFile), 0o755); err != nil {
		return fmt.Errorf("创建数据目录失败：%w", err)
	}
	file, err := os.OpenFile(dataFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("打开 JSONL 失败：%w", err)
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	for _, row := range rows {
		if err := encoder.Encode(row); err != nil {
			_ = file.Close()
			return fmt.Errorf("编码 JSONL 行失败：%w", err)
		}
	}
	if buffer.Len() > 0 {
		written, writeErr := file.Write(buffer.Bytes())
		if writeErr == nil && written != buffer.Len() {
			writeErr = io.ErrShortWrite
		}
		if writeErr != nil {
			_ = file.Close()
			return fmt.Errorf("写入 JSONL 失败：%w", writeErr)
		}
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("关闭 JSONL 失败：%w", err)
	}
	return nil
}

func enrollmentJSONTruthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	case json.Number:
		parsed, err := typed.Float64()
		return err == nil && parsed != 0
	case float64:
		return typed != 0
	case []any:
		return len(typed) != 0
	case map[string]any:
		return len(typed) != 0
	default:
		return true
	}
}

func ReadEnrollmentRows(path string) ([]map[string]any, error) {
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return []map[string]any{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取 JSONL 失败：%w", err)
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	decoder.UseNumber()
	rows := make([]map[string]any, 0)
	for {
		var row map[string]any
		if err := decoder.Decode(&row); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, fmt.Errorf("解析 JSONL 失败：%w", err)
		}
		if valid, exists := row["strict_valid"]; exists && !enrollmentJSONTruthy(valid) {
			continue
		}
		text, ok := row["text"].(string)
		if !ok {
			return nil, errors.New("解析 JSONL 失败：text 必须是字符串")
		}
		numbers := engine.ParseNumbers(text)
		if len(numbers) < 20 {
			continue
		}
		counts := make([]int, 355)
		for _, number := range numbers {
			if number >= 1 && number <= 355 {
				counts[number-1]++
			}
		}
		row["numbers"] = numbers
		row["counts"] = counts
		rows = append(rows, row)
	}
	return rows, nil
}

func ReadJSONObjectIfExists(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取已有指纹库失败：%w", err)
	}
	var object map[string]any
	if err := json.Unmarshal(data, &object); err != nil {
		return nil, fmt.Errorf("解析已有指纹库失败：%w", err)
	}
	return object, nil
}
