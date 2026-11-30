package movies

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
)

func ReadWikidataSeeds(path string) ([]WikidataSeed, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	records := []WikidataSeed{}
	seen := map[string]bool{}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 2<<20)
	for scanner.Scan() {
		row := len(records) + 1
		var r WikidataSeed
		decoder := json.NewDecoder(bytes.NewReader(scanner.Bytes()))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&r); err != nil {
			return nil, fmt.Errorf("invalid JSONL row %d: %w", row, err)
		}
		var trailing any
		if err := decoder.Decode(&trailing); err != io.EOF {
			return nil, fmt.Errorf("invalid JSONL row %d: trailing data", row)
		}
		if err := r.Validate(); err != nil {
			return nil, fmt.Errorf("invalid seed row %d: %w", row, err)
		}
		if seen[r.QID] {
			return nil, fmt.Errorf("duplicate Wikidata QID at row %d", row)
		}
		seen[r.QID] = true
		records = append(records, r)
		if len(records) > 50000 {
			return nil, fmt.Errorf("input limit exceeded")
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(records) == 0 {
		return nil, fmt.Errorf("input is empty")
	}
	return records, nil
}
