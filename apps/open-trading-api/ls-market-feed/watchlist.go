package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type overseasWatchlistFile struct {
	Overseas []struct {
		Symbol   string `json:"symbol"`
		Exchange string `json:"exchange"`
	} `json:"overseas"`
}

func LoadOverseasWatchlistSymbols(root string) []string {
	root = strings.TrimSpace(root)
	if root == "" {
		return nil
	}
	seen := map[string]bool{}
	out := []string{}
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry == nil || entry.IsDir() || filepath.Ext(path) != ".json" {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		var file overseasWatchlistFile
		if err := json.Unmarshal(raw, &file); err != nil {
			return nil
		}
		for _, item := range file.Overseas {
			symbol := strings.ToUpper(strings.TrimSpace(item.Symbol))
			if symbol == "" {
				continue
			}
			// An empty exchange stays empty: the master decides, never a guess.
			key := symbol
			if exchange := strings.ToUpper(strings.TrimSpace(item.Exchange)); exchange != "" {
				key = exchange + ":" + symbol
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, key)
		}
		return nil
	})
	return out
}

func overseasSymbolSignature(symbols []string) string {
	if len(symbols) == 0 {
		return ""
	}
	normalized := make([]string, 0, len(symbols))
	for _, symbol := range symbols {
		symbol = strings.ToUpper(strings.TrimSpace(symbol))
		if symbol != "" {
			normalized = append(normalized, symbol)
		}
	}
	sort.Strings(normalized)
	return strings.Join(normalized, ",")
}
