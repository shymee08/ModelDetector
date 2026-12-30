// Command parity scores the offline packets from verify-parity.mjs in one process.
package main

import (
	"encoding/json"
	"log"
	"os"

	"modeldetector/internal/engine"
)

func main() {
	bank, err := engine.LoadBank("data/unified_bank.json")
	if err != nil {
		log.Fatal(err)
	}
	var packets []struct {
		Outputs []map[string]any `json:"outputs"`
	}
	if err := json.NewDecoder(os.Stdin).Decode(&packets); err != nil {
		log.Fatal(err)
	}
	results := make([]map[string]any, len(packets))
	for i, packet := range packets {
		results[i], err = engine.AnalyzeGlobalOutputs(packet.Outputs, bank)
		if err != nil {
			log.Fatalf("packet %d: %v", i, err)
		}
	}
	if err := json.NewEncoder(os.Stdout).Encode(results); err != nil {
		log.Fatal(err)
	}
}
